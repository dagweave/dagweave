package api

import (
	"net/http"
	"testing"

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
