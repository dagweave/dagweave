package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

func TestTheRunsListsTakeAnUpperBound(t *testing.T) {
	h := newQueueHarness(t, 5)
	at := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	for _, created := range []time.Time{at.Add(-time.Hour), at, at.Add(time.Hour)} {
		if _, err := h.store.CreateRun(store.Run{OwnerID: store.GlobalOwner, WorkflowID: h.wfID, Phase: "SUCCEEDED", CreatedAt: created}); err != nil {
			t.Fatal(err)
		}
	}
	var rows []runSummary
	getJSON(t, h.http.URL+"/api/runs?until="+url.QueryEscape(at.Format(time.RFC3339)), &rows)
	if len(rows) != 1 || !rows[0].CreatedAt.Equal(at.Add(-time.Hour)) {
		t.Fatalf("until listed %+v, want only the run before it", rows)
	}
	for _, path := range []string{"/api/runs", "/api/runs/adopted"} {
		if got := getStatus(t, h.http.URL+path+"?until=yesterday"); got != http.StatusBadRequest {
			t.Errorf("%s with a malformed until = %d, want 400", path, got)
		}
	}
}
