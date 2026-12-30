package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestRunCreateGetList(t *testing.T) {
	m := NewMemory()

	id, err := m.CreateRun(Run{
		OwnerID:     "alice",
		ConnectorID: "conn-1",
		WorkflowID:  "wf-1",
		CommandID:   "cmd-1",
		Phase:       "Pending",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if id == "" {
		t.Fatalf("want allocated id")
	}

	r, err := m.GetRun(id, "alice")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.ConnectorID != "conn-1" || r.CommandID != "cmd-1" || r.CreatedAt.IsZero() {
		t.Fatalf("unexpected run: %+v", r)
	}

	// Owner scoping: bob cannot read alice's run.
	if _, err := m.GetRun(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner GetRun: want ErrNotFound, got %v", err)
	}

	list, _ := m.ListRuns("alice")
	if len(list) != 1 {
		t.Fatalf("want 1 run, got %d", len(list))
	}
}

func TestRunUpdateStatusByCommandID(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-9", Phase: "Pending"})

	started := time.Now()
	_, err := m.UpdateRunStatus(RunStatusUpdate{
		OwnerID:     "alice",
		ConnectorID: "conn-1",
		CommandID:   "cmd-9",
		Phase:       "Running",
		Progress:    "1/3",
		SetArgoUID:  "uid-abc",
		SetArgoName: "wf-xyz",
		Nodes:       json.RawMessage(`{"n":1}`),
		StartedAt:   &started,
	})
	if err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	r, _ := m.GetRun(id, "alice")
	if r.Phase != "Running" || r.Progress != "1/3" || r.ArgoUID != "uid-abc" || r.ArgoName != "wf-xyz" {
		t.Fatalf("update by command id not applied: %+v", r)
	}
	if string(r.Nodes) != `{"n":1}` || r.StartedAt == nil {
		t.Fatalf("json/timestamp patch not applied: %+v", r)
	}

	// A later update matched by argo_uid (no command id) patches the same row and
	// leaves unset fields untouched.
	_, err = m.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", ArgoUID: "uid-abc", Phase: "Succeeded"})
	if err != nil {
		t.Fatalf("UpdateRunStatus by uid: %v", err)
	}
	r, _ = m.GetRun(id, "alice")
	if r.Phase != "Succeeded" || r.Progress != "1/3" || r.ArgoName != "wf-xyz" {
		t.Fatalf("patch semantics violated: %+v", r)
	}

	// No match -> ErrNotFound.
	if _, err := m.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no-match update: want ErrNotFound, got %v", err)
	}
}

// TestRunExecUXColumns round-trips the exec UX columns through Create/Get.
func TestRunExecUXColumns(t *testing.T) {
	m := NewMemory()
	id, err := m.CreateRun(Run{
		OwnerID:    "alice",
		WorkflowID: "wf-1",
		Source:     "manual",
		ActorID:    "alice",
		Resources:  json.RawMessage(`{"build":{"peakMem":512}}`),
		Phase:      "PENDING",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	r, err := m.GetRun(id, "alice")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Source != "manual" || r.ActorID != "alice" || string(r.Resources) != `{"build":{"peakMem":512}}` {
		t.Fatalf("exec-ux columns not round-tripped: %+v", r)
	}
}

// TestRootCauseDenormalized checks a terminal FAILED phase denormalises the first
// failed node's name + message onto the run.
func TestRootCauseDenormalized(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-f", Phase: "PENDING"})

	nodes := json.RawMessage(`[
		{"id":"n1","name":"git-checkout","phase":"SUCCEEDED","message":""},
		{"id":"n2","name":"build","phase":"FAILED","message":"exit 137 (OOMKilled)"},
		{"id":"n3","name":"deploy","phase":"FAILED","message":"skipped"}
	]`)
	run, err := m.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-f", Phase: "FAILED", Nodes: nodes})
	if err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if run.RootCauseNode != "build" || run.RootCauseMessage != "exit 137 (OOMKilled)" {
		t.Fatalf("root cause not denormalised: node=%q msg=%q", run.RootCauseNode, run.RootCauseMessage)
	}
	// Persisted, and stable across a later non-terminal-changing update.
	got, _ := m.GetRun(id, "alice")
	if got.RootCauseNode != "build" {
		t.Fatalf("root cause not persisted: %+v", got)
	}
}

// TestUpdateRunStatusJustFailedTransition proves the once-only run-failure signal
// JustFailed is true only on the first transition into a terminal
// failure, false on a redelivered/repeated FAILED for an already-failed run, and
// false for a non-failure terminal (SUCCEEDED). It is transient and never persisted.
func TestUpdateRunStatusJustFailedTransition(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-f", Phase: "PENDING"})

	// First transition into FAILED: JustFailed set.
	run, err := m.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-f", Phase: "FAILED"})
	if err != nil {
		t.Fatalf("UpdateRunStatus FAILED: %v", err)
	}
	if !run.JustFailed {
		t.Fatal("first FAILED transition: JustFailed = false, want true")
	}
	// The flag is transient: the stored run never carries it.
	if got, _ := m.GetRun(id, "alice"); got.JustFailed {
		t.Fatal("stored run carries JustFailed (must be transient)")
	}

	// Redelivered FAILED for the already-failed run: no re-fire.
	run, err = m.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-f", Phase: "FAILED", Message: "still failed"})
	if err != nil {
		t.Fatalf("UpdateRunStatus redelivered FAILED: %v", err)
	}
	if run.JustFailed {
		t.Fatal("redelivered FAILED: JustFailed = true, want false (fire exactly once)")
	}

	// A SUCCEEDED run never signals a failure.
	if _, err := m.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-2", CommandID: "cmd-s", Phase: "RUNNING"}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	run, err = m.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-s", Phase: "SUCCEEDED"})
	if err != nil {
		t.Fatalf("UpdateRunStatus SUCCEEDED: %v", err)
	}
	if run.JustFailed {
		t.Fatal("SUCCEEDED run: JustFailed = true, want false")
	}
}

// TestListRunsPaged covers the global run listing's window: owner scoping,
// newest-first ordering, non-overlapping offset pages, an empty (non-nil) page past
// the end, the default page size when no limit is given, and the hard cap.
func TestListRunsPaged(t *testing.T) {
	m := NewMemory()
	base := time.Now()
	for i := 0; i < 5; i++ {
		m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", CreatedAt: base.Add(-time.Duration(i) * time.Hour)})
	}
	m.CreateRun(Run{OwnerID: "bob", WorkflowID: "wf-9", Phase: "SUCCEEDED", CreatedAt: base}) // other owner: excluded

	page1, err := m.ListRunsPaged("alice", "", 2, 0, false, RunFilter{})
	if err != nil {
		t.Fatalf("ListRunsPaged: %v", err)
	}
	if len(page1) != 2 {
		t.Fatalf("page1: want 2, got %d", len(page1))
	}
	if !page1[0].CreatedAt.After(page1[1].CreatedAt) {
		t.Fatalf("not newest-first: %+v", page1)
	}
	page2, _ := m.ListRunsPaged("alice", "", 2, 2, false, RunFilter{})
	page3, _ := m.ListRunsPaged("alice", "", 2, 4, false, RunFilter{})
	if len(page2) != 2 || len(page3) != 1 {
		t.Fatalf("window sizes: page2=%d page3=%d, want 2 and 1", len(page2), len(page3))
	}
	seen := map[string]bool{}
	for _, r := range append(append(append([]Run{}, page1...), page2...), page3...) {
		seen[r.ID] = true
	}
	if len(seen) != 5 {
		t.Fatalf("pages overlap or miss rows: %d unique of 5", len(seen))
	}

	// Offset past the end is an empty, non-nil page.
	past, _ := m.ListRunsPaged("alice", "", 2, 99, false, RunFilter{})
	if past == nil || len(past) != 0 {
		t.Fatalf("offset past end: want empty non-nil, got %v", past)
	}

	// Default page size and cap: 205 runs, no limit -> 50; a huge limit -> 200.
	big := NewMemory()
	for i := 0; i < 205; i++ {
		big.CreateRun(Run{OwnerID: "carol", WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: base.Add(-time.Duration(i) * time.Second)})
	}
	if def, _ := big.ListRunsPaged("carol", "", 0, 0, false, RunFilter{}); len(def) != defaultRunPageSize {
		t.Fatalf("default page: want %d, got %d", defaultRunPageSize, len(def))
	}
	if capped, _ := big.ListRunsPaged("carol", "", 1000, 0, false, RunFilter{}); len(capped) != maxRunPageSize {
		t.Fatalf("capped page: want %d, got %d", maxRunPageSize, len(capped))
	}
}

// TestListRunsByWorkflow covers owner + workflow scoping, phase filter, ordering,
// and pagination.
func TestListRunsByWorkflow(t *testing.T) {
	m := NewMemory()
	base := time.Now()
	mk := func(owner, wf, phase string, age time.Duration) {
		m.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: phase, CreatedAt: base.Add(-age)})
	}
	mk("alice", "wf-1", "SUCCEEDED", 4*time.Hour)
	mk("alice", "wf-1", "FAILED", 3*time.Hour)
	mk("alice", "wf-1", "SUCCEEDED", 2*time.Hour) // newest of wf-1
	mk("alice", "wf-2", "SUCCEEDED", 1*time.Hour) // other workflow
	mk("bob", "wf-1", "FAILED", 1*time.Hour)      // other owner

	all, err := m.ListRunsByWorkflow("alice", "wf-1", "", false, time.Time{}, 0, 0, nil)
	if err != nil {
		t.Fatalf("ListRunsByWorkflow: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("want 3 wf-1 runs for alice, got %d", len(all))
	}
	if !all[0].CreatedAt.After(all[1].CreatedAt) {
		t.Fatalf("not newest-first: %+v", all)
	}

	failed, _ := m.ListRunsByWorkflow("alice", "wf-1", "failed", false, time.Time{}, 0, 0, nil)
	if len(failed) != 1 || failed[0].Phase != "FAILED" {
		t.Fatalf("phase filter: want 1 FAILED, got %+v", failed)
	}

	page1, _ := m.ListRunsByWorkflow("alice", "wf-1", "", false, time.Time{}, 2, 0, nil)
	page2, _ := m.ListRunsByWorkflow("alice", "wf-1", "", false, time.Time{}, 2, 2, nil)
	if len(page1) != 2 || len(page2) != 1 {
		t.Fatalf("pagination: page1=%d page2=%d", len(page1), len(page2))
	}
	if page1[1].ID == page2[0].ID {
		t.Fatalf("pages overlap")
	}
}

