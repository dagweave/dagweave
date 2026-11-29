package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// startRunning dispatches a run and reports it running under an Argo name.
func startRunning(t *testing.T, h *queueHarness) string {
	t.Helper()
	id := h.run(t)
	h.submits()
	run, err := h.store.GetRun(id, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, CommandID: run.CommandID,
		Phase: "RUNNING", SetArgoUID: "uid-1", SetArgoName: "hello-abc", SetArgoNamespace: "argo", SetArgoInstance: "inst-1",
	}); err != nil {
		t.Fatalf("report running: %v", err)
	}
	return id
}

// answerApplies acks every apply sent to the connector and keeps a copy.
func answerApplies(t *testing.T, h *queueHarness, ok bool) *[]*connectorv1.ApplyWorkflowTemplate {
	t.Helper()
	refusal := ""
	if !ok {
		refusal = "workflows.argoproj.io is forbidden"
	}
	sub := h.dispatcher.Subscribe(h.connID)
	seen := &[]*connectorv1.ApplyWorkflowTemplate{}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range h.dispatcher.drain(h.connID) {
				if a := cmd.GetApplyWorkflowTemplate(); a != nil {
					*seen = append(*seen, a)
					h.dispatcher.ResolveApply(h.connID, cmd.GetCommandId(), &connectorv1.ApplyResourceResult{Ok: ok, Error: refusal})
				}
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		h.dispatcher.Unsubscribe(h.connID, sub)
	})
	return seen
}

// The manifest carries spec.shutdown and nothing else, so the apply can't touch any other field.
func TestStopRunAppliesShutdownToItsWorkflow(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	seen := answerApplies(t, h, true)

	postStatus(t, h.http.URL+"/api/runs/"+id+"/stop", nil, http.StatusNoContent)

	if len(*seen) != 1 {
		t.Fatalf("stop sent %d applies, want 1", len(*seen))
	}
	a := (*seen)[0]
	if a.GetTarget().GetNamespace() != "argo" || a.GetTarget().GetArgoInstanceId() != "inst-1" {
		t.Fatalf("stop targeted %v, want the run's own namespace and instance", a.GetTarget())
	}
	want := "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: hello-abc\n  namespace: argo\nspec:\n  shutdown: Stop\n"
	if got := string(a.GetManifestYaml()); got != want {
		t.Fatalf("stop manifest =\n%s\nwant\n%s", got, want)
	}
	// Argo reports the ending; the stop itself leaves the phase alone.
	if got := h.phase(t, id); got != "RUNNING" {
		t.Fatalf("phase after stop = %q, want RUNNING until the cluster reports", got)
	}
}

func TestStopRunSaysWhenTheClusterRefuses(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	answerApplies(t, h, false)

	req, _ := http.NewRequest(http.MethodPost, h.http.URL+"/api/runs/"+id+"/stop", nil)
	req.Header.Set(csrfHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d (%s), want 502", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "is forbidden") {
		t.Fatalf("body = %q, want the cluster's own refusal", body)
	}
}

func TestStopRunRefusesWhatIsNotRunning(t *testing.T) {
	h := newQueueHarness(t, 5)
	answerApplies(t, h, true)

	// Dispatched, but the connector hasn't said where it landed.
	sent := h.run(t)
	postStatus(t, h.http.URL+"/api/runs/"+sent+"/stop", nil, http.StatusConflict)

	done := startRunning(t, h)
	h.finish(t, done)
	postStatus(t, h.http.URL+"/api/runs/"+done+"/stop", nil, http.StatusConflict)
}

func TestStopRunRefusesAnUnreachableConnector(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	postStatus(t, h.http.URL+"/api/runs/"+id+"/stop", nil, http.StatusServiceUnavailable)
	if n := len(h.dispatcher.drain(h.connID)); n != 0 {
		t.Fatalf("an unreachable stop left %d commands queued, want 0", n)
	}
}

