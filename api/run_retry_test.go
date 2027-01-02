package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// answerControls acks every retry and resume sent to the connector and keeps a copy of each command.
// controls is what the stream promises, which is what the server gates on.
func answerControls(t *testing.T, h *queueHarness, controls bool) *[]*connectorv1.Command {
	t.Helper()
	sub := h.dispatcher.Subscribe(h.connID)
	h.dispatcher.MarkControlsRuns(h.connID, sub, controls)
	seen := &[]*connectorv1.Command{}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range h.dispatcher.drain(h.connID) {
				if cmd.GetRetryWorkflow() != nil || cmd.GetResumeWorkflow() != nil || cmd.GetApplyWorkflowTemplate() != nil {
					*seen = append(*seen, cmd)
					h.dispatcher.ResolveApply(h.connID, cmd.GetCommandId(), &connectorv1.ApplyResourceResult{Ok: true})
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

// startFailed is a run Argo reported Failed under its own name.
func startFailed(t *testing.T, h *queueHarness) string {
	t.Helper()
	id := startRunning(t, h)
	run, err := h.store.GetRun(id, store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, CommandID: run.CommandID, Phase: "FAILED",
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// The command names the run's own Workflow, namespace and Argo instance, and the run row is left to the cluster's report.
func TestRetryRunSendsTheRetryCommandForItsWorkflow(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startFailed(t, h)
	seen := answerControls(t, h, true)

	postStatus(t, h.http.URL+"/api/runs/"+id+"/retry", nil, http.StatusNoContent)

	if len(*seen) != 1 {
		t.Fatalf("retry sent %d commands, want 1", len(*seen))
	}
	m := (*seen)[0].GetRetryWorkflow()
	if m.GetWorkflowName() != "hello-abc" || m.GetTarget().GetNamespace() != "argo" || m.GetTarget().GetArgoInstanceId() != "inst-1" {
		t.Fatalf("retry = %v, want hello-abc in argo on inst-1", m)
	}
	if got := h.phase(t, id); got != "FAILED" {
		t.Fatalf("phase after retry = %q, want FAILED until the cluster reports", got)
	}
}

func TestResumeRunSendsTheResumeCommandForItsWorkflow(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	seen := answerControls(t, h, true)

	postStatus(t, h.http.URL+"/api/runs/"+id+"/resume", nil, http.StatusNoContent)

	if len(*seen) != 1 || (*seen)[0].GetResumeWorkflow().GetWorkflowName() != "hello-abc" {
		t.Fatalf("resume sent %v, want one ResumeWorkflow for hello-abc", *seen)
	}
}

func TestRetryAndResumeRefuseARunInTheWrongPhase(t *testing.T) {
	h := newQueueHarness(t, 5)
	seen := answerControls(t, h, true)

	running := startRunning(t, h)
	postStatus(t, h.http.URL+"/api/runs/"+running+"/retry", nil, http.StatusConflict)
	failed := startFailed(t, h)
	postStatus(t, h.http.URL+"/api/runs/"+failed+"/resume", nil, http.StatusConflict)
	// Dispatched, but the connector hasn't said where it landed.
	postStatus(t, h.http.URL+"/api/runs/"+h.run(t)+"/resume", nil, http.StatusConflict)
	if len(*seen) != 0 {
		t.Fatalf("refused actions still sent %d commands", len(*seen))
	}
}

// A connector that did not promise controls_runs is never sent the command, and the answer says why.
func TestRetryAndResumeRefuseAnOlderConnector(t *testing.T) {
	h := newQueueHarness(t, 5)
	failed := startFailed(t, h)
	running := startRunning(t, h)
	seen := answerControls(t, h, false)

	postStatus(t, h.http.URL+"/api/runs/"+failed+"/retry", nil, http.StatusConflict)
	postStatus(t, h.http.URL+"/api/runs/"+running+"/resume", nil, http.StatusConflict)
	if len(*seen) != 0 {
		t.Fatalf("an older connector was sent %d commands, want none", len(*seen))
	}
	if got := newReasonServer(h).runControlsReason(h.connID); got != errConnectorCannotControl.Error() {
		t.Fatalf("reason = %q, want the too-old message", got)
	}
}

func TestRetryRefusesAnUnreachableConnector(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startFailed(t, h)
	postStatus(t, h.http.URL+"/api/runs/"+id+"/retry", nil, http.StatusServiceUnavailable)
	if n := len(h.dispatcher.drain(h.connID)); n != 0 {
		t.Fatalf("an unreachable retry left %d commands queued, want 0", n)
	}
}

// Argo's whole-run retry does not reset a rejected step that another step depends on, and recording a retry would hide the rejection.
func TestRetryRefusesARejectedRun(t *testing.T) {
	h := newQueueHarness(t, 5)
	seen := answerControls(t, h, true)
	id := startRunning(t, h)
	run, err := h.store.GetRun(id, store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	report := func(phase, node string) {
		t.Helper()
		if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
			CommandID: run.CommandID, Phase: phase,
			Nodes: json.RawMessage(`[{"id":"s1","name":"approve-prod","phase":"` + node + `","type":"Suspend"}]`)}); err != nil {
			t.Fatal(err)
		}
	}
	report("RUNNING", "RUNNING")
	postStatus(t, h.http.URL+"/api/runs/"+id+"/terminate", nil, http.StatusNoContent)
	report("FAILED", "FAILED")
	var before runDetail
	getJSON(t, h.http.URL+"/api/runs/"+id, &before)
	if before.Rejection == nil {
		t.Fatal("the run was not recorded as rejected")
	}
	stored, _ := h.store.GetRun(id, store.GlobalOwner)
	*seen = nil

	for _, route := range []string{"/retry", "/nodes/s1/retry"} {
		var body struct {
			Error string `json:"error"`
		}
		postJSON(t, h.http.URL+"/api/runs/"+id+route, nil, http.StatusConflict, &body)
		if body.Error != errRunRejected.Error() || !strings.Contains(body.Error, "Re-run") {
			t.Fatalf("%s refused with %q, want the message naming Re-run", route, body.Error)
		}
	}
	if len(*seen) != 0 {
		t.Fatalf("a rejected run was sent %d commands, want none", len(*seen))
	}
	var after runDetail
	getJSON(t, h.http.URL+"/api/runs/"+id, &after)
	if after.Rejection == nil || after.Rejection.By != before.Rejection.By || after.Rejection.Steps != "approve-prod" {
		t.Fatalf("rejection = %+v, want %+v", after.Rejection, before.Rejection)
	}
	if now, _ := h.store.GetRun(id, store.GlobalOwner); len(now.DecisionList()) != len(stored.DecisionList()) {
		t.Fatalf("decisions went from %v to %v", stored.DecisionList(), now.DecisionList())
	}

	failed := startFailed(t, h)
	postStatus(t, h.http.URL+"/api/runs/"+failed+"/retry", nil, http.StatusNoContent)
	if len(*seen) != 1 || (*seen)[0].GetRetryWorkflow() == nil {
		t.Fatalf("an ordinary failed run's retry sent %v, want one RetryWorkflow", *seen)
	}
}

func newReasonServer(h *queueHarness) *Server { return &Server{Dispatcher: h.dispatcher} }
