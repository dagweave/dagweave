//go:build pg_integration

// Real-Postgres integration test for the runs.test column.
//
// The memory store round-trips a Go struct trivially, so it can't catch a missing
// column, a wrong scan order, or a broken `NOT test` / `($n OR NOT test)` predicate
// in the SQL. Only a real Postgres, with the embedded migrations applied
// exactly as in production, can. This test stands one up (reusing startPostgres from
// postgres_integration_test.go), writes a test run and a real run, and asserts the
// column round-trips and that every place the flag matters behaves: the test
// run is metrics-excluded (WorkflowMetrics) and hidden from the history list
// by default (ListRunsPaged / ListRunsByWorkflow), surfacing only with
// includeTest=true.
//
// Gated behind the pg_integration build tag (needs docker), so excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunTestFlagIntegration -v
package store

import (
	"testing"
	"time"
)

func TestPostgresRunTestFlagIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	wf := "wf-test-flag"
	now := time.Now()
	since := now.Add(-time.Hour)

	// A real run and a test run of the same workflow. The test run is FAILED so, were
	// it counted, it would drag the success rate below 100%.
	realID, err := p.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: "SUCCEEDED", Source: "manual", CreatedAt: now})
	if err != nil {
		t.Fatalf("CreateRun real: %v", err)
	}
	testID, err := p.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: "FAILED", Source: RunSourceTest, Test: true, CreatedAt: now})
	if err != nil {
		t.Fatalf("CreateRun test: %v", err)
	}

	// (a) The test column round-trips through the real schema.
	if got, err := p.GetRun(testID, owner); err != nil || !got.Test {
		t.Fatalf("GetRun test: Test=%v err=%v, want Test=true", got.Test, err)
	}
	if got, err := p.GetRun(realID, owner); err != nil || got.Test {
		t.Fatalf("GetRun real: Test=%v err=%v, want Test=false", got.Test, err)
	}

	// (b) Health metrics exclude the test run: the failed test must not skew success.
	wm, err := p.WorkflowMetrics(owner, wf, since)
	if err != nil {
		t.Fatalf("WorkflowMetrics: %v", err)
	}
	if wm.Total != 1 || wm.Succeeded != 1 || wm.Failed != 0 || wm.SuccessRate != 1.0 {
		t.Fatalf("WorkflowMetrics included the test run: %+v (want total=1 succeeded=1 rate=1.0)", wm)
	}
	for _, sc := range wm.Sources {
		if sc.Source == RunSourceTest {
			t.Fatalf("metrics source breakdown leaked the test run: %+v", wm.Sources)
		}
	}

	// (c) History hides the test run by default; includeTest=true surfaces it.
	def, err := p.ListRunsPaged(owner, "", 0, 0, false, RunFilter{})
	if err != nil {
		t.Fatalf("ListRunsPaged: %v", err)
	}
	if len(def) != 1 || def[0].ID != realID {
		t.Fatalf("ListRunsPaged default = %+v, want only the real run", def)
	}
	if all, _ := p.ListRunsPaged(owner, "", 0, 0, true, RunFilter{}); len(all) != 2 {
		t.Fatalf("ListRunsPaged includeTest = %d rows, want 2", len(all))
	}
	byWf, err := p.ListRunsByWorkflow(owner, wf, "", false, time.Time{}, 0, 0, nil)
	if err != nil {
		t.Fatalf("ListRunsByWorkflow: %v", err)
	}
	if len(byWf) != 1 || byWf[0].ID != realID {
		t.Fatalf("ListRunsByWorkflow default = %+v, want only the real run", byWf)
	}
	if all, _ := p.ListRunsByWorkflow(owner, wf, "", true, time.Time{}, 0, 0, nil); len(all) != 2 {
		t.Fatalf("ListRunsByWorkflow includeTest = %d rows, want 2", len(all))
	}
}

// TestPostgresRunWindowIntegration covers the since bound in SQL rather than in
// Go. Two things only a real server can answer: that LIMIT applies after the
// window so a page is spent inside it, and that a zero time.Time is a timestamptz
// Postgres accepts, since every unwindowed run list sends one and would 500.
func TestPostgresRunWindowIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	wf := "wf-window"
	now := time.Now()

	for i := 0; i < 3; i++ {
		if _, err := p.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: now.Add(-time.Duration(i+1) * time.Hour)}); err != nil {
			t.Fatalf("CreateRun recent: %v", err)
		}
	}
	for i := 0; i < 20; i++ {
		if _, err := p.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: now.Add(-time.Duration(i+2) * 24 * time.Hour)}); err != nil {
			t.Fatalf("CreateRun old: %v", err)
		}
	}
	since := now.Add(-24 * time.Hour)

	in, err := p.ListRunsByWorkflow(owner, wf, "", false, since, 25, 0, nil)
	if err != nil {
		t.Fatalf("ListRunsByWorkflow since: %v", err)
	}
	if len(in) != 3 {
		t.Fatalf("got %d rows, want the 3 inside the window", len(in))
	}
	for _, r := range in {
		if r.CreatedAt.Before(since) {
			t.Fatalf("row created %v is older than the bound %v", r.CreatedAt, since)
		}
	}

	// LIMIT after the bound: a two-row page is two of the window's three.
	if page, _ := p.ListRunsByWorkflow(owner, wf, "", false, since, 2, 2, nil); len(page) != 1 {
		t.Fatalf("offset 2 inside the window = %d rows, want 1", len(page))
	}

	all, err := p.ListRunsByWorkflow(owner, wf, "", false, time.Time{}, 200, 0, nil)
	if err != nil {
		t.Fatalf("ListRunsByWorkflow with the zero time: %v", err)
	}
	if len(all) != 23 {
		t.Fatalf("the zero time is not a filter: got %d rows, want all 23", len(all))
	}
}

// The Postgres half of runListFilter: sqlRunFilter against the real columns.
func TestPostgresRunListFilter(t *testing.T) {
	runListFilter(t, startPostgres(t))
}
