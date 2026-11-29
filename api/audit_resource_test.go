package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

func TestAuditWorkflowCreate(t *testing.T) {
	m := store.NewMemory()
	s := &Server{Store: m, Audit: m}

	w := httptest.NewRecorder()
	s.createWorkflow(w, reqAsUser(http.MethodPost, `{"name":"w","nodes":[],"edges":[]}`, auth.User{ID: "u1", Email: "u1@test"}))
	if w.Code != http.StatusOK {
		t.Fatalf("create status %d, body %s", w.Code, w.Body)
	}

	ev, _ := m.ListAudit(store.AuditFilter{OwnerID: "u1"})
	if len(ev) != 1 || ev[0].Action != auditActionWorkflowCreate {
		t.Fatalf("want one workflow.create, got %+v", ev)
	}
	if ev[0].ActorEmail != "u1@test" || ev[0].ObjectType != "workflow" || ev[0].ObjectID == "" {
		t.Errorf("event fields wrong: %+v", ev[0])
	}
	if string(ev[0].Details) != `{"name":"w"}` {
		t.Errorf("details = %s, want the workflow's name", ev[0].Details)
	}
}

func TestAuditWorkflowDelete(t *testing.T) {
	m := store.NewMemory()
	s := &Server{Store: m, Audit: m}
	id, err := m.Create(json.RawMessage(`{"name":"w","nodes":[],"edges":[]}`), "w", "", "u1")
	if err != nil {
		t.Fatalf("seed workflow: %v", err)
	}

	r := reqAsUser(http.MethodDelete, "", auth.User{ID: "u1"})
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.deleteWorkflow(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete status %d, want 204", w.Code)
	}

	ev, _ := m.ListAudit(store.AuditFilter{OwnerID: "u1"})
	if len(ev) != 1 || ev[0].Action != auditActionWorkflowDelete || ev[0].ObjectID != id {
		t.Fatalf("want one workflow.delete for %s, got %+v", id, ev)
	}
	// Once it is gone the name is the only thing that says which workflow this was.
	if string(ev[0].Details) != `{"name":"w"}` {
		t.Errorf("details = %s, want the deleted workflow's name", ev[0].Details)
	}
}
