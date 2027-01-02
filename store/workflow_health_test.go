package store

import (
	"errors"
	"testing"
	"time"
)

// seedHealth adds one run, ago before now, with the given duration when it has one.
func seedHealth(m *Memory, workflowID, phase string, ago time.Duration, durSec int) {
	now := time.Now()
	created := now.Add(-ago)
	r := Run{OwnerID: "alice", WorkflowID: workflowID, Phase: phase, CreatedAt: created}
	if durSec > 0 {
		st := created
		fin := created.Add(time.Duration(durSec) * time.Second)
		r.StartedAt, r.FinishedAt = &st, &fin
	}
	m.CreateRun(r)
}

func healthByID(rows []WorkflowHealth, id string) (WorkflowHealth, bool) {
	for _, h := range rows {
		if h.WorkflowID == id {
			return h, true
		}
	}
	return WorkflowHealth{}, false
}

// TestWorkflowsHealthKeepsWorkflowsApart covers the core requirement: two workflows with wildly
// different runtimes must not pool into one percentile.
func TestWorkflowsHealthKeepsWorkflowsApart(t *testing.T) {
	m := NewMemory()
	for i := 0; i < 4; i++ {
		seedHealth(m, "slow", "SUCCEEDED", time.Duration(i+1)*time.Hour, 2400)
		seedHealth(m, "fast", "SUCCEEDED", time.Duration(i+1)*time.Hour, 90)
	}

	rows, err := m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	if err != nil {
		t.Fatalf("WorkflowsHealth: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("want a row per workflow, got %d: %+v", len(rows), rows)
	}
	slow, _ := healthByID(rows, "slow")
	fast, _ := healthByID(rows, "fast")
	if slow.RuntimeP50Sec != 2400 {
		t.Fatalf("slow p50 = %v, want 2400 (its own runs only)", slow.RuntimeP50Sec)
	}
	if fast.RuntimeP50Sec != 90 {
		t.Fatalf("fast p50 = %v, want 90 (its own runs only)", fast.RuntimeP50Sec)
	}
}

// TestWorkflowsHealthSmallSampleReportsItsSize proves a caller can tell a p95
// over three runs from one over three hundred: the count travels with the value,
// which is the evidence the display rule needs to suppress it.
func TestWorkflowsHealthSmallSampleReportsItsSize(t *testing.T) {
	m := NewMemory()
	seedHealth(m, "wf-1", "SUCCEEDED", 3*time.Hour, 10)
	seedHealth(m, "wf-1", "SUCCEEDED", 2*time.Hour, 20)
	seedHealth(m, "wf-1", "SUCCEEDED", time.Hour, 900)

	rows, _ := m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	h, ok := healthByID(rows, "wf-1")
	if !ok {
		t.Fatalf("no row for wf-1: %+v", rows)
	}
	if h.RuntimeSamples != 3 {
		t.Fatalf("RuntimeSamples = %d, want 3", h.RuntimeSamples)
	}
	if h.RuntimeP95Sec <= h.RuntimeP50Sec {
		t.Fatalf("p95 %v should sit above p50 %v", h.RuntimeP95Sec, h.RuntimeP50Sec)
	}
}

// TestWorkflowsHealthSamplesCountSuccessesOnly pins the number the table discloses
// beside a percentile. The failures here are timed and slow, so only the phase
// filter can keep them out.
func TestWorkflowsHealthSamplesCountSuccessesOnly(t *testing.T) {
	m := NewMemory()
	for i := 0; i < 10; i++ {
		seedHealth(m, "wf-1", "SUCCEEDED", time.Duration(i+1)*time.Hour, 60)
	}
	for i := 0; i < 5; i++ {
		seedHealth(m, "wf-1", "FAILED", time.Duration(i+1)*time.Hour, 2400)
	}

	rows, _ := m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	h, _ := healthByID(rows, "wf-1")
	if h.Total != 15 || h.Succeeded != 10 || h.Failed != 5 {
		t.Fatalf("row = %+v, want 15 runs, 10 succeeded, 5 failed", h)
	}
	if h.RuntimeSamples != 10 {
		t.Fatalf("RuntimeSamples = %d, want 10: the 5 timed failures are not in the percentile", h.RuntimeSamples)
	}
	if h.RuntimeP95Sec != 60 {
		t.Fatalf("p95 = %v, want 60: a 40-minute failure must not reach it", h.RuntimeP95Sec)
	}
}

// TestWorkflowsHealthTimesFailuresSeparately is the arithmetic the tooltip rests on: the timeouts
// here are forty times slower than every success, so folding even one of them into the success
// percentiles moves p50 and p95, and dropping them entirely leaves the row unable to tell a
// 40-minute timeout from an 8-second config error.
func TestWorkflowsHealthTimesFailuresSeparately(t *testing.T) {
	m := NewMemory()
	for i := 0; i < 20; i++ {
		seedHealth(m, "wf-1", "SUCCEEDED", time.Duration(i+1)*time.Minute, 60)
	}
	for i := 0; i < 5; i++ {
		seedHealth(m, "wf-1", "FAILED", time.Duration(i+1)*time.Minute, 2400)
	}
	seedHealth(m, "wf-1", "ERROR", 30*time.Minute, 2400)

	rows, _ := m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	h, _ := healthByID(rows, "wf-1")
	if h.RuntimeSamples != 20 {
		t.Fatalf("RuntimeSamples = %d, want 20; the 6 timed failures are not in the percentile", h.RuntimeSamples)
	}
	if h.RuntimeP50Sec != 60 || h.RuntimeP95Sec != 60 {
		t.Fatalf("p50/p95 = %v/%v, want 60/60; every success ran 60s, so a 40-minute failure reached them",
			h.RuntimeP50Sec, h.RuntimeP95Sec)
	}
	// FAILED and ERROR are both failures, so all six are in the failed median.
	if h.FailedRuntimeSamples != 6 {
		t.Fatalf("FailedRuntimeSamples = %d, want 6", h.FailedRuntimeSamples)
	}
	if h.FailedRuntimeP50Sec != 2400 {
		t.Fatalf("failed p50 = %v, want 2400: the failures' own median, not the successes'", h.FailedRuntimeP50Sec)
	}
}

// TestWorkflowsHealthUntimedFailureIsNotAMedian keeps the failed median from
// overclaiming the way the success percentile did: a failure with no timestamps
// counts as a failure and contributes no duration.
func TestWorkflowsHealthUntimedFailureIsNotAMedian(t *testing.T) {
	m := NewMemory()
	seedHealth(m, "wf-1", "SUCCEEDED", time.Hour, 30)
	seedHealth(m, "wf-1", "FAILED", 2*time.Hour, 0)
	seedHealth(m, "wf-1", "FAILED", 3*time.Hour, 900)

	rows, _ := m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	h, _ := healthByID(rows, "wf-1")
	if h.Failed != 2 {
		t.Fatalf("Failed = %d, want 2", h.Failed)
	}
	if h.FailedRuntimeSamples != 1 || h.FailedRuntimeP50Sec != 900 {
		t.Fatalf("failed median = %v over %d runs, want 900 over 1", h.FailedRuntimeP50Sec, h.FailedRuntimeSamples)
	}
}

// TestWorkflowsHealthCountsWithoutTimestamps covers a run that succeeded but was
// never timed: it counts toward the success rate and not toward the percentiles.
func TestWorkflowsHealthCountsWithoutTimestamps(t *testing.T) {
	m := NewMemory()
	seedHealth(m, "wf-1", "SUCCEEDED", time.Hour, 0)
	seedHealth(m, "wf-1", "SUCCEEDED", 2*time.Hour, 30)

	rows, _ := m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	h, _ := healthByID(rows, "wf-1")
	if h.Succeeded != 2 {
		t.Fatalf("Succeeded = %d, want 2", h.Succeeded)
	}
	if h.RuntimeSamples != 1 {
		t.Fatalf("RuntimeSamples = %d, want 1: an untimed run cannot be in a percentile", h.RuntimeSamples)
	}
}

// TestWorkflowsHealthZeroRuns covers both zero cases: an owner with no runs at
// all, and a window that excludes every run the owner does have.
func TestWorkflowsHealthZeroRuns(t *testing.T) {
	m := NewMemory()
	rows, err := m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	if err != nil {
		t.Fatalf("WorkflowsHealth: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("want no rows for an owner with no runs, got %+v", rows)
	}

	seedHealth(m, "wf-1", "SUCCEEDED", 40*24*time.Hour, 30)
	rows, _ = m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	if len(rows) != 0 {
		t.Fatalf("a run outside the window must not produce a row: %+v", rows)
	}

	// An all-failed workflow reports a real zero rather than an absent rate.
	seedHealth(m, "wf-2", "FAILED", time.Hour, 0)
	rows, _ = m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	h, ok := healthByID(rows, "wf-2")
	if !ok {
		t.Fatalf("no row for wf-2: %+v", rows)
	}
	if h.Total != 1 || h.Failed != 1 || h.SuccessRate != 0 || h.RuntimeSamples != 0 {
		t.Fatalf("all-failed row = %+v", h)
	}
}

// TestWorkflowsHealthSplitsTheWindow covers the trend counts: terminal runs only,
// split at mid, with in-flight runs in neither half.
func TestWorkflowsHealthSplitsTheWindow(t *testing.T) {
	m := NewMemory()
	seedHealth(m, "wf-1", "SUCCEEDED", 20*time.Hour, 10)
	seedHealth(m, "wf-1", "FAILED", 18*time.Hour, 0)
	seedHealth(m, "wf-1", "FAILED", 4*time.Hour, 0)
	seedHealth(m, "wf-1", "ERROR", 3*time.Hour, 0)
	seedHealth(m, "wf-1", "SUCCEEDED", 2*time.Hour, 10)
	seedHealth(m, "wf-1", "RUNNING", time.Hour, 0)

	rows, _ := m.WorkflowsHealth("alice", time.Now().Add(-24*time.Hour), time.Now().Add(-12*time.Hour))
	h, _ := healthByID(rows, "wf-1")
	if h.PriorTerminal != 2 || h.PriorFailed != 1 {
		t.Fatalf("older half = %d terminal / %d failed, want 2/1", h.PriorTerminal, h.PriorFailed)
	}
	if h.RecentTerminal != 3 || h.RecentFailed != 2 {
		t.Fatalf("newer half = %d terminal / %d failed, want 3/2", h.RecentTerminal, h.RecentFailed)
	}
	if h.Running != 1 {
		t.Fatalf("Running = %d, want 1", h.Running)
	}
	if h.PriorTerminal+h.RecentTerminal+h.Running != h.Total {
		t.Fatalf("halves plus in-flight (%d) should account for every run (%d)",
			h.PriorTerminal+h.RecentTerminal+h.Running, h.Total)
	}
}

// TestWorkflowsHealthExcludesTestRunsAndOtherOwners keeps the two exclusions the
// other aggregates already make.
func TestWorkflowsHealthExcludesTestRunsAndOtherOwners(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", CreatedAt: now.Add(-time.Hour)})
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "FAILED", CreatedAt: now.Add(-time.Hour), Test: true})
	m.CreateRun(Run{OwnerID: "bob", WorkflowID: "wf-1", Phase: "FAILED", CreatedAt: now.Add(-time.Hour)})

	rows, _ := m.WorkflowsHealth("alice", now.Add(-24*time.Hour), now.Add(-12*time.Hour))
	h, _ := healthByID(rows, "wf-1")
	if h.Total != 1 || h.Failed != 0 {
		t.Fatalf("row = %+v, want alice's one non-test run", h)
	}
}

