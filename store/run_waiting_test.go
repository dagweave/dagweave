package store

import (
	"encoding/json"
	"testing"
	"time"
)

// runWaitingIsNotRunning holds both stores to one split: a run waiting for an approval is
// counted and listed as that, and not as running. A rejected run still live is running.
func runWaitingIsNotRunning(t *testing.T, s RunStore) {
	t.Helper()
	owner, _ := newID()
	now := time.Now()
	ids := map[string]string{}
	for _, name := range []string{"plain", "waiting", "rejected", "done"} {
		cmd, _ := newID()
		id, err := s.CreateRun(Run{OwnerID: owner, ConnectorID: "conn-1", WorkflowID: "wf", CommandID: cmd, Phase: "PENDING", CreatedAt: now})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		ids[name] = id
		u := RunStatusUpdate{OwnerID: owner, ConnectorID: "conn-1", CommandID: cmd, Phase: "RUNNING"}
		switch name {
		case "waiting", "rejected":
			u.Nodes = json.RawMessage(`[{"id":"b","name":"gate","phase":"RUNNING","type":"Suspend"}]`)
		case "done":
			u.Phase = "SUCCEEDED"
		}
		if _, err := s.UpdateRunStatus(u); err != nil {
			t.Fatalf("UpdateRunStatus: %v", err)
		}
	}
	if err := s.(RunDecisionStore).AddRunDecision(ids["rejected"], owner, RunDecision{Kind: RunRejected, Steps: "gate", At: now.Add(time.Minute)}); err != nil {
		t.Fatalf("AddRunDecision: %v", err)
	}

	for phase, want := range map[string]int{"running": 2, "approval": 1} {
		all, err := s.ListRunsPaged(owner, "", 0, 0, false, RunFilter{Phase: phase})
		if err != nil || len(all) != want {
			t.Errorf("ListRunsPaged %s: %d runs (%v), want %d", phase, len(all), err, want)
		}
		one, err := s.ListRunsByWorkflow(owner, "wf", phase, false, time.Time{}, 50, 0, nil)
		if err != nil || len(one) != want {
			t.Errorf("ListRunsByWorkflow %s: %d runs (%v), want %d", phase, len(one), err, want)
		}
	}

	since := now.Add(-time.Hour)
	health, err := s.WorkflowsHealth(owner, since, now.Add(-time.Minute))
	if err != nil || len(health) != 1 || health[0].Total != 4 || health[0].Running != 2 || health[0].NeedsApproval != 1 {
		t.Errorf("health = %+v (%v), want 4 runs, 2 running, 1 needing approval", health, err)
	}
	one, err := s.WorkflowMetrics(owner, "wf", since)
	if err != nil || one.Total != 4 || one.Running != 2 || one.NeedsApproval != 1 {
		t.Errorf("WorkflowMetrics = %+v (%v), want 4 runs, 2 running, 1 needing approval", one, err)
	}
	all, err := s.OwnerMetrics(owner, since)
	if err != nil || all.Total != 4 || all.Running != 2 || all.NeedsApproval != 1 {
		t.Errorf("OwnerMetrics = %+v (%v), want 4 runs, 2 running, 1 needing approval", all, err)
	}
}

func TestRunWaitingIsNotRunning(t *testing.T) {
	runWaitingIsNotRunning(t, NewMemory())
}
