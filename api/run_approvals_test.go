package api

import (
	"encoding/json"
	"net/http"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"google.golang.org/protobuf/proto"

	"github.com/dagweave/dagweave/store"
)

// A Suspend step that waits shows on the run, a resume records what it let go, and a second
// resume with nothing waiting is in the audit trail but is not shown as an approval.
func TestRunDetailNamesWhatWaitsAndWhoApproved(t *testing.T) {
	h := newQueueHarness(t, 5)
	h.srv.Audit = h.store
	id := startRunning(t, h)
	answerControls(t, h, true)
	run, _ := h.store.GetRun(id, store.GlobalOwner)
	report := func(nodes string) {
		t.Helper()
		if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
			CommandID: run.CommandID, Phase: "RUNNING", Nodes: json.RawMessage(nodes)}); err != nil {
			t.Fatal(err)
		}
	}
	detail := func() runDetail {
		t.Helper()
		var d runDetail
		getJSON(t, h.http.URL+"/api/runs/"+id, &d)
		return d
	}

	report(`[{"id":"s1","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`)
	if d := detail(); d.AwaitingStep != "approve-prod" || len(d.Approvals) != 0 {
		t.Fatalf("awaiting %q approvals %v, want approve-prod and none", d.AwaitingStep, d.Approvals)
	}
	var list []runSummary
	getJSON(t, h.http.URL+"/api/runs?phase=approval", &list)
	if len(list) != 1 || list[0].AwaitingStep != "approve-prod" {
		t.Fatalf("phase=approval listed %+v, want the one waiting run", list)
	}

	postStatus(t, h.http.URL+"/api/runs/"+id+"/resume", nil, http.StatusNoContent)
	report(`[{"id":"s1","name":"approve-prod","phase":"SUCCEEDED","type":"Suspend"}]`)
	d := detail()
	if d.AwaitingStep != "" || len(d.Approvals) != 1 || d.Approvals[0].Steps != "approve-prod" {
		t.Fatalf("after approval: awaiting %q approvals %+v, want none waiting and one approval of approve-prod", d.AwaitingStep, d.Approvals)
	}

	// Two approvers raced: the second finds nothing waiting. Its audit row exists but is no approval.
	postStatus(t, h.http.URL+"/api/runs/"+id+"/resume", nil, http.StatusNoContent)
	if d := detail(); len(d.Approvals) != 1 {
		t.Fatalf("approvals = %+v after a second resume with nothing waiting, want still one", d.Approvals)
	}
	rows, _ := h.store.ListAudit(store.AuditFilter{OwnerID: run.OwnerID, ObjectID: id, Action: auditActionRunResume})
	if len(rows) != 2 {
		t.Fatalf("audit rows = %d, want both resumes kept", len(rows))
	}
}

// A Suspend step with a duration only waits on a timer, so its run is not one to approve. A
// connector that does not send the duration reads as before.
func TestTimedSuspendIsNotAnApproval(t *testing.T) {
	for _, c := range []struct {
		name     string
		duration *string
		listed   int
	}{
		{"timed", proto.String("30m"), 0},
		{"no field", nil, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newQueueHarness(t, 5)
			id := startRunning(t, h)
			run, _ := h.store.GetRun(id, store.GlobalOwner)
			u := statusUpdateToPatch(&connectorv1.StatusUpdate{
				CommandId: run.CommandID,
				Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
				Nodes: []*connectorv1.NodeStatus{{Id: "s1", Name: "cool-off", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
					NodeType: "Suspend", SuspendDuration: c.duration}},
			})
			u.OwnerID, u.ConnectorID = run.OwnerID, run.ConnectorID
			if _, err := h.store.UpdateRunStatus(u); err != nil {
				t.Fatal(err)
			}
			var d runDetail
			getJSON(t, h.http.URL+"/api/runs/"+id, &d)
			want := ""
			if c.duration != nil {
				want = *c.duration
			}
			if len(d.Nodes) != 1 || d.Nodes[0].SuspendDuration != want {
				t.Fatalf("nodes = %+v, want one with duration %q", d.Nodes, want)
			}
			var list []runSummary
			getJSON(t, h.http.URL+"/api/runs?phase=approval", &list)
			if len(list) != c.listed {
				t.Fatalf("phase=approval listed %d runs, want %d", len(list), c.listed)
			}
		})
	}
}
