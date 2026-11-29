//go:build pg_integration

// The same fixture and the same expected answers as cluster_pressure_test.go, put
// to a real Postgres with the embedded schema.sql applied.
//
// The memory store answers this by decoding the blob and walking it in Go. Postgres
// answers it with a jsonb containment test against a literal built in the query.
// Nothing but a real database can catch the containment fragment being wrong, the
// phase predicate drifting from the one the memory loop uses, or the partial index
// making the two disagree. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresClusterPressureIntegration -v
package store

import (
	"context"
	"strings"
	"testing"
)

func TestPostgresClusterPressureIntegration(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()
	loadPressureFixture(t, p)
	checkPressure(t, p)

	// Partial on the live phases, or the picker seq-scans every run ever finished.
	var indexdef string
	if err := p.pool.QueryRow(ctx,
		`SELECT indexdef FROM pg_indexes WHERE tablename = 'runs' AND indexname = 'idx_runs_live_cluster'`,
	).Scan(&indexdef); err != nil {
		t.Fatalf("idx_runs_live_cluster is not on the runs table: %v", err)
	}
	if !strings.Contains(indexdef, "WHERE") || !strings.Contains(indexdef, "connector_id") {
		t.Fatalf("idx_runs_live_cluster is %q, want a partial index over the cluster columns", indexdef)
	}

	// The count survives the run finishing.
	if _, err := p.CreateRun(Run{
		OwnerID: "team-a", ConnectorID: "later", ArgoInstanceID: "inst-1",
		CommandID: "cmd-later", Phase: "RUNNING", Nodes: []byte(stuckNode),
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := p.CountUnschedulableRunsOnCluster("later", "inst-1"); err != nil || n != 1 {
		t.Fatalf("a stuck run reports %d err=%v, want 1", n, err)
	}
	if _, err := p.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "team-a", ConnectorID: "later", CommandID: "cmd-later", Phase: "FAILED",
	}); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if n, err := p.CountUnschedulableRunsOnCluster("later", "inst-1"); err != nil || n != 0 {
		t.Fatalf("a finished run still reports %d stuck runs err=%v, want 0", n, err)
	}
}
