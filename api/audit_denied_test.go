package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// detailsOf decodes an event's Details blob.
func detailsOf(t *testing.T, e store.AuditEvent) map[string]any {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(e.Details, &d); err != nil {
		t.Fatalf("decode details %q: %v", e.Details, err)
	}
	return d
}

// The headline claim: a refusal is in the trail, marked denied, not filed under 500.
func TestAuditRBACDenialIsRecorded(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	s := &Server{Store: st, Audit: st, Authz: checkerFor("u1", authz.RoleViewer)}

	w := httptest.NewRecorder()
	r := reqAs(http.MethodPut, `{"name":"w2"}`, "u1")
	r.SetPathValue("id", id)
	s.updateWorkflow(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer update: status %d, want 403", w.Code)
	}

	e := onlyEvent(t, st, "u1")
	if e.Outcome != store.AuditOutcomeDenied {
		t.Fatalf("outcome %q, want %q", e.Outcome, store.AuditOutcomeDenied)
	}
	if e.Action != "workflow.write" || e.ObjectType != "workflow" || e.ObjectID != id {
		t.Errorf("event = %q on %s/%s, want workflow.write on the workflow", e.Action, e.ObjectType, e.ObjectID)
	}
	d := detailsOf(t, e)
	if d["authzAction"] != string(authz.ActionWorkflowWrite) || d["reason"] != "rbac_denied" {
		t.Errorf("details = %v, want the raw authz action and a denial reason", d)
	}
}

// A denial outcome is distinct from a failure, which is what makes it filterable.
func TestAuditDeniedFiltersApartFromFailure(t *testing.T) {
	st := store.NewMemory()
	// A real workflow: delete resolves the id before it gates, so a made-up one is a
	// 404 and never reaches the role check this is about.
	wfID, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	s := &Server{Store: st, Audit: st, Authz: checkerFor("u1", authz.RoleViewer)}
	s.recordAudit(reqAs(http.MethodPost, "", "u1"), "u1", auditActionWorkflowCreate, store.AuditOutcomeFailure, "workflow", wfID, nil)

	w := httptest.NewRecorder()
	r := reqAs(http.MethodDelete, "", "u1")
	r.SetPathValue("id", wfID)
	s.deleteWorkflow(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer delete: status %d, want 403", w.Code)
	}

	denied, err := st.ListAudit(store.AuditFilter{OwnerID: "u1", Outcome: store.AuditOutcomeDenied})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(denied) != 1 || denied[0].Action != "workflow.delete" {
		t.Fatalf("denied events = %+v, want only the refused delete", denied)
	}
}

// An impersonating admin is refused a mutation; the trail names the admin, not their victim.
func TestAuditImpersonationDenialNamesTheAdmin(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Audit: st}

	r := httptest.NewRequest(http.MethodPut, "/", nil)
	ctx := contextWithUser(r.Context(), auth.User{ID: "target", Email: "target@test"})
	ctx = contextWithImpersonation(ctx, impersonation{realAdminID: "admin", realAdminEmail: "admin@test"})
	r = r.WithContext(ctx)

	err := s.authorize(r, authz.ActionWorkflowWrite, authz.Object{Type: "workflow", ID: "wf1"})
	if he, ok := err.(*httpError); !ok || he.status != http.StatusForbidden {
		t.Fatalf("authorize under impersonation = %v, want 403", err)
	}

	e := onlyEvent(t, st, "target")
	if e.Outcome != store.AuditOutcomeDenied || e.ActorUserID != "admin" {
		t.Fatalf("event = %q by %q, want denied by the real admin", e.Outcome, e.ActorUserID)
	}
	if detailsOf(t, e)["details"] == nil {
		t.Errorf("details = %v, want the impersonation wrapper kept", string(e.Details))
	}
}

// Both seams off means no denial can happen, so nothing is written.
func TestAuditNoDenialWhenSeamsOff(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	s := &Server{Store: st, Audit: st}
	if err := s.authorize(reqAs(http.MethodPut, "", "u1"), authz.ActionWorkflowWrite, ownedWorkflowObj(t, st, id, "u1")); err != nil {
		t.Fatalf("seams off: authorize = %v, want nil", err)
	}
	ev, _ := st.ListAudit(store.AuditFilter{OwnerID: "u1"})
	if len(ev) != 0 {
		t.Fatalf("events with both seams off = %+v, want none", ev)
	}
}