// TestListRunsByWorkflowSince is the window the caller would otherwise cut for itself.
// The runs outside it must never leave the store: a page spent on rows the caller
// throws away is a page it does not get to keep, so the drill-down paged over the
// wrong population and ran out of page before it ran out of window.
func TestListRunsByWorkflowSince(t *testing.T) {
	m := NewMemory()
	base := time.Now()
	for i := 0; i < 3; i++ {
		m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", CreatedAt: base.Add(-time.Duration(i+1) * time.Hour)})
	}
	for i := 0; i < 20; i++ {
		m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", CreatedAt: base.Add(-time.Duration(i+2) * 24 * time.Hour)})
	}
	since := base.Add(-24 * time.Hour)

	in, err := m.ListRunsByWorkflow("alice", "wf-1", "", false, since, 0, 0, nil)
	if err != nil {
		t.Fatalf("ListRunsByWorkflow: %v", err)
	}
	if len(in) != 3 {
		t.Fatalf("got %d runs, want the 3 inside the window", len(in))
	}
	for _, r := range in {
		if r.CreatedAt.Before(since) {
			t.Fatalf("run created %v is older than the bound %v", r.CreatedAt, since)
		}
	}

	// A page is spent on the window, not on the twenty rows behind it.
	page1, _ := m.ListRunsByWorkflow("alice", "wf-1", "", false, since, 2, 0, nil)
	page2, _ := m.ListRunsByWorkflow("alice", "wf-1", "", false, since, 2, 2, nil)
	if len(page1) != 2 || len(page2) != 1 {
		t.Fatalf("paging inside the window: page1=%d page2=%d, want 2 and 1", len(page1), len(page2))
	}
	if unbounded, _ := m.ListRunsByWorkflow("alice", "wf-1", "", false, time.Time{}, 0, 0, nil); len(unbounded) != 23 {
		t.Fatalf("the zero time is not a filter: got %d runs, want all 23", len(unbounded))
	}
}

