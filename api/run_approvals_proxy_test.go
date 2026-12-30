package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// Behind a proxy the server does not trust, the audit details are nested one level down.
// The approver still shows.
func TestApproverShowsThroughAnUntrustedProxy(t *testing.T) {
	h := newQueueHarness(t, 5)
	h.srv.Audit = h.store
	id := startRunning(t, h)
	answerControls(t, h, true)
	run, _ := h.store.GetRun(id, store.GlobalOwner)
	if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
		CommandID: run.CommandID, Phase: "RUNNING",
		Nodes: json.RawMessage(`[{"id":"s1","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`)}); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, h.http.URL+"/api/runs/"+id+"/resume", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var d runDetail
	getJSON(t, h.http.URL+"/api/runs/"+id, &d)
	if len(d.Approvals) != 1 || d.Approvals[0].Steps != "approve-prod" {
		t.Fatalf("resume %d, approvals = %+v, want one of approve-prod", res.StatusCode, d.Approvals)
	}
}
