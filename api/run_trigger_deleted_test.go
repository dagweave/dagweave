package api

import (
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A run whose trigger is gone says so, rather than leaving an id that leads nowhere.
func TestRunDetailSaysItsTriggerWasDeleted(t *testing.T) {
	h := newQueueHarness(t, 5)
	h.srv.Triggers = h.store
	id, err := h.store.CreateRun(store.Run{OwnerID: store.GlobalOwner, ConnectorID: h.connID,
		TriggerID: "gone", Source: "webhook", Phase: "SUCCEEDED"})
	if err != nil {
		t.Fatal(err)
	}
	var d runDetail
	getJSON(t, h.http.URL+"/api/runs/"+id, &d)
	if !d.TriggerDeleted {
		t.Fatalf("triggerDeleted = false for trigger %q", d.TriggerID)
	}
}
