package store

import (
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
}

func TestRunListFilter(t *testing.T) {
	runListFilter(t, NewMemory())
}