// TestListRunsByWorkflowFailedSet proves the "failed" filter is a failed-SET: it
// matches both terminal-failure phases (FAILED and ERROR), so an errored run shows
// under the Executions "Failed" tab, while an exact non-failed filter still
// matches a single phase.
func TestListRunsByWorkflowFailedSet(t *testing.T) {
	m := NewMemory()
	base := time.Now()
	mk := func(phase string, age time.Duration) {
		m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: phase, CreatedAt: base.Add(-age)})
	}
	mk("SUCCEEDED", 4*time.Hour)
	mk("FAILED", 3*time.Hour)
	mk("ERROR", 2*time.Hour)
	mk("RUNNING", 1*time.Hour)

	failed, err := m.ListRunsByWorkflow("alice", "wf-1", "failed", false, time.Time{}, 0, 0, nil)
	if err != nil {
		t.Fatalf("ListRunsByWorkflow: %v", err)
	}
	if len(failed) != 2 {
		t.Fatalf("failed set: want 2 (FAILED+ERROR), got %d: %+v", len(failed), failed)
	}
	for _, r := range failed {
		if !isTerminalFailure(r.Phase) {
			t.Fatalf("failed set returned a non-failure phase: %+v", r)
		}
	}

	// An exact non-failed filter still matches a single phase.
	running, _ := m.ListRunsByWorkflow("alice", "wf-1", "RUNNING", false, time.Time{}, 0, 0, nil)
	if len(running) != 1 || running[0].Phase != "RUNNING" {
		t.Fatalf("running filter: want 1 RUNNING, got %+v", running)
	}
}