// Sharing a workflow and taking it back both leave a record.
func TestAuditGrantCreateAndRevoke(t *testing.T) {
	s, mem := grantsServer(t)
	s.Audit = mem
	id, err := mem.Create([]byte(`{"name":"w"}`), "w", "", "acme")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}

	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"editor"}`, "alice", "acme", "workflow", id, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGrant: status %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.revokeGrant(w, grantReq(http.MethodDelete, "", "alice", "acme", "workflow", id, "bob", "editor"))
	if w.Code != http.StatusNoContent {
		t.Fatalf("revokeGrant: status %d: %s", w.Code, w.Body.String())
	}

	for _, want := range []string{auditActionGrantCreate, auditActionGrantRevoke} {
		ev, _ := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: want})
		if len(ev) != 1 || ev[0].Outcome != store.AuditOutcomeSuccess || ev[0].ObjectID != id {
			t.Fatalf("%s events = %+v, want one success on %s", want, ev, id)
		}
		if detailsOf(t, ev[0])["granteeUserId"] != "bob" {
			t.Errorf("%s details = %s, want the grantee named", want, ev[0].Details)
		}
	}
}

// Sharing with someone outside the owning team is refused, and the refusal is recorded.
func TestAuditGrantOutsideTeamIsDenied(t *testing.T) {
	s, mem := grantsServer(t)
	s.Audit = mem

	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"carol","relation":"editor"}`, "alice", "acme", "workflow", acmeWorkflow(t, mem), "", ""))
	if w.Code != http.StatusNotFound {
		t.Fatalf("grant to an outsider: status %d, want 404", w.Code)
	}

	e := onlyEvent(t, mem, "acme")
	if e.Action != auditActionGrantCreate || e.Outcome != store.AuditOutcomeDenied {
		t.Fatalf("event = %q/%q, want grant.create denied", e.Action, e.Outcome)
	}
}

// Enrolment is a real action, so a spent token is a denial someone can see.
func TestAuditConnectorEnroll(t *testing.T) {
	st := store.NewMemory()
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	svc.Audit = st
	id, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	if _, err := svc.Enroll(context.Background(), enrollReq(token, pub)); err != nil {
		t.Fatalf("first Enroll: %v", err)
	}
	ev, _ := st.ListAudit(store.AuditFilter{OwnerID: "alice"})
	if len(ev) != 1 || ev[0].Outcome != store.AuditOutcomeSuccess || ev[0].ObjectID != id {
		t.Fatalf("after enrol, events = %+v, want one success on %s", ev, id)
	}
	if detailsOf(t, ev[0])["clusterId"] != "cluster-1" {
		t.Errorf("details = %s, want the cluster named", ev[0].Details)
	}

	// A rejected key is a refused enrolment, and it is on the record too.
	id2, token2, _ := st.CreateConnector("alice", "c2")
	if _, err := svc.Enroll(context.Background(), enrollReq(token2, []byte("too short"))); err == nil {
		t.Fatal("a short public key must be rejected")
	}
	bad, _ := st.ListAudit(store.AuditFilter{OwnerID: "alice", Outcome: store.AuditOutcomeFailure})
	if len(bad) != 1 || bad[0].ObjectID != id2 {
		t.Fatalf("failure events = %+v, want the bad key on %s", bad, id2)
	}
	if detailsOf(t, bad[0])["reason"] != "invalid_public_key" {
		t.Errorf("details = %s, want the rejection reason", bad[0].Details)
	}
}

func TestAuditConnectorCreateAndDelete(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Audit: st}

	w := httptest.NewRecorder()
	s.createConnector(w, reqAs(http.MethodPost, `{"name":"prod"}`, "u1"))
	if w.Code != http.StatusOK {
		t.Fatalf("createConnector: status %d: %s", w.Code, w.Body.String())
	}
	var created connectorCreateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}

	w = httptest.NewRecorder()
	r := reqAs(http.MethodDelete, "", "u1")
	r.SetPathValue("id", created.ID)
	s.deleteConnector(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("deleteConnector: status %d: %s", w.Code, w.Body.String())
	}

	for _, want := range []string{auditActionConnectorCreate, auditActionConnectorDelete} {
		ev, _ := st.ListAudit(store.AuditFilter{OwnerID: "u1", Action: want})
		if len(ev) != 1 || ev[0].ObjectID != created.ID {
			t.Fatalf("%s events = %+v, want one on %s", want, ev, created.ID)
		}
	}
}

func TestAuditTriggerCreateAndDelete(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: NewDispatcher(), Audit: st}
	connID, _ := enrolledOwnedConnector(t, st, "u1")
	wfID, err := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}

	body := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","type":"manual","enabled":true}`
	w := httptest.NewRecorder()
	s.createTrigger(w, reqAs(http.MethodPost, body, "u1"))
	if w.Code != http.StatusOK {
		t.Fatalf("createTrigger: status %d: %s", w.Code, w.Body.String())
	}
	var created triggerCreateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode trigger: %v", err)
	}

	w = httptest.NewRecorder()
	r := reqAs(http.MethodDelete, "", "u1")
	r.SetPathValue("id", created.ID)
	s.deleteTrigger(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("deleteTrigger: status %d: %s", w.Code, w.Body.String())
	}

	for _, want := range []string{auditActionTriggerCreate, auditActionTriggerDelete} {
		ev, _ := st.ListAudit(store.AuditFilter{OwnerID: "u1", Action: want})
		if len(ev) != 1 || ev[0].ObjectID != created.ID {
			t.Fatalf("%s events = %+v, want one on %s", want, ev, created.ID)
		}
	}
}
