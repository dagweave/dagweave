//go:build pg_integration

// Real-Postgres integration test for the runtime percentiles the Executions table
// prints. The Memory store computes them in Go, so it cannot catch what only
// exists in SQL here: two more aggregate columns and a widened scan list, where a
// slipped position silently files the failures' median as a trend count. Both
// backends are run over the same seeded runs and their answers compared, which is
// the agreement the queries claim in their comments. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRuntimePercentilesIntegration -v
package store

import (
	"testing"
	"time"
)

func TestPostgresRuntimePercentilesIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	wf := "wf-timing"
	now := time.Now().Truncate(time.Second)
	since := now.Add(-24 * time.Hour)
	mid := now.Add(-12 * time.Hour)

	timed := func(phase string, ago time.Duration, durSec int) Run {
		created := now.Add(-ago)
		r := Run{OwnerID: owner, WorkflowID: wf, Phase: phase, CreatedAt: created}
		if durSec > 0 {
			st := created
			fin := created.Add(time.Duration(durSec) * time.Second)
			r.StartedAt, r.FinishedAt = &st, &fin
		}
		return r
	}

	// Every success ran 60s and every timed failure 2400s, forty times the gap.
	rows := []Run{}
	for i := 0; i < 20; i++ {
		rows = append(rows, timed("SUCCEEDED", time.Duration(i+1)*time.Minute, 60))
	}
	for i := 0; i < 5; i++ {
		rows = append(rows, timed("FAILED", time.Duration(i+1)*time.Minute, 2400))
	}
	rows = append(rows, timed("ERROR", 30*time.Minute, 2400))
	rows = append(rows, timed("FAILED", 40*time.Minute, 0))
	for _, r := range rows {
		if _, err := p.CreateRun(r); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}

	health, err := p.WorkflowsHealth(owner, since, mid)
	if err != nil {
		t.Fatalf("WorkflowsHealth: %v", err)
	}
	h, ok := healthByID(health, wf)
	if !ok {
		t.Fatalf("no health row for %s: %+v", wf, health)
	}
	if h.RuntimeSamples != 20 || h.RuntimeP50Sec != 60 || h.RuntimeP95Sec != 60 {
		t.Fatalf("success percentiles = %v/%v over %d runs, want 60/60 over 20; a timed failure reached them",
			h.RuntimeP50Sec, h.RuntimeP95Sec, h.RuntimeSamples)
	}
	if h.FailedRuntimeSamples != 6 || h.FailedRuntimeP50Sec != 2400 {
		t.Fatalf("failed median = %v over %d runs, want 2400 over 6", h.FailedRuntimeP50Sec, h.FailedRuntimeSamples)
	}

	// The Go aggregation the query mirrors, over the very same runs.
	want := computeWorkflowHealth(wf, rows, mid)
	if h.Total != want.Total || h.Succeeded != want.Succeeded || h.Failed != want.Failed || h.Errored != want.Errored {
		t.Fatalf("counts: postgres %+v, memory %+v", h, want)
	}
	if h.RuntimeSamples != want.RuntimeSamples || h.RuntimeP50Sec != want.RuntimeP50Sec || h.RuntimeP95Sec != want.RuntimeP95Sec {
		t.Fatalf("success percentiles: postgres %v/%v over %d, memory %v/%v over %d",
			h.RuntimeP50Sec, h.RuntimeP95Sec, h.RuntimeSamples,
			want.RuntimeP50Sec, want.RuntimeP95Sec, want.RuntimeSamples)
	}
	if h.FailedRuntimeSamples != want.FailedRuntimeSamples || h.FailedRuntimeP50Sec != want.FailedRuntimeP50Sec {
		t.Fatalf("failed median: postgres %v over %d, memory %v over %d",
			h.FailedRuntimeP50Sec, h.FailedRuntimeSamples, want.FailedRuntimeP50Sec, want.FailedRuntimeSamples)
	}
	// The trend counts sit after the new columns in the scan list.
	if h.RecentTerminal != want.RecentTerminal || h.PriorTerminal != want.PriorTerminal ||
		h.RecentFailed != want.RecentFailed || h.PriorFailed != want.PriorFailed {
		t.Fatalf("trend halves: postgres %d/%d and %d/%d, memory %d/%d and %d/%d",
			h.RecentFailed, h.RecentTerminal, h.PriorFailed, h.PriorTerminal,
			want.RecentFailed, want.RecentTerminal, want.PriorFailed, want.PriorTerminal)
	}

	// The per-workflow modal reads the other query, which has the same two columns.
	met, err := p.WorkflowMetrics(owner, wf, since)
	if err != nil {
		t.Fatalf("WorkflowMetrics: %v", err)
	}
	if met.RuntimeSamples != 20 || met.RuntimeAvgSec != 60 || met.RuntimeP95Sec != 60 {
		t.Fatalf("metrics runtimes = avg %v / p95 %v over %d runs, want 60/60 over 20",
			met.RuntimeAvgSec, met.RuntimeP95Sec, met.RuntimeSamples)
	}
	if met.FailedRuntimeSamples != 6 || met.FailedRuntimeP50Sec != 2400 {
		t.Fatalf("metrics failed median = %v over %d runs, want 2400 over 6", met.FailedRuntimeP50Sec, met.FailedRuntimeSamples)
	}
}