// TestListRunsHideTestByDefault is the test-run history guarantee: a
// test run is kept out of the Executions history (both the global list and the
// per-workflow list) unless the caller opts in with includeTest, so testing never
// clutters the real run history.
func TestListRunsHideTestByDefault(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", Source: "manual", CreatedAt: now})
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "FAILED", Source: RunSourceTest, Test: true, CreatedAt: now.Add(-time.Second)})

	// Global list.
	if def, _ := m.ListRunsPaged("alice", "", 0, 0, false, RunFilter{}); len(def) != 1 || def[0].Test {
		t.Fatalf("ListRunsPaged default = %+v, want only the non-test run", def)
	}
	if all, _ := m.ListRunsPaged("alice", "", 0, 0, true, RunFilter{}); len(all) != 2 {
		t.Fatalf("ListRunsPaged includeTest = %d rows, want 2", len(all))
	}

	// Per-workflow list.
	if def, _ := m.ListRunsByWorkflow("alice", "wf-1", "", false, time.Time{}, 0, 0, nil); len(def) != 1 || def[0].Test {
		t.Fatalf("ListRunsByWorkflow default = %+v, want only the non-test run", def)
	}
	if all, _ := m.ListRunsByWorkflow("alice", "wf-1", "", true, time.Time{}, 0, 0, nil); len(all) != 2 {
		t.Fatalf("ListRunsByWorkflow includeTest = %d rows, want 2", len(all))
	}
}