// Terminate and suspend each name one spec field, so the apply can't touch any other.
func TestTerminateAndSuspendApplyOneSpecFieldEach(t *testing.T) {
	for _, c := range []struct{ path, spec string }{
		{"terminate", "shutdown: Terminate"},
		{"suspend", "suspend: true"},
	} {
		h := newQueueHarness(t, 5)
		id := startRunning(t, h)
		seen := answerApplies(t, h, true)

		postStatus(t, h.http.URL+"/api/runs/"+id+"/"+c.path, nil, http.StatusNoContent)

		if len(*seen) != 1 {
			t.Fatalf("%s sent %d applies, want 1", c.path, len(*seen))
		}
		want := "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: hello-abc\n  namespace: argo\nspec:\n  " + c.spec + "\n"
		if got := string((*seen)[0].GetManifestYaml()); got != want {
			t.Fatalf("%s manifest =\n%s\nwant\n%s", c.path, got, want)
		}
		if got := h.phase(t, id); got != "RUNNING" {
			t.Fatalf("phase after %s = %q, want RUNNING until the cluster reports", c.path, got)
		}
	}
}

func TestTerminateAndSuspendRefuseWhatIsNotRunningOrUnreachable(t *testing.T) {
	for _, path := range []string{"terminate", "suspend"} {
		h := newQueueHarness(t, 5)
		// Dispatched, but the connector hasn't said where it landed.
		postStatus(t, h.http.URL+"/api/runs/"+h.run(t)+"/"+path, nil, http.StatusConflict)

		done := startRunning(t, h)
		h.finish(t, done)
		postStatus(t, h.http.URL+"/api/runs/"+done+"/"+path, nil, http.StatusConflict)

		// Running, but the connector is gone, and nothing is queued for later.
		live := startRunning(t, h)
		postStatus(t, h.http.URL+"/api/runs/"+live+"/"+path, nil, http.StatusServiceUnavailable)
		if n := len(h.dispatcher.drain(h.connID)); n != 0 {
			t.Fatalf("an unreachable %s left %d commands queued, want 0", path, n)
		}
	}
}

func TestRunListNamesWhoStartedEachRun(t *testing.T) {
	as := auth.NewMemoryStore()
	if err := as.CreateUser(context.Background(), auth.User{ID: "u-1", Email: "tim@example.com"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{Auth: &Auth{Store: as}}
	rows := []runSummary{{ID: "a", ActorID: "u-1"}, {ID: "b"}, {ID: "c", ActorID: "gone"}, {ID: "d", ActorID: "u-1"}}
	s.fillActorEmails(context.Background(), rows)
	got := []string{rows[0].ActorEmail, rows[1].ActorEmail, rows[2].ActorEmail, rows[3].ActorEmail}
	want := []string{"tim@example.com", "", "", "tim@example.com"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actor emails = %q, want %q", got, want)
		}
	}
}

// The connector files a stopped workflow's reports under the stop's command id, which no run holds.
func TestReportsAfterAStopStillReachTheRun(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	runID, err := st.CreateRun(store.Run{OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: "wf-1", CommandID: "cmd-submit", Phase: "RUNNING", ArgoUID: "uid-1"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, dispatcher, nil)))
	defer srv.Close()
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)
	send := func(phase connectorv1.WorkflowPhase, msg string) store.Run {
		t.Helper()
		rs := client.ReportStatus(ctx)
		rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
		if err := rs.Send(&connectorv1.StatusUpdate{
			CommandId:   "cmd-stop",
			WorkflowRef: &connectorv1.WorkflowRef{Uid: "uid-1", Name: "hello-abc", Namespace: "argo"},
			Phase:       phase,
			Message:     msg,
		}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := rs.CloseAndReceive(); err != nil {
			t.Fatalf("CloseAndReceive: %v", err)
		}
		run, err := st.GetRun(runID, store.GlobalOwner)
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		return run
	}

	if run := send(connectorv1.WorkflowPhase_WORKFLOW_PHASE_PENDING, "updated"); run.Phase != "RUNNING" {
		t.Fatalf("the stop's own PENDING echo moved the run to %s", run.Phase)
	}
	run := send(connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED, "Stopped with strategy 'Stop'")
	if run.Phase != "FAILED" || run.Message != "Stopped with strategy 'Stop'" {
		t.Fatalf("run after the stop = %s %q, want FAILED with Argo's reason", run.Phase, run.Message)
	}
	if adopted, _ := st.ListAdoptedRuns(store.GlobalOwner, "", []string{connID}, 0, 0, store.RunFilter{}); len(adopted) != 0 {
		t.Fatalf("the stopped workflow was adopted as a second run: %+v", adopted)
	}
}