func TestPreviousRun(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	mk := func(owner, wf string, ago time.Duration, test bool) string {
		id, _ := m.CreateRun(Run{OwnerID: owner, WorkflowID: wf, CreatedAt: now.Add(-ago), Test: test, Phase: "SUCCEEDED"})
		return id
	}
	oldest := mk("alice", "wf-1", 3*time.Hour, false)
	middle := mk("alice", "wf-1", 2*time.Hour, false)
	mk("alice", "wf-1", 90*time.Minute, true)
	newest := mk("alice", "wf-1", time.Hour, false)
	mk("alice", "wf-2", 90*time.Minute, false)

	newestRun, _ := m.GetRun(newest, "alice")
	prev, err := m.PreviousSuccess("alice", "wf-1", newestRun.CreatedAt)
	if err != nil {
		t.Fatalf("PreviousSuccess: %v", err)
	}
	if prev.ID != middle {
		t.Fatalf("previous of newest = %s, want %s (a test run must not be it)", prev.ID, middle)
	}

	oldestRun, _ := m.GetRun(oldest, "alice")
	if _, err := m.PreviousSuccess("alice", "wf-1", oldestRun.CreatedAt); !errors.Is(err, ErrNotFound) {
		t.Fatalf("previous of the oldest run: want ErrNotFound, got %v", err)
	}
	if _, err := m.PreviousSuccess("bob", "wf-1", newestRun.CreatedAt); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner PreviousSuccess: want ErrNotFound, got %v", err)
	}
}

