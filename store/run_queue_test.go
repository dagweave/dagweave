package store

import (
	"errors"
	"testing"
	"time"
)

// TestStuckPendingRunsAgeFromDispatchNotCreation covers how the queue interacts with the stuck-run
// sweep. A run that waited half an hour for a slot was created long before it was sent, and ageing
// it from creation fails it the instant it goes out, blaming the connector for our own queue.
func TestStuckPendingRunsAgeFromDispatchNotCreation(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	justSent := now.Add(-time.Minute)

	waitedThenSent, _ := m.CreateRun(Run{
		OwnerID: GlobalOwner, ConnectorID: "c", CommandID: "cmd-released", Phase: "PENDING",
		CreatedAt: now.Add(-30 * time.Minute), DispatchedAt: &justSent,
	})
	neverAcked, _ := m.CreateRun(Run{
		OwnerID: GlobalOwner, ConnectorID: "c", CommandID: "cmd-stuck", Phase: "PENDING",
		CreatedAt: now.Add(-30 * time.Minute),
	})

	stuck, err := m.StuckPendingRuns(now.Add(-15 * time.Minute))
	if err != nil {
		t.Fatalf("StuckPendingRuns: %v", err)
	}
	ids := map[string]bool{}
	for _, r := range stuck {
		ids[r.ID] = true
	}
	if ids[waitedThenSent] {
		t.Fatal("a run dispatched a minute ago was swept as stuck; it was aged from when it was queued")
	}
	if !ids[neverAcked] {
		t.Fatal("a run pending for half an hour with no dispatch time was not swept")
	}
}

// TestQueuedRunIsNeverSweptAsStuck: the sweep catches a run nobody acked.
// Nothing was sent for a queued run, so there is nothing to have gone unanswered.
func TestQueuedRunIsNeverSweptAsStuck(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	m.CreateRun(Run{OwnerID: GlobalOwner, Phase: PhaseQueued, CreatedAt: now.Add(-3 * time.Hour)})

	stuck, err := m.StuckPendingRuns(now.Add(-15 * time.Minute))
	if err != nil {
		t.Fatalf("StuckPendingRuns: %v", err)
	}
	if len(stuck) != 0 {
		t.Fatalf("swept %d queued runs, want 0", len(stuck))
	}
}

// TestClaimQueuedRunIsExactlyOnce is what stops two API instances dispatching the
// same waiting run twice. The phase is the compare-and-swap.
func TestClaimQueuedRunIsExactlyOnce(t *testing.T) {
	m := NewMemory()
	at := time.Now()
	id, _ := m.CreateRun(Run{OwnerID: GlobalOwner, ConnectorID: "c", Phase: PhaseQueued})

	claimed, err := m.ClaimQueuedRun(id, GlobalOwner, "cmd-1", at, RunDispatch{})
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if claimed.Phase != "PENDING" || claimed.CommandID != "cmd-1" {
		t.Fatalf("claimed run = phase %q command %q, want PENDING/cmd-1", claimed.Phase, claimed.CommandID)
	}
	if claimed.DispatchedAt == nil || !claimed.DispatchedAt.Equal(at) {
		t.Fatal("claim did not stamp the dispatch time")
	}

	if _, err := m.ClaimQueuedRun(id, GlobalOwner, "cmd-2", at, RunDispatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second claim err = %v, want ErrNotFound", err)
	}
	got, _ := m.GetRun(id, GlobalOwner)
	if got.CommandID != "cmd-1" {
		t.Fatalf("command id = %q after a losing claim, want cmd-1", got.CommandID)
	}
}

// TestClaimQueuedRunIsOwnerScoped: one team can never release another's run.
func TestClaimQueuedRunIsOwnerScoped(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateRun(Run{OwnerID: "team-a", Phase: PhaseQueued})
	if _, err := m.ClaimQueuedRun(id, "team-b", "cmd", time.Now(), RunDispatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner claim err = %v, want ErrNotFound", err)
	}
}

// TestDeleteQueuedRunOnlyReachesQueuedRuns: cancel is for runs that have not been
// sent. A dispatched one is on a cluster, and deleting its row here would lose the
// record of something that is still running.
func TestDeleteQueuedRunOnlyReachesQueuedRuns(t *testing.T) {
	m := NewMemory()
	queued, _ := m.CreateRun(Run{OwnerID: GlobalOwner, Phase: PhaseQueued})
	dispatched, _ := m.CreateRun(Run{OwnerID: GlobalOwner, Phase: "RUNNING"})

	if err := m.DeleteQueuedRun(queued, GlobalOwner); err != nil {
		t.Fatalf("delete queued: %v", err)
	}
	if _, err := m.GetRun(queued, GlobalOwner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancelled run still readable, err = %v", err)
	}
	if err := m.DeleteQueuedRun(dispatched, GlobalOwner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete of a running run err = %v, want ErrNotFound", err)
	}
	if _, err := m.GetRun(dispatched, GlobalOwner); err != nil {
		t.Fatalf("running run was deleted anyway: %v", err)
	}
	if err := m.DeleteQueuedRun(queued, "someone-else"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner delete err = %v, want ErrNotFound", err)
	}
}

