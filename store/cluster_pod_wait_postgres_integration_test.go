//go:build pg_integration

// The same fixture and expected answers as cluster_pod_wait_test.go, run against a real
// Postgres with the embedded schema applied.
//
// Memory decodes the blob and subtracts in Go; Postgres runs percentile_disc over a lateral
// unnest of the same jsonb and casts the timestamps itself. Only a real database catches the
// lateral erroring on a null nodes column, the regex guard admitting a string Go's RFC3339
// rejects, percentile_disc landing on a different element from medianWait, or the skew
// filter sitting on the wrong side of the subquery.
//
//	go test -tags pg_integration ./store/ -run TestPostgresClusterPodWaitIntegration -v
package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPostgresClusterPodWaitIntegration(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()
	loadWaitFixture(t, p)
	checkWaits(t, p)

	// 0003 is partial on live runs and cannot serve a question that sees finished
	// ones, so 0015 adds the index that can.
	var indexdef string
	if err := p.pool.QueryRow(ctx,
		`SELECT indexdef FROM pg_indexes WHERE tablename = 'runs' AND indexname = 'idx_runs_cluster_created'`,
	).Scan(&indexdef); err != nil {
		t.Fatalf("idx_runs_cluster_created is not on the runs table: %v", err)
	}
	if strings.Contains(indexdef, "WHERE") || !strings.Contains(indexdef, "created_at") {
		t.Fatalf("idx_runs_cluster_created is %q, want an unfiltered index reaching created_at", indexdef)
	}
	assertNullNodesSurvive(t, p)
}

// assertNullNodesSurvive covers the null nodes column every run carries before its
// first status update. jsonb_array_elements errors on it unless the CASE catches
// it first, and that error would take down the whole cluster's answer.
func assertNullNodesSurvive(t *testing.T, p *Postgres) {
	t.Helper()
	if _, err := p.CreateRun(Run{
		OwnerID: "team-a", ConnectorID: "nonodes", ArgoInstanceID: "inst-1",
		Phase: "RUNNING", CreatedAt: waitFixtureBase,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := p.ClusterPodWait("nonodes", "inst-1", waitFixtureBase.Add(-time.Hour))
	if err != nil {
		t.Fatalf("a run with no nodes at all failed the query: %v", err)
	}
	if got.Known() {
		t.Fatalf("a run with no nodes reports %v over %d samples", got.Typical, got.Samples)
	}
}
