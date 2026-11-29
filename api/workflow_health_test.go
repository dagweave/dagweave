package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// healthServer wires a memory store behind the metrics routes.
func healthServer(t *testing.T, st *store.Memory) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer((&Server{Store: st, Runs: st, Dispatcher: NewDispatcher()}).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func seedRunAt(st *store.Memory, workflowID, phase string, ago time.Duration, durSec int) {
	created := time.Now().Add(-ago)
	r := store.Run{WorkflowID: workflowID, Phase: phase, CreatedAt: created}
	if durSec > 0 {
		st2 := created
		fin := created.Add(time.Duration(durSec) * time.Second)
		r.StartedAt, r.FinishedAt = &st2, &fin
	}
	st.CreateRun(r)
}

func rowFor(rows []workflowHealthRow, id string) (workflowHealthRow, bool) {
	for _, r := range rows {
		if r.WorkflowID == id {
			return r, true
		}
	}
	return workflowHealthRow{}, false
}

// TestWorkflowsHealthEndpoint covers the shape the Executions table reads: a row per workflow with its own percentiles, names resolved, the window's own start echoed back, and a workflow that has not run present with zeros: a schedule that stopped firing is a finding.
func TestWorkflowsHealthEndpoint(t *testing.T) {
	st := store.NewMemory()
	slow, _ := st.Create(json.RawMessage(`{}`), "nightly-warehouse-load", "", "")
	fast, _ := st.Create(json.RawMessage(`{}`), "customer-data-export", "", "")
	idle, _ := st.Create(json.RawMessage(`{}`), "never-run", "", "")

	for i := 0; i < 3; i++ {
		seedRunAt(st, slow, "SUCCEEDED", time.Duration(i+1)*time.Hour, 2400)
		seedRunAt(st, fast, "SUCCEEDED", time.Duration(i+1)*time.Hour, 60)
	}
	seedRunAt(st, fast, "FAILED", 30*time.Minute, 0)

	srv := healthServer(t, st)
	var got workflowsHealthResponse
	getJSON(t, srv.URL+"/api/metrics/workflows?days=1", &got)

	if got.Days != 1 {
		t.Fatalf("days = %d, want 1", got.Days)
	}
	if time.Since(got.Since) < 23*time.Hour {
		t.Fatalf("since = %v, want roughly 24h ago", got.Since)
	}
	if len(got.Workflows) != 3 {
		t.Fatalf("want a row per saved workflow, got %d: %+v", len(got.Workflows), got.Workflows)
	}

	slowRow, _ := rowFor(got.Workflows, slow)
	fastRow, _ := rowFor(got.Workflows, fast)
	if slowRow.WorkflowName != "nightly-warehouse-load" {
		t.Fatalf("name not resolved: %+v", slowRow)
	}
	if slowRow.RuntimeP50Sec != 2400 || fastRow.RuntimeP50Sec != 60 {
		t.Fatalf("percentiles blended: slow p50 %v, fast p50 %v", slowRow.RuntimeP50Sec, fastRow.RuntimeP50Sec)
	}
	if fastRow.Failed != 1 || fastRow.Succeeded != 3 {
		t.Fatalf("fast row counts = %+v", fastRow)
	}
	if fastRow.RuntimeSamples != 3 {
		t.Fatalf("RuntimeSamples = %d, want 3: the failure was never timed", fastRow.RuntimeSamples)
	}

	idleRow, ok := rowFor(got.Workflows, idle)
	if !ok {
		t.Fatalf("a workflow with no runs in the window must still have a row: %+v", got.Workflows)
	}
	if idleRow.Total != 0 || idleRow.SuccessRate != 0 || idleRow.LastRunAt != nil {
		t.Fatalf("a workflow with no runs must be all zeros: %+v", idleRow)
	}
}

// TestWorkflowsHealthReportsFailedRuntimes puts the failures' own median on the
// wire, under the names the table reads. Decoded into a map because a
// struct decodes its own typo happily and the table is on the other side of the JSON.
func TestWorkflowsHealthReportsFailedRuntimes(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "nightly-warehouse-load", "", "")
	for i := 0; i < 3; i++ {
		seedRunAt(st, wf, "SUCCEEDED", time.Duration(i+1)*time.Minute, 60)
	}
	seedRunAt(st, wf, "FAILED", 4*time.Minute, 2400)
	seedRunAt(st, wf, "ERROR", 5*time.Minute, 2400)
	seedRunAt(st, wf, "FAILED", 6*time.Minute, 0)

	srv := healthServer(t, st)
	var got struct {
		Workflows []map[string]any `json:"workflows"`
	}
	getJSON(t, srv.URL+"/api/metrics/workflows?days=1", &got)

	var row map[string]any
	for _, r := range got.Workflows {
		if r["workflowId"] == wf {
			row = r
		}
	}
	if row == nil {
		t.Fatalf("no row for %s: %+v", wf, got.Workflows)
	}
	if row["runtimeP50Sec"] != 60.0 || row["runtimeSamples"] != 3.0 {
		t.Fatalf("success percentile = %v over %v runs, want 60 over 3", row["runtimeP50Sec"], row["runtimeSamples"])
	}
	if row["failedRuntimeP50Sec"] != 2400.0 || row["failedRuntimeSamples"] != 2.0 {
		t.Fatalf("failed median = %v over %v runs, want 2400 over 2 (the untimed failure has no duration)",
			row["failedRuntimeP50Sec"], row["failedRuntimeSamples"])
	}
}