// TestOwnerMetrics asserts the owner-scoped aggregate spans every workflow but stays
// within the owner (no cross-owner runs), backing GET /api/metrics.
func TestOwnerMetrics(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	mkDone := func(owner, wf, phase string, durSec int) {
		fin := now
		st := fin.Add(-time.Duration(durSec) * time.Second)
		m.CreateRun(Run{
			OwnerID: owner, WorkflowID: wf, Phase: phase, Source: "manual",
			StartedAt: &st, FinishedAt: &fin, CreatedAt: st,
		})
	}
	// Alice: two workflows, three successes (10/20/30s) + one failure.
	mkDone("alice", "wf-1", "SUCCEEDED", 10)
	mkDone("alice", "wf-1", "SUCCEEDED", 20)
	mkDone("alice", "wf-2", "SUCCEEDED", 30)
	mkDone("alice", "wf-2", "FAILED", 5)
	// Bob's run must never leak into alice's aggregate.
	mkDone("bob", "wf-9", "SUCCEEDED", 99)

	met, err := m.OwnerMetrics("alice", now.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("OwnerMetrics: %v", err)
	}
	if met.Total != 4 || met.Succeeded != 3 || met.Failed != 1 {
		t.Fatalf("aggregate counts (cross-tenant leak?): %+v", met)
	}
	// percentile_cont(0.5) over [10,20,30] = 20; avg = 20.
	if met.RuntimeP50Sec != 20 || met.RuntimeAvgSec != 20 {
		t.Fatalf("runtime: p50=%v avg=%v", met.RuntimeP50Sec, met.RuntimeAvgSec)
	}
}

// TestWorkflowMetrics asserts success rate, terminal counts, and runtime p50 on a
// small seeded set (the Memory path the e2e/dev store uses).
func TestWorkflowMetrics(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	mkDone := func(phase string, durSec int) {
		fin := now
		st := fin.Add(-time.Duration(durSec) * time.Second)
		m.CreateRun(Run{
			OwnerID: "alice", WorkflowID: "wf-1", Phase: phase, Source: "cron",
			StartedAt: &st, FinishedAt: &fin, CreatedAt: st,
		})
	}
	// Four successes of 10/20/30/40s, one failure.
	mkDone("SUCCEEDED", 10)
	mkDone("SUCCEEDED", 20)
	mkDone("SUCCEEDED", 30)
	mkDone("SUCCEEDED", 40)
	mkDone("FAILED", 5)

	met, err := m.WorkflowMetrics("alice", "wf-1", now.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("WorkflowMetrics: %v", err)
	}
	if met.Total != 5 || met.Succeeded != 4 || met.Failed != 1 {
		t.Fatalf("counts: %+v", met)
	}
	if met.SuccessRate != 0.8 {
		t.Fatalf("success rate: want 0.8, got %v", met.SuccessRate)
	}
	// percentile_cont(0.5) over [10,20,30,40] = 25.
	if met.RuntimeP50Sec != 25 {
		t.Fatalf("p50: want 25, got %v", met.RuntimeP50Sec)
	}
	if met.RuntimeAvgSec != 25 {
		t.Fatalf("avg: want 25, got %v", met.RuntimeAvgSec)
	}
	if len(met.Sources) != 1 || met.Sources[0].Source != "cron" || met.Sources[0].Count != 5 {
		t.Fatalf("sources: %+v", met.Sources)
	}
	// The 5s failure is timed and would drag p50 to 20 if it were in the population.
	if met.RuntimeSamples != 4 {
		t.Fatalf("RuntimeSamples: want 4, got %d", met.RuntimeSamples)
	}
	if met.FailedRuntimeSamples != 1 || met.FailedRuntimeP50Sec != 5 {
		t.Fatalf("failed median: want 5 over 1 run, got %v over %d", met.FailedRuntimeP50Sec, met.FailedRuntimeSamples)
	}
}