func seriesByID(rows []WorkflowRunSeries, id string) (WorkflowRunSeries, bool) {
	for _, s := range rows {
		if s.WorkflowID == id {
			return s, true
		}
	}
	return WorkflowRunSeries{}, false
}

func seriesTotals(buckets []RunBucket) (total, failed, running int) {
	for _, b := range buckets {
		total += b.Total
		failed += b.Failed
		running += b.Running
	}
	return total, failed, running
}

// TestWorkflowsRunSeriesOwnerScoped is the predicate that must never be dropped.
// Bob runs the same workflow id in the same hours and every one of his fails; if
// the owner check goes, alice's strip prints his failures as hers.
func TestWorkflowsRunSeriesOwnerScoped(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	since := now.Add(-24 * time.Hour)

	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", CreatedAt: now.Add(-3 * time.Hour)})
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", CreatedAt: now.Add(-5 * time.Hour)})
	for _, ago := range []time.Duration{3, 3, 5, 9, 9} {
		m.CreateRun(Run{OwnerID: "bob", WorkflowID: "wf-1", Phase: "FAILED", CreatedAt: now.Add(-ago * time.Hour)})
	}

	rows, err := m.WorkflowsRunSeries("alice", since, time.Hour, 24)
	if err != nil {
		t.Fatalf("WorkflowsRunSeries: %v", err)
	}
	s, ok := seriesByID(rows, "wf-1")
	if !ok {
		t.Fatalf("no series for wf-1: %+v", rows)
	}
	total, failed, _ := seriesTotals(s.Buckets)
	if total != 2 || failed != 0 {
		t.Fatalf("alice's strip holds %d runs and %d failures, want 2 and 0: bob's runs are in it: %+v", total, failed, s.Buckets)
	}
}