// TestWorkflowsHealthWindowScopes proves the ?days= selector actually scopes the
// rows, which is what lets the table, its totals and its tab counts agree.
func TestWorkflowsHealthWindowScopes(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "wf", "", "")
	seedRunAt(st, wf, "SUCCEEDED", 2*time.Hour, 30)
	seedRunAt(st, wf, "FAILED", 10*24*time.Hour, 0)

	srv := healthServer(t, st)

	var day workflowsHealthResponse
	getJSON(t, srv.URL+"/api/metrics/workflows?days=1", &day)
	row, _ := rowFor(day.Workflows, wf)
	if row.Total != 1 || row.Failed != 0 {
		t.Fatalf("24h window = %+v, want only the recent success", row)
	}

	var month workflowsHealthResponse
	getJSON(t, srv.URL+"/api/metrics/workflows?days=30", &month)
	row, _ = rowFor(month.Workflows, wf)
	if row.Total != 2 || row.Failed != 1 {
		t.Fatalf("30d window = %+v, want both runs", row)
	}
}

// TestWorkflowsHealthOwnerScoped keeps another owner's runs out.
func TestWorkflowsHealthOwnerScoped(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "wf", "", "")
	seedRunAt(st, wf, "SUCCEEDED", time.Hour, 30)
	st.CreateRun(store.Run{OwnerID: "someone-else", WorkflowID: wf, Phase: "FAILED", CreatedAt: time.Now().Add(-time.Hour)})

	srv := healthServer(t, st)
	var got workflowsHealthResponse
	getJSON(t, srv.URL+"/api/metrics/workflows?days=1", &got)
	row, _ := rowFor(got.Workflows, wf)
	if row.Total != 1 || row.Failed != 0 {
		t.Fatalf("row = %+v, want only this owner's run", row)
	}
}

// drillDown fetches the list the screen puts under a health row: one workflow's
// runs, cut at the instant the row's own counts were cut at.
func drillDown(t *testing.T, base, workflowID string, since time.Time) []runSummary {
	t.Helper()
	q := url.Values{"since": {since.Format(time.RFC3339Nano)}}
	var out []runSummary
	getJSON(t, fmt.Sprintf("%s/api/workflows/%s/runs?%s", base, url.PathEscape(workflowID), q.Encode()), &out)
	return out
}

// TestHealthRowAccountsForEveryRunItsDrillDownLists: every run listed under a row has to be in one of the two numbers the row publishes: Total for the ones that executed, Queued for the ones still waiting at dagweave. The aggregates cannot hold a queued run, which has no outcome or duration to average, but the list has to hold it, because cancelling it is the reader's only move. Publish only Total and the row says three while the list under it shows four.
func TestHealthRowAccountsForEveryRunItsDrillDownLists(t *testing.T) {
	st := store.NewMemory()
	busy, _ := st.Create(json.RawMessage(`{}`), "nightly-warehouse-load", "", "")
	waiting, _ := st.Create(json.RawMessage(`{}`), "customer-data-export", "", "")

	seedRunAt(st, busy, "SUCCEEDED", time.Hour, 60)
	seedRunAt(st, busy, "FAILED", 2*time.Hour, 30)
	seedRunAt(st, busy, "RUNNING", 3*time.Minute, 0)
	seedRunAt(st, busy, store.PhaseQueued, 2*time.Minute, 0)
	seedRunAt(st, busy, store.PhaseQueued, time.Minute, 0)
	// The worst form of it: this row read "no runs" and opening it listed one.
	seedRunAt(st, waiting, store.PhaseQueued, time.Minute, 0)

	srv := healthServer(t, st)
	var got workflowsHealthResponse
	getJSON(t, srv.URL+"/api/metrics/workflows?days=1", &got)

	for _, id := range []string{busy, waiting} {
		row, ok := rowFor(got.Workflows, id)
		if !ok {
			t.Fatalf("no health row for %s: %+v", id, got.Workflows)
		}
		if n := len(drillDown(t, srv.URL, id, got.Since)); n != row.Total+row.Queued {
			t.Fatalf("%s: the drill-down lists %d runs and the row publishes %d counted plus %d queued; both are on screen together",
				id, n, row.Total, row.Queued)
		}
	}

	// Which side each run landed on, so the sum cannot balance by miscounting one.
	busyRow, _ := rowFor(got.Workflows, busy)
	if busyRow.Total != 3 || busyRow.Running != 1 || busyRow.Queued != 2 {
		t.Fatalf("busy row = %+v, want total 3 (1 of them in flight) and 2 queued held out of it", busyRow)
	}
	waitingRow, _ := rowFor(got.Workflows, waiting)
	if waitingRow.Total != 0 || waitingRow.Queued != 1 {
		t.Fatalf("a workflow whose only run is waiting = %+v, want total 0 and queued 1", waitingRow)
	}

	// The name on the wire: the table reads JSON, and a struct decodes its own typo.
	var raw struct {
		Workflows []map[string]any `json:"workflows"`
	}
	getJSON(t, srv.URL+"/api/metrics/workflows?days=1", &raw)
	for _, r := range raw.Workflows {
		if r["workflowId"] == waiting && r["queued"] != 1.0 {
			t.Fatalf("queued = %v on the wire, want 1: %+v", r["queued"], r)
		}
	}
}