// TestRunUpdateStatusIsConnectorScoped checks that a connector may only patch runs that belong to
// its own owner and its own connector_id, and that a report carrying neither correlation key
// (empty command_id + empty argo_uid) patches nothing rather than fanning out to every unbound
// run.
func TestRunUpdateStatusIsConnectorScoped(t *testing.T) {
	m := NewMemory()
	// A run owned by alice/conn-a and an unbound PENDING run owned by bob/conn-b.
	aliceID, _ := m.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-a", CommandID: "cmd-a", Phase: "PENDING"})
	bobID, _ := m.CreateRun(Run{OwnerID: "bob", ConnectorID: "conn-b", Phase: "PENDING"})

	// Cross-owner: bob's connector knows alice's command id but cannot patch her run.
	if _, err := m.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "bob", ConnectorID: "conn-b", CommandID: "cmd-a", Phase: "FAILED",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant update: want ErrNotFound, got %v", err)
	}
	if r, _ := m.GetRun(aliceID, "alice"); r.Phase != "PENDING" {
		t.Fatalf("alice's run was patched cross-tenant: %+v", r)
	}

	// Same owner, wrong connector: still refused (connector_id must match too).
	if _, err := m.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "alice", ConnectorID: "conn-other", CommandID: "cmd-a", Phase: "FAILED",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong-connector update: want ErrNotFound, got %v", err)
	}
	if r, _ := m.GetRun(aliceID, "alice"); r.Phase != "PENDING" {
		t.Fatalf("alice's run was patched by the wrong connector: %+v", r)
	}

	// Empty-correlation report: matches nothing, even its own owner's unbound run.
	if _, err := m.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "bob", ConnectorID: "conn-b", Phase: "SUCCEEDED",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty-correlation update: want ErrNotFound, got %v", err)
	}
	if r, _ := m.GetRun(bobID, "bob"); r.Phase != "PENDING" {
		t.Fatalf("empty-correlation report mass-patched an unbound run: %+v", r)
	}
}

// TestMetricsExcludeTestRuns is the test-run health-metrics guarantee:
// a failed TEST run (flagged Test) + a succeeded real run reports 100% success over
// the real run only, so testing never skews a workflow's real health. Covers both
// the per-workflow and owner-wide aggregates.
func TestMetricsExcludeTestRuns(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	st := now.Add(-10 * time.Second)
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED", Source: "manual", StartedAt: &st, FinishedAt: &now, CreatedAt: st})
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "wf-1", Phase: "FAILED", Source: RunSourceTest, Test: true, StartedAt: &st, FinishedAt: &now, CreatedAt: st})

	wf, err := m.WorkflowMetrics("alice", "wf-1", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("WorkflowMetrics: %v", err)
	}
	if wf.Total != 1 || wf.Succeeded != 1 || wf.Failed != 0 || wf.SuccessRate != 1.0 {
		t.Fatalf("WorkflowMetrics included the test run: %+v (want total=1 succeeded=1 successRate=1.0)", wf)
	}
	for _, sc := range wf.Sources {
		if sc.Source == RunSourceTest {
			t.Fatalf("WorkflowMetrics source breakdown leaked a test run: %+v", wf.Sources)
		}
	}

	ow, err := m.OwnerMetrics("alice", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("OwnerMetrics: %v", err)
	}
	if ow.Total != 1 || ow.Succeeded != 1 || ow.SuccessRate != 1.0 {
		t.Fatalf("OwnerMetrics included the test run: %+v (want total=1 succeeded=1 successRate=1.0)", ow)
	}
}

// TestUpdateRunStatusClearsAnOverturnedTerminalVerdict is the Memory half of the repair the
// stuck-run reaper cannot do for itself. It stamps FAILED, a message about the connector and a
// finish time, and then the connector comes back and reports the same run. Correcting the phase
// alone would leave a green run saying its connector never answered, with a finish stamped before
// its own start.
func TestUpdateRunStatusClearsAnOverturnedTerminalVerdict(t *testing.T) {
	runOverturnClearsTheVerdict(t, NewMemory())
}

// TestUpdateRunStatusOverturnDropsTheDenormalisedRootCause is the Memory half of the
// third field a terminal failure writes.
func TestUpdateRunStatusOverturnDropsTheDenormalisedRootCause(t *testing.T) {
	runOverturnDropsRootCause(t, NewMemory())
}

// TestUpdateRunStatusOverturnsOnlyAPhaseItActuallyLeaves is the Memory half of the
// other direction, which is what keeps the repair from being an unconditional wipe.
func TestUpdateRunStatusOverturnsOnlyAPhaseItActuallyLeaves(t *testing.T) {
	runOverturnOnlyOnAPhaseLeft(t, NewMemory())
}

