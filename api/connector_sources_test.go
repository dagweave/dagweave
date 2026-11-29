package api

import (
	"context"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// sentCommand waits for the one command a source put on the connector's buffer.
func sentCommand(t *testing.T, d *Dispatcher, connectorID string) *connectorv1.Command {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		cmds := d.buffer[connectorID]
		d.mu.Unlock()
		if len(cmds) > 0 {
			return cmds[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no command reached the connector's buffer")
	return nil
}

func TestNodePodNameSetsTheTemplateBeforeTheHash(t *testing.T) {
	run := store.Run{ArgoName: "wf-1", Nodes: []byte(`[{"id":"wf-1","templateName":"main"},{"id":"wf-1-123","templateName":"flaky"},{"id":"wf-1-456"}]`)}
	for id, want := range map[string]string{"wf-1": "wf-1", "wf-1-123": "wf-1-flaky-123", "wf-1-456": "wf-1-456", "other": "other"} {
		if got := nodePodName(run, id); got != want {
			t.Errorf("node %s: pod %s, want %s", id, got, want)
		}
	}
}

func TestConnectorSourcesPodEventsRoundTrip(t *testing.T) {
	d := NewDispatcher()
	src := ConnectorSources{Dispatcher: d}
	type out struct {
		ev  []PodEvent
		err error
	}
	done := make(chan out, 1)
	go func() {
		ev, err := src.PodEvents(context.Background(), store.Run{ConnectorID: "c1", ArgoNamespace: "argo", ArgoInstanceID: "i1"}, "pod-1")
		done <- out{ev, err}
	}()

	cmd := sentCommand(t, d, "c1")
	g := cmd.GetGetPodEvents()
	if g.GetPodName() != "pod-1" || g.GetTarget().GetNamespace() != "argo" || g.GetTarget().GetArgoInstanceId() != "i1" {
		t.Fatalf("command = %v", cmd)
	}
	now := time.Now()
	d.resolveLocal(&connectorv1.StatusUpdate{CommandId: cmd.GetCommandId(), PodEventsResult: &connectorv1.PodEventsResult{
		Events: []*connectorv1.PodEvent{{Type: "Warning", Reason: "BackOff", Message: "m", Count: 4, FirstSeen: timestamppb.New(now), LastSeen: timestamppb.New(now)}},
	}})

	got := <-done
	if got.err != nil || len(got.ev) != 1 || got.ev[0].Reason != "BackOff" || got.ev[0].Count != 4 {
		t.Fatalf("events = %v, err = %v", got.ev, got.err)
	}
}

func TestConnectorSourcesArchiveRoundTripAndError(t *testing.T) {
	d := NewDispatcher()
	src := ConnectorSources{Dispatcher: d}
	type out struct {
		wf  []*connectorv1.StatusUpdate
		err error
	}
	done := make(chan out, 1)
	go func() {
		wf, err := src.ListArchived(context.Background(), "c1", ArchiveQuery{Namespace: "argo", NamePrefix: "nightly", Limit: 9})
		done <- out{wf, err}
	}()
	cmd := sentCommand(t, d, "c1")
	l := cmd.GetListArchivedWorkflows()
	if l.GetNamePrefix() != "nightly" || l.GetLimit() != 9 || l.GetTarget().GetNamespace() != "argo" {
		t.Fatalf("command = %v", cmd)
	}
	d.resolveLocal(&connectorv1.StatusUpdate{CommandId: cmd.GetCommandId(), ListArchivedWorkflowsResult: &connectorv1.ListArchivedWorkflowsResult{
		Workflows: []*connectorv1.StatusUpdate{{WorkflowRef: &connectorv1.WorkflowRef{Name: "nightly-1"}}},
	}})
	if got := <-done; got.err != nil || len(got.wf) != 1 {
		t.Fatalf("workflows = %v, err = %v", got.wf, got.err)
	}

	go func() {
		wf, err := src.ListArchived(context.Background(), "c2", ArchiveQuery{})
		done <- out{wf, err}
	}()
	cmd = sentCommand(t, d, "c2")
	d.resolveLocal(&connectorv1.StatusUpdate{CommandId: cmd.GetCommandId(), ListArchivedWorkflowsResult: &connectorv1.ListArchivedWorkflowsResult{Error: "no argo-server"}})
	if got := <-done; got.err == nil {
		t.Fatal("the connector's refusal was lost")
	}
}
