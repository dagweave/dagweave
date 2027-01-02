package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// Argo reports no workflow-level suspend, so the run keeps it until it is resumed or stopped.
func TestRunKeepsThatItIsSuspended(t *testing.T) {
	h := newQueueHarness(t, 5)
	answerControls(t, h, true)
	read := func(id string) (bool, bool) {
		t.Helper()
		var d runDetail
		getJSON(t, h.http.URL+"/api/runs/"+id, &d)
		var list []runSummary
		getJSON(t, h.http.URL+"/api/runs", &list)
		for _, r := range list {
			if r.ID == id {
				return d.Suspended, r.Suspended
			}
		}
		t.Fatalf("run %s not listed", id)
		return false, false
	}
	for _, end := range []string{"resume", "stop"} {
		id := startRunning(t, h)
		postStatus(t, h.http.URL+"/api/runs/"+id+"/suspend", nil, http.StatusNoContent)
		if detail, list := read(id); !detail || !list {
			t.Fatalf("after suspend: detail %t list %t", detail, list)
		}
		postStatus(t, h.http.URL+"/api/runs/"+id+"/"+end, nil, http.StatusNoContent)
		if detail, list := read(id); detail || list {
			t.Fatalf("after %s: detail %t list %t", end, detail, list)
		}
	}
}

// A person's stop is recorded when Stop is pressed, and a retry forgets it.
func TestRunKeepsWhoStoppedIt(t *testing.T) {
	h := newQueueHarness(t, 5)
	answerControls(t, h, true)
	id := startRunning(t, h)
	postStatus(t, h.http.URL+"/api/runs/"+id+"/stop", nil, http.StatusNoContent)
	run, err := h.store.GetRun(id, store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, CommandID: run.CommandID,
		Phase: "FAILED", Message: "Stopped with strategy 'Stop'",
	}); err != nil {
		t.Fatal(err)
	}
	var d runDetail
	getJSON(t, h.http.URL+"/api/runs/"+id, &d)
	if d.Stopped == nil {
		t.Fatalf("stopped run reads %+v", d)
	}
	stopped, _ := h.store.GetRun(id, store.GlobalOwner)
	if got := failureDetail(stopped); got != "Stopped" {
		t.Fatalf("notification says %q", got)
	}
	stopped.StoppedBy = "dana@example.com"
	if got := failureDetail(stopped); got != "Stopped by dana@example.com" {
		t.Fatalf("notification says %q", got)
	}

	postStatus(t, h.http.URL+"/api/runs/"+id+"/retry", nil, http.StatusNoContent)
	if after, _ := h.store.GetRun(id, store.GlobalOwner); after.StopRequested || after.Stop() != nil {
		t.Fatalf("a retried run is still stopped: %+v", after.Stop())
	}
}

// A retry the cluster never confirmed may have landed, so a later failure is not put down to the earlier stop.
func TestARetryNobodyConfirmedForgetsTheStop(t *testing.T) {
	old := applyAckTimeout
	applyAckTimeout = 50 * time.Millisecond
	t.Cleanup(func() { applyAckTimeout = old })
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	sub := h.dispatcher.Subscribe(h.connID)
	h.dispatcher.MarkControlsRuns(h.connID, sub, true)
	t.Cleanup(func() { h.dispatcher.Unsubscribe(h.connID, sub) })
	run, err := h.store.GetRun(id, store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.MarkRunStopRequested(id, run.OwnerID, "dana@example.com"); err != nil {
		t.Fatal(err)
	}
	report := func(phase string) {
		t.Helper()
		if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{
			OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, CommandID: run.CommandID, Phase: phase,
		}); err != nil {
			t.Fatal(err)
		}
	}
	report("FAILED")
	postStatus(t, h.http.URL+"/api/runs/"+id+"/retry", nil, http.StatusGatewayTimeout)
	report("RUNNING")
	report("FAILED")
	if after, _ := h.store.GetRun(id, store.GlobalOwner); after.Phase != "FAILED" || after.Stop() != nil {
		t.Fatalf("after a retry that landed: phase %s stop %+v", after.Phase, after.Stop())
	}
}
