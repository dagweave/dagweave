package api

import (
	"strings"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"

	"github.com/dagweave/dagweave/store"
)

// answerPodLogs plays the connector: it takes the one GetPodLogs command off the buffer and replies.
func answerPodLogs(t *testing.T, d *Dispatcher, connectorID string, res *connectorv1.PodLogsResult) <-chan *connectorv1.GetPodLogs {
	t.Helper()
	asked := make(chan *connectorv1.GetPodLogs, 1)
	go func() {
		cmd := sentCommand(t, d, connectorID)
		asked <- cmd.GetGetPodLogs()
		d.resolveLocal(&connectorv1.StatusUpdate{CommandId: cmd.GetCommandId(), PodLogsResult: res})
	}()
	return asked
}

// podLogServer is a server with no Loki, a connector that reads pod logs, and one run on it.
func podLogServer(t *testing.T, feature bool) (*Server, *Dispatcher, string, string) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d, PodLogs: ConnectorSources{Dispatcher: d}}
	id, _ := connectorFor(t, st, "team-a")
	served := []store.ServedInstance{{ArgoInstanceID: "i1", Namespace: "argo", Healthy: true,
		Features: []store.FeatureState{{Name: featurePodLogs, Enabled: feature}}}}
	if err := st.TouchHeartbeat(id, "v0.17.2", served, nil, ""); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	return s, d, id, adoptedRun(t, st, "team-a", id, "RUNNING", nil)
}

// With no LOKI_URL the step's own output must still reach the run view, while it runs.
func TestStepLogsComeFromThePodWhenThereIsNoLoki(t *testing.T) {
	s, d, id, runID := podLogServer(t, true)
	asked := answerPodLogs(t, d, id, &connectorv1.PodLogsResult{Content: []byte("line 1\nERROR boom\n")})

	res := readLogs(t, s, "team-a", runID, argoNode, "")
	if res.Kind != LogResultContent || !strings.Contains(res.Content, "ERROR boom") {
		t.Fatalf("result = %+v, want the pod's log as content", res)
	}
	got := <-asked
	if got.GetPodName() != argoNode || got.GetTarget().GetNamespace() != "argo" || len(got.GetContainers()) != 1 || got.GetContainers()[0] != "main" {
		t.Errorf("asked %v, want the node's pod and the main container only", got)
	}
}

// A pod that is gone leaves the stored reference's answer, not an error.
func TestStepLogsFallBackWhenThePodIsGone(t *testing.T) {
	s, d, id, runID := podLogServer(t, true)
	answerPodLogs(t, d, id, &connectorv1.PodLogsResult{NotFound: true})
	res := readLogs(t, s, "team-a", runID, argoNode, "")
	if res.Kind == LogResultContent {
		t.Fatalf("result = %+v, want the artifact source's answer", res)
	}
}

// A connector that does not report the feature is never asked, so an older one is not left waiting for its timeout.
func TestStepLogsSkipAConnectorThatDoesNotReadPodLogs(t *testing.T) {
	s, d, id, runID := podLogServer(t, false)
	res := readLogs(t, s, "team-a", runID, argoNode, "")
	if res.Kind == LogResultContent {
		t.Fatalf("result = %+v, want the artifact source's answer", res)
	}
	d.mu.Lock()
	queued := len(d.buffer[id])
	d.mu.Unlock()
	if queued != 0 {
		t.Errorf("%d commands were sent to a connector that reports no podLogs", queued)
	}
}