// TestWorkflowMetricsAccountsForEveryRunTheModalLists is the same arithmetic one
// screen over, where the per-workflow modal's tiles sit above the same list.
func TestWorkflowMetricsAccountsForEveryRunTheModalLists(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "nightly-warehouse-load", "", "")
	seedRunAt(st, wf, "SUCCEEDED", time.Hour, 60)
	seedRunAt(st, wf, store.PhaseQueued, time.Minute, 0)

	srv := healthServer(t, st)
	var met runMetricsResponse
	getJSON(t, srv.URL+"/api/workflows/"+wf+"/metrics?days=1", &met)

	if n := len(drillDown(t, srv.URL, wf, met.Since)); n != met.Total+met.Queued {
		t.Fatalf("the modal lists %d runs against %d counted plus %d queued", n, met.Total, met.Queued)
	}
	if met.Total != 1 || met.Queued != 1 {
		t.Fatalf("metrics = %+v, want the run that ran counted and the waiting one held apart", met)
	}
}

func bucketTotals(bs []store.RunBucket) (total, failed, running int) {
	for _, b := range bs {
		total += b.Total
		failed += b.Failed
		running += b.Running
	}
	return total, failed, running
}

// TestWorkflowsHealthStripFollowsWindow ties the strip's resolution to the window
// selector, not a fixed span: an hour a mark over a day, six hours over a
// week, a day over a month. The marks always tile the window exactly.
func TestWorkflowsHealthStripFollowsWindow(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "wf", "", "")
	seedRunAt(st, wf, "SUCCEEDED", 30*time.Minute, 30)

	srv := healthServer(t, st)
	for _, tc := range []struct{ days, buckets, seconds int }{
		{1, 24, 3600},
		{7, 28, 21600},
		{30, 30, 86400},
	} {
		var got workflowsHealthResponse
		getJSON(t, fmt.Sprintf("%s/api/metrics/workflows?days=%d", srv.URL, tc.days), &got)
		if got.BucketSeconds != tc.seconds {
			t.Fatalf("days=%d bucketSeconds = %d, want %d", tc.days, got.BucketSeconds, tc.seconds)
		}
		row, _ := rowFor(got.Workflows, wf)
		if len(row.Buckets) != tc.buckets {
			t.Fatalf("days=%d gave %d buckets, want %d", tc.days, len(row.Buckets), tc.buckets)
		}
		if span := tc.buckets * tc.seconds; span != tc.days*86400 {
			t.Fatalf("days=%d buckets cover %ds, want %ds", tc.days, span, tc.days*86400)
		}
		if row.Buckets[tc.buckets-1].Total != 1 {
			t.Fatalf("days=%d put the recent run outside the last bucket: %+v", tc.days, row.Buckets)
		}
	}
}

// TestWorkflowsHealthStripAgreesWithItsRow: the marks and the numbers next to them come from one population, another owner is in neither, and a workflow that never ran still gets a full row of empty marks.
func TestWorkflowsHealthStripAgreesWithItsRow(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "wf", "", "")
	idle, _ := st.Create(json.RawMessage(`{}`), "never-run", "", "")
	seedRunAt(st, wf, "SUCCEEDED", 2*time.Hour, 30)
	seedRunAt(st, wf, "FAILED", 3*time.Hour, 0)
	seedRunAt(st, wf, "RUNNING", 4*time.Hour, 0)
	st.CreateRun(store.Run{OwnerID: "someone-else", WorkflowID: wf, Phase: "FAILED", CreatedAt: time.Now().Add(-2 * time.Hour)})

	srv := healthServer(t, st)
	var got workflowsHealthResponse
	getJSON(t, srv.URL+"/api/metrics/workflows?days=1", &got)

	row, _ := rowFor(got.Workflows, wf)
	total, failed, running := bucketTotals(row.Buckets)
	if total != row.Total || failed != row.Failed+row.Errored || running != row.Running {
		t.Fatalf("strip %d/%d/%d against row %d/%d/%d: %+v", total, failed, running, row.Total, row.Failed+row.Errored, row.Running, row.Buckets)
	}
	if total != 3 {
		t.Fatalf("strip holds %d runs, want this owner's 3", total)
	}

	idleRow, _ := rowFor(got.Workflows, idle)
	if len(idleRow.Buckets) != 24 {
		t.Fatalf("a workflow that never ran has %d buckets, want a full 24 of them empty", len(idleRow.Buckets))
	}
	if n, _, _ := bucketTotals(idleRow.Buckets); n != 0 {
		t.Fatalf("a workflow that never ran has %d runs in its strip", n)
	}
}
