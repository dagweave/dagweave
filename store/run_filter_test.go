package store

import (
	"strings"
	"testing"
	"time"
)

// runListFilter holds both stores to the Runs screen's filters: a phase keyword,
// one cluster, and a window, on the dispatched list and the adopted one alike.
func runListFilter(t *testing.T, s RunStore) {
	t.Helper()
	owner, _ := newID()
	prod, _ := newID()
	stage, _ := newID()
	now := time.Now()
	mk := func(conn, phase string, age time.Duration) {
		t.Helper()
		if _, err := s.CreateRun(Run{OwnerID: owner, ConnectorID: conn, WorkflowID: "wf", Phase: phase, CreatedAt: now.Add(-age)}); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}
	mk(prod, "FAILED", time.Hour)
	mk(prod, "ERROR", 2*time.Hour)
	mk(prod, "PENDING", 3*time.Hour)
	mk(stage, "RUNNING", 4*time.Hour)
	mk(stage, "SUCCEEDED", 40*24*time.Hour)

	for _, tc := range []struct {
		name string
		f    RunFilter
		want int
	}{
		{"nothing narrowed", RunFilter{}, 5},
		{"failed takes both failure phases", RunFilter{Phase: "failed"}, 2},
		{"running takes pending too", RunFilter{Phase: "running"}, 2},
		{"one cluster", RunFilter{ConnectorID: stage}, 2},
		{"a window", RunFilter{Since: now.Add(-30 * 24 * time.Hour)}, 4},
		{"all three", RunFilter{Phase: "running", ConnectorID: prod, Since: now.Add(-24 * time.Hour)}, 1},
		{"an upper bound", RunFilter{Until: now.Add(-90 * time.Minute)}, 4},
		{"the upper bound is exclusive", RunFilter{Until: now.Add(-time.Hour)}, 4},
		{"both bounds", RunFilter{Since: now.Add(-30 * 24 * time.Hour), Until: now.Add(-90 * time.Minute)}, 3},
	} {
		rows, err := s.ListRunsPaged(owner, "", 0, 0, false, tc.f)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(rows) != tc.want {
			t.Errorf("%s: %d runs, want %d", tc.name, len(rows), tc.want)
		}
	}

	if _, err := s.UpdateRunStatus(RunStatusUpdate{OwnerID: owner, ConnectorID: stage, ArgoUID: "u-1", SetArgoUID: "u-1",
		SetArgoName: "x", SetArgoNamespace: "argo", Phase: "FAILED", Adopt: true}); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if rows, _ := s.ListAdoptedRuns(owner, "", []string{prod, stage}, 0, 0, RunFilter{Phase: "failed", ConnectorID: prod}); len(rows) != 0 {
		t.Fatalf("the adopted list ignored the cluster filter: %+v", rows)
	}
	if rows, _ := s.ListAdoptedRuns(owner, "", []string{prod, stage}, 0, 0, RunFilter{Phase: "failed", ConnectorID: stage}); len(rows) != 1 {
		t.Fatalf("the adopted list filtered away its one failed run on that cluster: %+v", rows)
	}

	if rows, err := s.ListAdoptedRuns(owner, "", []string{prod, stage}, 0, 0, RunFilter{Until: now.Add(-time.Hour)}); err != nil || len(rows) != 0 {
		t.Fatalf("the adopted list ignored the upper bound: %+v (%v)", rows, err)
	}

	rejecter, _ := newID()
	ids := map[string]string{}
	for _, name := range []string{"rejected", "failed", "approved"} {
		id, err := s.CreateRun(Run{OwnerID: rejecter, ConnectorID: prod, WorkflowID: "wf", Phase: "FAILED", CreatedAt: now})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		ids[name] = id
	}
	for name, kind := range map[string]string{"rejected": RunRejected, "approved": "approved"} {
		if err := s.(RunDecisionStore).AddRunDecision(ids[name], rejecter, RunDecision{Kind: kind, Steps: "gate"}); err != nil {
			t.Fatalf("AddRunDecision: %v", err)
		}
	}
	for phase, want := range map[string]int{"rejected": 1, "Rejected": 1, "failed": 2} {
		rows, err := s.ListRunsPaged(rejecter, "", 0, 0, false, RunFilter{Phase: phase})
		if err != nil {
			t.Fatalf("%s: %v", phase, err)
		}
		if len(rows) != want {
			t.Errorf("%s: %d runs, want %d", phase, len(rows), want)
		}
		if strings.EqualFold(phase, "rejected") && len(rows) == 1 && rows[0].ID != ids["rejected"] {
			t.Errorf("%s: run %s, want the rejected one", phase, rows[0].ID)
		}
	}

	team, _ := newID()
	other, _ := newID()
	add := func(o, wf string, age time.Duration) {
		t.Helper()
		if _, err := s.CreateRun(Run{OwnerID: o, ConnectorID: prod, WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: now.Add(-age)}); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}
	add(team, "wf-a", time.Hour)
	add(team, "wf-a", 2*time.Hour)
	for range 3 {
		add(team, "wf-b", time.Minute)
	}
	add(other, "wf-a", time.Second)
	rows, err := s.ListRunsPaged(team, "", 3, 0, false, RunFilter{WorkflowID: "wf-a"})
	if err != nil {
		t.Fatalf("workflow: %v", err)
	}
	if len(rows) != 2 || rows[0].WorkflowID != "wf-a" || rows[1].WorkflowID != "wf-a" {
		t.Errorf("workflow: %+v, want the team's two wf-a runs", rows)
	}
}

func TestRunListFilter(t *testing.T) {
	runListFilter(t, NewMemory())
}
