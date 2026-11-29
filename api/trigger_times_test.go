package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// POST /api/triggers must answer createdAt and updatedAt from the copy the store stamped, not the zero-time copy the handler kept.
func TestCreateTriggerAnswersTheTimesItStored(t *testing.T) {
	createTriggerAnswersTheTimesItStored(t, store.NewMemory())
}

// createTriggerAnswersTheTimesItStored creates a trigger in triggers and reads it
// back through the list, so the create answer is held to the stored row and not to itself.
func createTriggerAnswersTheTimesItStored(t *testing.T, triggers store.TriggerStore) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: triggers, Dispatcher: d}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)

	var created map[string]any
	postJSON(t, srv.URL+"/api/triggers", []byte(`{"workflowId":"`+wfID+`","connectorId":"`+connID+
		`","namespace":"argo","type":"manual","enabled":true}`), http.StatusOK, &created)
	var list []map[string]any
	getJSON(t, srv.URL+"/api/triggers", &list)
	if len(list) != 1 {
		t.Fatalf("want the one trigger back, got %d", len(list))
	}
	for _, key := range []string{"createdAt", "updatedAt"} {
		got, _ := created[key].(string)
		if strings.HasPrefix(got, "0001-") {
			t.Errorf("the create answered %s %s, the zero time, which renders and sorts as year 1", key, got)
		}
		if stored := list[0][key]; got != stored {
			t.Errorf("the create answered %s %q and the stored trigger reads %v", key, got, stored)
		}
	}
}