// The row is driven through the same three patches production applies in that order:
// the reaper's, a resync that finds the workflow running, and the report that ends it.
func runOverturnClearsTheVerdict(t *testing.T, s RunStore) {
	t.Helper()
	reapedAt := time.Date(2026, 8, 16, 17, 21, 49, 0, time.UTC)
	startedAt := time.Date(2026, 8, 16, 17, 24, 35, 0, time.UTC)
	finishedAt := time.Date(2026, 8, 16, 17, 40, 51, 0, time.UTC)
	const overturned = "a later report replaced an earlier FAILED verdict on this run"

	id, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-reaped", Phase: "PENDING"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := s.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-reaped",
		Phase: "FAILED", Message: "no response from the connector", FinishedAt: &reapedAt,
	}); err != nil {
		t.Fatalf("reaper patch: %v", err)
	}

	// The connector's session comes back and re-reports the command it was given.
	run, err := s.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-reaped",
		Phase: "RUNNING", StartedAt: &startedAt,
	})
	if err != nil {
		t.Fatalf("resync patch: %v", err)
	}
	if run.Phase != "RUNNING" {
		t.Fatalf("phase = %q, want RUNNING", run.Phase)
	}
	if run.Message != overturned {
		t.Fatalf("message = %q, want %q; the run is running, so a message about a silent connector is a claim the row itself disproves", run.Message, overturned)
	}
	if run.FinishedAt != nil {
		t.Fatalf("FinishedAt = %v, want nil: the run started at %v, so a finish stamped before that is an ordering no run can have",
			run.FinishedAt, startedAt)
	}
	if run.StartedAt == nil || !run.StartedAt.Equal(startedAt) {
		t.Fatalf("StartedAt = %v, want %v from the report", run.StartedAt, startedAt)
	}

	// It really ends, and the finish it ends with is its own rather than the reaper's.
	run, err = s.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-reaped",
		Phase: "SUCCEEDED", FinishedAt: &finishedAt,
	})
	if err != nil {
		t.Fatalf("terminal patch: %v", err)
	}
	if run.Phase != "SUCCEEDED" {
		t.Fatalf("phase = %q, want SUCCEEDED", run.Phase)
	}
	if run.FinishedAt == nil || !run.FinishedAt.Equal(finishedAt) {
		t.Fatalf("FinishedAt = %v, want %v", run.FinishedAt, finishedAt)
	}
	if !run.FinishedAt.After(*run.StartedAt) {
		t.Fatalf("finished %v before it started %v", run.FinishedAt, run.StartedAt)
	}
	// The note survives the rest of the run, which is why the note is replaced, not deleted.
	stored, err := s.GetRun(id, "alice")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if stored.Message != overturned {
		t.Fatalf("stored message = %q, want %q; a run the watchdog was wrong about has to stay distinguishable from one it never touched", stored.Message, overturned)
	}
}

// The reaper never reaches the root cause, because a run nothing acked has no nodes to
// derive one from, but any other overturn does: root_cause_node is only ever written
// while it is empty, so a stale one would outlive the failure it was read off and no
// later patch would go back for it.
func runOverturnDropsRootCause(t *testing.T, s RunStore) {
	t.Helper()
	if _, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-rc", Phase: "RUNNING"}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	nodes := json.RawMessage(`[{"id":"n1","name":"build","phase":"FAILED","message":"exit 137 (OOMKilled)"}]`)
	run, err := s.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-rc", Phase: "FAILED", Nodes: nodes})
	if err != nil {
		t.Fatalf("UpdateRunStatus FAILED: %v", err)
	}
	if run.RootCauseNode != "build" {
		t.Fatalf("root cause not denormalised: %q; this test proves nothing unless it was", run.RootCauseNode)
	}

	retried := json.RawMessage(`[{"id":"n1","name":"build","phase":"RUNNING","message":""}]`)
	run, err = s.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-rc", Phase: "RUNNING", Nodes: retried})
	if err != nil {
		t.Fatalf("UpdateRunStatus RUNNING: %v", err)
	}
	if run.RootCauseNode != "" || run.RootCauseMessage != "" {
		t.Fatalf("root cause node=%q msg=%q survived the failure being overturned", run.RootCauseNode, run.RootCauseMessage)
	}
}