// A rejected run is in the strip's total and is not one of its failures, as in WorkflowsHealth.
func TestWorkflowsRunSeriesLeavesRejectionsOutOfFailures(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	id, _ := m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "FAILED", CreatedAt: now.Add(-time.Hour)})
	if err := m.AddRunDecision(id, "alice", RunDecision{Kind: RunRejected, Steps: "gate", At: now}); err != nil {
		t.Fatal(err)
	}
	rows, err := m.WorkflowsRunSeries("alice", now.Add(-24*time.Hour), time.Hour, 24)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := seriesByID(rows, "wf-1")
	if total, failed, _ := seriesTotals(s.Buckets); total != 1 || failed != 0 {
		t.Fatalf("strip holds %d runs and %d failures, want 1 and 0", total, failed)
	}
}

// TestWorkflowsRunSeriesWindowBoundary pins the edges the strip is drawn from: a
// run exactly on the window start belongs to the first bucket, one a nanosecond
// earlier is outside the window, a run on a bucket's own start belongs to that
// bucket and not the one before, and a run created after the caller read its clock
// lands in the last bucket instead of off the end.
func TestWorkflowsRunSeriesWindowBoundary(t *testing.T) {
	m := NewMemory()
	since := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	const count = 24
	bucket := time.Hour
	at := func(d time.Duration) {
		m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", CreatedAt: since.Add(d)})
	}

	at(-time.Nanosecond)
	at(0)
	at(bucket - time.Nanosecond)
	at(bucket)
	at(count * bucket)

	rows, err := m.WorkflowsRunSeries("alice", since, bucket, count)
	if err != nil {
		t.Fatalf("WorkflowsRunSeries: %v", err)
	}
	s, ok := seriesByID(rows, "wf-1")
	if !ok {
		t.Fatalf("no series for wf-1: %+v", rows)
	}
	if len(s.Buckets) != count {
		t.Fatalf("got %d buckets, want the %d asked for", len(s.Buckets), count)
	}
	if total, _, _ := seriesTotals(s.Buckets); total != 4 {
		t.Fatalf("strip holds %d runs, want 4: the run a nanosecond before the window start is not in it: %+v", total, s.Buckets)
	}
	if s.Buckets[0].Total != 2 {
		t.Fatalf("first bucket = %d, want the run on the window start and the one a nanosecond before the second bucket", s.Buckets[0].Total)
	}
	if s.Buckets[1].Total != 1 {
		t.Fatalf("second bucket = %d, want the run on its own start", s.Buckets[1].Total)
	}
	if s.Buckets[count-1].Total != 1 {
		t.Fatalf("last bucket = %d, want the run created past the window end: %+v", s.Buckets[count-1].Total, s.Buckets)
	}
}

