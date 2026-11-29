package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// endRunServer is quotaServer with the run store wired, since the run override is
// mounted beside the plan and quota ones and gated by the same thing.
func endRunServer(t *testing.T) (*Server, *auth.MemoryStore, *store.Memory) {
	t.Helper()
	s, as, ms := auditedAdminServer(t)
	s.Runs = ms
	return s, as, ms
}

// endRun POSTs the override for one run of one team as email (empty = anonymous).
func endRun(t *testing.T, s *Server, as *auth.MemoryStore, email, teamID, runID string) *httptest.ResponseRecorder {
	t.Helper()
	var c *http.Cookie
	if email != "" {
		c = issueCookie(t, s, as, email)
	}
	return do(t, s, http.MethodPost, "/api/admin/teams/"+teamID+"/runs/"+runID+"/end", "", c)
}

// TestEndRunOverrideGivesBackASlotNothingElseCan: the reaper's second bound refuses a run at RUNNING whose Workflow the cluster deleted. Its age is no evidence, since a real thirty-hour job looks the same, so only an explicit override frees the slot.
func TestEndRunOverrideGivesBackASlotNothingElseCan(t *testing.T) {
	s, as, ms := endRunServer(t)
	started := time.Now().Add(-72 * time.Hour)

	runID, err := ms.CreateRun(store.Run{
		OwnerID: "alice@test", ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-ghost", ArgoUID: "uid-ghost", ArgoName: "dagweave-nightly-4672cefc",
		Phase: "RUNNING", CreatedAt: started, StartedAt: &started,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	w := endRun(t, s, as, "admin@test", "alice@test", runID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body)
	}
	var got endRunResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.RunID != runID || got.Phase != "FAILED" {
		t.Errorf("response = %+v, want %s at FAILED", got, runID)
	}

	run, err := ms.GetRun(runID, "alice@test")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Phase != "FAILED" || run.Message != endedByOperatorMessage {
		t.Errorf("run = %q/%q, want FAILED/%q", run.Phase, run.Message, endedByOperatorMessage)
	}
	if run.FinishedAt == nil {
		t.Error("ended run has no finish time; without one it sits in the history unfinished forever")
	}

	// The row is the whole accountability story for a write into somebody else's history.
	events, err := ms.ListAudit(store.AuditFilter{OwnerID: "alice@test", Action: auditActionAdminRunEnd, Limit: 10})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit rows for %s = %d, want 1", auditActionAdminRunEnd, len(events))
	}
	if events[0].ActorEmail != "admin@test" || events[0].ObjectID != runID {
		t.Errorf("audit row = %s on %s, want admin@test on %s", events[0].ActorEmail, events[0].ObjectID, runID)
	}
}

// TestEndRunOverrideRefusesEverythingItIsNotFor: the route writes a verdict a cluster never sent into another team's run history, so who may reach it and which runs it reaches both matter.
func TestEndRunOverrideRefusesEverythingItIsNotFor(t *testing.T) {
	s, as, ms := endRunServer(t)
	now := time.Now()

	runID, _ := ms.CreateRun(store.Run{
		OwnerID: "alice@test", ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-live", ArgoUID: "uid-live", Phase: "RUNNING", CreatedAt: now,
	})
	doneID, _ := ms.CreateRun(store.Run{
		OwnerID: "alice@test", ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-done", Phase: "SUCCEEDED", CreatedAt: now,
	})
	waitingID, _ := ms.CreateRun(store.Run{
		OwnerID: "alice@test", ConnectorID: "conn-1", WorkflowID: "wf",
		Phase: store.PhaseQueued, CreatedAt: now,
	})

	for _, c := range []struct {
		name, actor, team, run string
		want                   int
	}{
		{"the team's own owner", "alice@test", "alice@test", runID, http.StatusNotFound},
		{"nobody at all", "", "alice@test", runID, http.StatusNotFound},
		{"a run belonging to another team", "admin@test", "bob@test", runID, http.StatusNotFound},
		{"a run that already ended", "admin@test", "alice@test", doneID, http.StatusConflict},
		{"a run still in the queue", "admin@test", "alice@test", waitingID, http.StatusConflict},
	} {
		w := endRun(t, s, as, c.actor, c.team, c.run)
		if w.Code != c.want {
			t.Errorf("%s: status = %d, want %d (body %s)", c.name, w.Code, c.want, w.Body)
		}
	}

	live, _ := ms.GetRun(runID, "alice@test")
	if live.Phase != "RUNNING" {
		t.Errorf("the run under test is %q, want RUNNING: one of the refusals wrote anyway", live.Phase)
	}
	waiting, _ := ms.GetRun(waitingID, "alice@test")
	if waiting.Phase != store.PhaseQueued {
		t.Errorf("the queued run is %q, want QUEUED: cancel is what takes one of those out, and this must not have written to it", waiting.Phase)
	}
}