// Three patches that look adjacent to an overturn and are not: a run still queued
// behind a cluster lock, a redelivery of a terminal phase the run already had, and a
// report that has something of its own to say about the run.
func runOverturnOnlyOnAPhaseLeft(t *testing.T, s RunStore) {
	t.Helper()
	const lockMessage = "Waiting for argo/Mutex/dagweave-image-build lock. Lock status: 0/1"

	// Queued, not terminal: PENDING to RUNNING carries nothing to clean up after.
	if _, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-queued", Phase: "PENDING", Message: lockMessage}); err != nil {
		t.Fatalf("CreateRun queued: %v", err)
	}
	run, err := s.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-queued", Phase: "RUNNING"})
	if err != nil {
		t.Fatalf("UpdateRunStatus queued: %v", err)
	}
	if run.Message != lockMessage {
		t.Fatalf("message = %q, want the lock message a queued run arrived with", run.Message)
	}

	// Redelivered FAILED: the same phase is not a phase the run left.
	failedAt := time.Date(2026, 8, 16, 17, 21, 49, 0, time.UTC)
	if _, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-2", CommandID: "cmd-failed", Phase: "RUNNING"}); err != nil {
		t.Fatalf("CreateRun failed: %v", err)
	}
	if _, err := s.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-failed",
		Phase: "FAILED", Message: "exit 137 (OOMKilled)", FinishedAt: &failedAt,
	}); err != nil {
		t.Fatalf("UpdateRunStatus FAILED: %v", err)
	}
	run, err = s.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-failed", Phase: "FAILED"})
	if err != nil {
		t.Fatalf("UpdateRunStatus redelivered: %v", err)
	}
	if run.Message != "exit 137 (OOMKilled)" {
		t.Fatalf("message = %q, want the failure's own message: a redelivery overturns nothing", run.Message)
	}
	if run.FinishedAt == nil || !run.FinishedAt.Equal(failedAt) {
		t.Fatalf("FinishedAt = %v, want %v: a redelivery must not unfinish a finished run", run.FinishedAt, failedAt)
	}

	// A real overturn, but this report has its own account of the run and it wins.
	run, err = s.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-failed",
		Phase: "RUNNING", Message: "retrying build",
	})
	if err != nil {
		t.Fatalf("UpdateRunStatus overturn with message: %v", err)
	}
	if run.Message != "retrying build" {
		t.Fatalf("message = %q, want the report's own: what the connector says about the run now beats dagweave's note about the row", run.Message)
	}
	if run.FinishedAt != nil {
		t.Fatalf("FinishedAt = %v, want nil: the run is running again", run.FinishedAt)
	}
}

// A report without the trace id, from a connector too old to send one or sent
// before Argo stamped it, must not wipe the one already on record.
func TestUpdateRunStatusKeepsTheTraceID(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-t", Phase: "PENDING"})
	patch := RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-t", Phase: "RUNNING", TraceID: "4bf92f3577b34da6a3ce929d0e0e4736"}
	if _, err := m.UpdateRunStatus(patch); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	patch.Phase, patch.TraceID = "SUCCEEDED", ""
	if _, err := m.UpdateRunStatus(patch); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if r, _ := m.GetRun(id, "alice"); r.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("TraceID = %q after a report without one", r.TraceID)
	}
}

// A retried run reports a new start: its duration still runs from the first one.
func TestUpdateRunStatusKeepsTheFirstStart(t *testing.T) {
	s := NewMemory()
	first := time.Date(2026, 8, 16, 10, 0, 0, 0, time.UTC)
	later := first.Add(time.Hour)
	if _, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd", Phase: "FAILED", StartedAt: &first}); err != nil {
		t.Fatal(err)
	}
	run, err := s.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd", Phase: "RUNNING", StartedAt: &later})
	if err != nil {
		t.Fatal(err)
	}
	if run.StartedAt == nil || !run.StartedAt.Equal(first) {
		t.Fatalf("StartedAt = %v, want %v", run.StartedAt, first)
	}
}