// TestWorkflowsRunSeriesMatchesHealthCounts keeps the strip and the numbers beside
// it over one population. The buckets sum to the row's Total, a run still in
// flight is counted apart from one that failed, and test and adopted runs are out
// of both.
func TestWorkflowsRunSeriesMatchesHealthCounts(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	since := now.Add(-24 * time.Hour)
	seedHealth(m, "wf-1", "SUCCEEDED", 2*time.Hour, 30)
	seedHealth(m, "wf-1", "FAILED", 3*time.Hour, 0)
	seedHealth(m, "wf-1", "ERROR", 4*time.Hour, 0)
	seedHealth(m, "wf-1", "RUNNING", 30*time.Minute, 0)
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "FAILED", CreatedAt: now.Add(-time.Hour), Test: true})
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "FAILED", CreatedAt: now.Add(-time.Hour), Adopted: true})

	series, err := m.WorkflowsRunSeries("alice", since, time.Hour, 24)
	if err != nil {
		t.Fatalf("WorkflowsRunSeries: %v", err)
	}
	s, _ := seriesByID(series, "wf-1")
	total, failed, running := seriesTotals(s.Buckets)

	health, _ := m.WorkflowsHealth("alice", since, now.Add(-12*time.Hour))
	h, _ := healthByID(health, "wf-1")
	if total != h.Total {
		t.Fatalf("strip sums to %d runs, the row beside it says %d", total, h.Total)
	}
	if failed != h.Failed+h.Errored {
		t.Fatalf("strip has %d failed runs, the row has %d", failed, h.Failed+h.Errored)
	}
	if running != h.Running {
		t.Fatalf("strip has %d runs in flight, the row has %d", running, h.Running)
	}
}
