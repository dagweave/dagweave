//go:build pg_integration

// Real-Postgres integration test for the per-workflow runs strip.
//
// The Memory store buckets with Go arithmetic, so it cannot catch the part of
// WorkflowsRunSeries that only exists in SQL: the floor() bucket expression, the
// numeric-to-float cast under it, GROUP BY on a computed column, and the owner_id
// predicate that keeps another owner's runs out of a strip. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresWorkflowsRunSeriesIntegration -v
package store

import (
	"testing"
	"time"
)

func TestPostgresWorkflowsRunSeriesIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	other, _ := newID()
	wf := "wf-strip"
	const count = 24
	bucket := time.Hour
	since := time.Now().Add(-count * bucket).Truncate(time.Second)

	at := func(o, phase string, d time.Duration) {
		if _, err := p.CreateRun(Run{OwnerID: o, WorkflowID: wf, Phase: phase, CreatedAt: since.Add(d)}); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}

	// Two runs on a bucket's own start, one failure, one in flight, one out of window.
	at(owner, "SUCCEEDED", 0)
	at(owner, "SUCCEEDED", bucket)
	at(owner, "FAILED", 3*bucket)
	at(owner, "RUNNING", 5*bucket)
	at(owner, "SUCCEEDED", -time.Second)
	// Excluded from the strip exactly as it is from WorkflowsHealth.
	if _, err := p.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: "FAILED", CreatedAt: since.Add(3 * bucket), Test: true}); err != nil {
		t.Fatalf("CreateRun test: %v", err)
	}
	// Another owner, same workflow id, same buckets, all failures.
	at(other, "FAILED", 0)
	at(other, "FAILED", 3*bucket)
	at(other, "FAILED", 5*bucket)

	rows, err := p.WorkflowsRunSeries(owner, since, bucket, count)
	if err != nil {
		t.Fatalf("WorkflowsRunSeries: %v", err)
	}
	s, ok := seriesByID(rows, wf)
	if !ok {
		t.Fatalf("no series for %s: %+v", wf, rows)
	}
	if len(s.Buckets) != count {
		t.Fatalf("got %d buckets, want the %d asked for", len(s.Buckets), count)
	}

	total, failed, running := seriesTotals(s.Buckets)
	if total != 4 || failed != 1 || running != 1 {
		t.Fatalf("strip = %d runs / %d failed / %d in flight, want 4/1/1: another tenant's or a test run is in it: %+v", total, failed, running, s.Buckets)
	}
	if s.Buckets[0].Total != 1 || s.Buckets[1].Total != 1 {
		t.Fatalf("a run on a bucket's own start belongs to that bucket: %+v", s.Buckets[:2])
	}
	if s.Buckets[3].Failed != 1 || s.Buckets[5].Running != 1 {
		t.Fatalf("outcome landed in the wrong bucket: %+v", s.Buckets)
	}

	// The strip and the row of numbers beside it must cover the same runs.
	health, err := p.WorkflowsHealth(owner, since, since.Add(count*bucket/2))
	if err != nil {
		t.Fatalf("WorkflowsHealth: %v", err)
	}
	h, ok := healthByID(health, wf)
	if !ok {
		t.Fatalf("no health row for %s: %+v", wf, health)
	}
	if total != h.Total || failed != h.Failed+h.Errored || running != h.Running {
		t.Fatalf("strip %d/%d/%d against row %d/%d/%d", total, failed, running, h.Total, h.Failed+h.Errored, h.Running)
	}
}