// TestListQueuedRunsIsOldestFirstAcrossOwners: the sweep reads one ordered list
// for every owner, and that order is the only thing deciding who goes next.
func TestListQueuedRunsIsOldestFirstAcrossOwners(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	newest, _ := m.CreateRun(Run{ID: "aaa", OwnerID: "team-a", Phase: PhaseQueued, CreatedAt: now})
	oldest, _ := m.CreateRun(Run{ID: "zzz", OwnerID: "team-b", Phase: PhaseQueued, CreatedAt: now.Add(-time.Hour)})
	middle, _ := m.CreateRun(Run{ID: "mmm", OwnerID: "team-a", Phase: PhaseQueued, CreatedAt: now.Add(-time.Minute)})
	m.CreateRun(Run{OwnerID: "team-a", Phase: "RUNNING", CreatedAt: now.Add(-2 * time.Hour)})

	waiting, err := m.ListQueuedRuns()
	if err != nil {
		t.Fatalf("ListQueuedRuns: %v", err)
	}
	got := []string{}
	for _, r := range waiting {
		got = append(got, r.ID)
	}
	want := []string{oldest, middle, newest}
	if len(got) != len(want) {
		t.Fatalf("ListQueuedRuns returned %v, want the three waiting runs %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ListQueuedRuns = %v, want %v: the order decides who runs next", got, want)
		}
	}
}

// TestQueuedRunsAreOutOfTheHealthAggregates: a run that has not been dispatched
// has no outcome, so counting it as in-flight would report work nobody is doing.
func TestQueuedRunsAreOutOfTheHealthAggregates(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	m.CreateRun(Run{OwnerID: GlobalOwner, WorkflowID: "wf", Phase: "RUNNING", CreatedAt: now})
	m.CreateRun(Run{OwnerID: GlobalOwner, WorkflowID: "wf", Phase: PhaseQueued, CreatedAt: now})

	health, err := m.WorkflowsHealth(GlobalOwner, now.Add(-time.Hour), now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("WorkflowsHealth: %v", err)
	}
	if len(health) != 1 {
		t.Fatalf("health rows = %d, want 1", len(health))
	}
	if health[0].Running != 1 || health[0].Total != 1 {
		t.Fatalf("health = running %d total %d, want 1 and 1", health[0].Running, health[0].Total)
	}

	met, err := m.WorkflowMetrics(GlobalOwner, "wf", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("WorkflowMetrics: %v", err)
	}
	if met.Total != 1 {
		t.Fatalf("metrics total = %d, want 1", met.Total)
	}

	series, err := m.WorkflowsRunSeries(GlobalOwner, now.Add(-time.Hour), time.Hour, 1)
	if err != nil {
		t.Fatalf("WorkflowsRunSeries: %v", err)
	}
	if len(series) != 1 || series[0].Buckets[0].Total != 1 || series[0].Buckets[0].Running != 1 {
		t.Fatalf("series bucket = %+v, want one total and one running", series)
	}
}

// TestPreviousRunSkipsAQueuedRun: a queued run has no manifest, so offering it as
// the run before this one turns a diff that could be answered into a shrug.
func TestPreviousRunSkipsAQueuedRun(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	real, _ := m.CreateRun(Run{OwnerID: GlobalOwner, WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: now.Add(-2 * time.Hour)})
	m.CreateRun(Run{OwnerID: GlobalOwner, WorkflowID: "wf", Phase: PhaseQueued, CreatedAt: now.Add(-time.Hour)})

	prev, err := m.PreviousSuccess(GlobalOwner, "wf", now)
	if err != nil {
		t.Fatalf("PreviousSuccess: %v", err)
	}
	if prev.ID != real {
		t.Fatalf("PreviousSuccess = %s, want the dispatched run %s", prev.ID, real)
	}
}

// TestPreviousRunOrdersByWhenARunRan: an archived run is written back after a newer live
// run, so its CreatedAt is the latest. Ordered by when it started, it is still the older run.
func TestPreviousRunOrdersByWhenARunRan(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	ranFirst := now.Add(-3 * time.Hour)
	ranSecond := now.Add(-2 * time.Hour)
	// Written back last, so CreatedAt is the newest of the three, yet it ran first.
	archived, _ := m.CreateRun(Run{OwnerID: GlobalOwner, WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: now.Add(-time.Hour), StartedAt: &ranFirst})
	live, _ := m.CreateRun(Run{OwnerID: GlobalOwner, WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: now.Add(-2 * time.Hour), StartedAt: &ranSecond})
	// No StartedAt: falls back to CreatedAt.
	noStart, _ := m.CreateRun(Run{OwnerID: GlobalOwner, WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: now.Add(-30 * time.Minute)})

	prev, err := m.PreviousSuccess(GlobalOwner, "wf", now)
	if err != nil || prev.ID != noStart {
		t.Fatalf("PreviousSuccess before now = %s, %v; want the run with no start time, %s", prev.ID, err, noStart)
	}
	prev, err = m.PreviousSuccess(GlobalOwner, "wf", RunTime(Run{CreatedAt: now.Add(-30 * time.Minute)}))
	if err != nil || prev.ID != live {
		t.Fatalf("PreviousSuccess = %s, %v; want the live run %s, not the archived one that was written back later", prev.ID, err, live)
	}
	prev, err = m.PreviousSuccess(GlobalOwner, "wf", ranSecond)
	if err != nil || prev.ID != archived {
		t.Fatalf("PreviousSuccess before the second run = %s, %v; want the archived run %s", prev.ID, err, archived)
	}
}

// TestConnectorReportCannotLandOnAQueuedRun: a queued run has no command id and
// no argo uid, which are the only two things a status report correlates on. There
// is no way for a cluster to claim one.
func TestConnectorReportCannotLandOnAQueuedRun(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateRun(Run{OwnerID: GlobalOwner, ConnectorID: "c", Phase: PhaseQueued})

	if _, err := m.UpdateRunStatus(RunStatusUpdate{
		OwnerID: GlobalOwner, ConnectorID: "c", Phase: "RUNNING",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update with no correlation key err = %v, want ErrNotFound", err)
	}
	got, _ := m.GetRun(id, GlobalOwner)
	if got.Phase != PhaseQueued {
		t.Fatalf("queued run was patched to %q by a report that names no run", got.Phase)
	}
}
