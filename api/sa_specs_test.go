// The approval flow, exercised through the handlers: a spec somebody built, somebody else decided
// on, and neither could change afterwards. Every transition and refusal has to land in the audit
// trail, so most tests assert on it as well as on the status code.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// specServer wires the scope server plus the spec store, and grants alice and bob
// dispatch on one scope so a spec has something to name.
func specServer(t *testing.T) (*Server, *store.Memory, *auth.MemoryStore, string) {
	t.Helper()
	s, mem, as, connID, _ := scopeServer(t)
	s.SASpecs = mem
	sc, err := mem.EnsureDispatchScope(store.DispatchScope{
		OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "prod",
	})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	return s, mem, as, sc.ID
}

// draft posts a complete draft as alice and returns the created spec.
func draft(t *testing.T, s *Server, scopeID, name string) saSpecView {
	t.Helper()
	body := map[string]any{
		"name": name, "templateId": "read-configmaps",
		"params": map[string]string{"namespace": "prod"},
		"userId": "bob", "scopeIds": []string{scopeID},
	}
	rec := call(t, s, s.createSASpec, "POST", "/api/sa-specs", body, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("createSASpec = %d, body %s", rec.Code, rec.Body.String())
	}
	var out saSpecView
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode spec: %v", err)
	}
	return out
}

// call runs one handler as a member of acme, with the spec id (if any) in the path.
func call(t *testing.T, s *Server, h http.HandlerFunc, method, path string, body any, actor string) *httptest.ResponseRecorder {
	t.Helper()
	payload := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		payload = string(b)
	}
	r := reqAsTeam(method, payload, actor, "acme")
	// The route registers {specId}; calling the handler directly has to set it too.
	if i := strings.Index(path, "/api/sa-specs/"); i == 0 {
		rest := strings.TrimPrefix(path, "/api/sa-specs/")
		r.SetPathValue("specId", strings.Split(rest, "/")[0])
	}
	rec := httptest.NewRecorder()
	h(rec, r)
	return rec
}

// specEvents returns the saspec.* events recorded so far, oldest first.
func specEvents(t *testing.T, mem *store.Memory, action string) []store.AuditEvent {
	t.Helper()
	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 200})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	out := []store.AuditEvent{}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Action == action {
			out = append(out, events[i])
		}
	}
	return out
}

// The migration test. A server with no spec store answers 404 on every route and
// changes nothing else, which is every install until run identity is wired.
func TestSASpecsUnmountedWithoutStore(t *testing.T) {
	s, _, _, _ := specServer(t)
	s.SASpecs = nil

	for _, h := range []http.HandlerFunc{s.listSASpecs, s.createSASpec, s.getSASpec, s.getSAApproval, s.listRunIdentityTemplates} {
		rec := call(t, s, h, "GET", "/api/sa-specs", nil, "alice")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("handler answered %d with no spec store, want 404", rec.Code)
		}
	}
	if s.Handler() == nil {
		t.Fatal("Handler returned nil with the spec seam off")
	}
}

// A draft is editable, and the edit sticks.
func TestDraftIsEditable(t *testing.T) {
	s, _, _, scopeID := specServer(t)
	sp := draft(t, s, scopeID, "prod-reader")

	rec := call(t, s, s.updateSASpec, "PUT", "/api/sa-specs/"+sp.ID, map[string]any{
		"name": "prod-reader", "templateId": "write-pvc",
		"groupId": "", "userId": "bob", "scopeIds": []string{scopeID},
	}, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("updateSASpec = %d, body %s", rec.Code, rec.Body.String())
	}
	var out saSpecView
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.TemplateID != "write-pvc" || out.State != store.SASpecDraft {
		t.Fatalf("after edit = (%s, %s), want (write-pvc, draft)", out.TemplateID, out.State)
	}
}

// Submitting freezes the spec: the same edit that just worked now conflicts.
func TestSubmittedSpecIsFrozen(t *testing.T) {
	s, mem, _, scopeID := specServer(t)
	sp := draft(t, s, scopeID, "prod-reader")

	rec := call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("submitSASpec = %d, body %s", rec.Code, rec.Body.String())
	}
	var pending saSpecView
	_ = json.Unmarshal(rec.Body.Bytes(), &pending)
	if pending.State != store.SASpecPending {
		t.Fatalf("state after submit = %q, want pending: the team does not auto-approve by default", pending.State)
	}

	rec = call(t, s, s.updateSASpec, "PUT", "/api/sa-specs/"+sp.ID, map[string]any{
		"name": "prod-reader", "templateId": "cluster-admin-please", "userId": "bob", "scopeIds": []string{scopeID},
	}, "alice")
	if rec.Code != http.StatusConflict {
		t.Fatalf("editing a pending spec = %d, want 409: a submitted spec must not be widenable", rec.Code)
	}
	denied := specEvents(t, mem, auditActionSASpecUpdate)
	if len(denied) != 1 || denied[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("recorded %d saspec.update events, want one denial", len(denied))
	}
}

// Approving is a different right from writing: an editor who may build a spec may not bless it.
func TestEditorCannotApprove(t *testing.T) {
	s, mem, _, scopeID := specServer(t)
	sp := draft(t, s, scopeID, "prod-reader")
	if rec := call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "alice"); rec.Code != http.StatusOK {
		t.Fatalf("submit = %d", rec.Code)
	}

	rec := call(t, s, s.approveSASpec, "POST", "/api/sa-specs/"+sp.ID+"/approve", nil, "bob")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bob (editor) approving = %d, want 403", rec.Code)
	}
	refusals := specEvents(t, mem, "saspec.approve")
	if len(refusals) != 1 || refusals[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("recorded %d saspec.approve events, want one denial from authorize()", len(refusals))
	}

	// The same call as an admin lands.
	rec = call(t, s, s.approveSASpec, "POST", "/api/sa-specs/"+sp.ID+"/approve", map[string]string{"note": "looks fine"}, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("alice (admin) approving = %d, body %s", rec.Code, rec.Body.String())
	}
	var out saSpecView
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.State != store.SASpecApproved || out.DecidedBy != "alice" || out.DecisionNote != "looks fine" {
		t.Fatalf("approved spec = %+v, want approved by alice with the note", out)
	}
}

// Two approvers racing: the second one is told the row already moved, not silently ignored.
func TestSecondDecisionConflicts(t *testing.T) {
	s, _, _, scopeID := specServer(t)
	sp := draft(t, s, scopeID, "prod-reader")
	_ = call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "alice")
	if rec := call(t, s, s.approveSASpec, "POST", "/api/sa-specs/"+sp.ID+"/approve", nil, "alice"); rec.Code != http.StatusOK {
		t.Fatalf("first approve = %d", rec.Code)
	}
	rec := call(t, s, s.rejectSASpec, "POST", "/api/sa-specs/"+sp.ID+"/reject", nil, "alice")
	if rec.Code != http.StatusConflict {
		t.Fatalf("rejecting an approved spec = %d, want 409", rec.Code)
	}
}

// Revoking stops the next dispatch; the row stays as the record that it was once approved.
func TestRevokeLeavesTheRecord(t *testing.T) {
	s, mem, _, scopeID := specServer(t)
	sp := draft(t, s, scopeID, "prod-reader")
	_ = call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "alice")
	_ = call(t, s, s.approveSASpec, "POST", "/api/sa-specs/"+sp.ID+"/approve", nil, "alice")

	if got, _ := mem.ListApprovedSASpecs("acme", scopeID); len(got) != 1 {
		t.Fatalf("approved specs on the scope = %d, want 1", len(got))
	}
	if rec := call(t, s, s.revokeSASpec, "POST", "/api/sa-specs/"+sp.ID+"/revoke", nil, "alice"); rec.Code != http.StatusOK {
		t.Fatalf("revoke = %d", rec.Code)
	}
	if got, _ := mem.ListApprovedSASpecs("acme", scopeID); len(got) != 0 {
		t.Fatal("a revoked spec is still offered at dispatch")
	}
	if _, err := mem.GetSASpec(sp.ID, "acme"); err != nil {
		t.Fatalf("the revoked row is gone: %v", err)
	}
}

// A decided spec cannot be deleted, and a draft can.
func TestOnlyDraftsAreDeletable(t *testing.T) {
	s, _, _, scopeID := specServer(t)
	kept := draft(t, s, scopeID, "kept")
	_ = call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+kept.ID+"/submit", nil, "alice")
	if rec := call(t, s, s.deleteSASpec, "DELETE", "/api/sa-specs/"+kept.ID, nil, "alice"); rec.Code != http.StatusConflict {
		t.Fatalf("deleting a pending spec = %d, want 409", rec.Code)
	}

	scratch := draft(t, s, scopeID, "scratch")
	if rec := call(t, s, s.deleteSASpec, "DELETE", "/api/sa-specs/"+scratch.ID, nil, "alice"); rec.Code != http.StatusNoContent {
		t.Fatalf("deleting a draft = %d, want 204", rec.Code)
	}
}

// Forking is how a frozen spec changes: a new draft at version+1, the old one untouched.
func TestForkMintsTheNextVersion(t *testing.T) {
	s, mem, _, scopeID := specServer(t)
	sp := draft(t, s, scopeID, "prod-reader")
	_ = call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "alice")
	_ = call(t, s, s.approveSASpec, "POST", "/api/sa-specs/"+sp.ID+"/approve", nil, "alice")

	rec := call(t, s, s.forkSASpec, "POST", "/api/sa-specs/"+sp.ID+"/fork", nil, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("fork = %d, body %s", rec.Code, rec.Body.String())
	}
	var forked saSpecView
	_ = json.Unmarshal(rec.Body.Bytes(), &forked)
	if forked.Version != sp.Version+1 || forked.State != store.SASpecDraft {
		t.Fatalf("fork = version %d state %q, want version %d draft", forked.Version, forked.State, sp.Version+1)
	}
	original, err := mem.GetSASpec(sp.ID, "acme")
	if err != nil || original.State != store.SASpecApproved {
		t.Fatalf("forking changed the original: %+v %v", original, err)
	}
}

// Auto-approve collapses submit and approve for someone who held both rights, and says so in the trail.
func TestAutoApproveRecordsSelfApproval(t *testing.T) {
	s, mem, as, scopeID := specServer(t)
	if err := as.SetSAAutoApprove(context.Background(), "acme", true); err != nil {
		t.Fatalf("SetSAAutoApprove: %v", err)
	}
	sp := draft(t, s, scopeID, "prod-reader")

	rec := call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("submit = %d, body %s", rec.Code, rec.Body.String())
	}
	var out saSpecView
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.State != store.SASpecApproved {
		t.Fatalf("state = %q, want approved under auto-approve", out.State)
	}
	events := specEvents(t, mem, auditActionSASpecApprove)
	if len(events) != 1 {
		t.Fatalf("recorded %d saspec.approve events, want 1", len(events))
	}
	var details map[string]any
	_ = json.Unmarshal(events[0].Details, &details)
	if details["selfApproved"] != "true" {
		t.Fatalf("audit details = %v, want selfApproved=true: self-approval is recorded, not forbidden", details)
	}
}

// Auto-approve does not turn an editor into an approver; bob still stops at pending.
func TestAutoApproveStillNeedsTheRight(t *testing.T) {
	s, _, as, scopeID := specServer(t)
	if err := as.SetSAAutoApprove(context.Background(), "acme", true); err != nil {
		t.Fatalf("SetSAAutoApprove: %v", err)
	}
	sp := draft(t, s, scopeID, "prod-reader")

	rec := call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "bob")
	if rec.Code != http.StatusOK {
		t.Fatalf("bob submitting = %d, body %s", rec.Code, rec.Body.String())
	}
	var out saSpecView
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.State != store.SASpecPending {
		t.Fatalf("state = %q, want pending: bob cannot approve, auto-approve or not", out.State)
	}
}

// The control-plane half of escalation prevention: a template the cluster's own
// menu does not offer is refused before anything is applied, with a message that
// says where the menu comes from.
func TestSubmitRefusesTemplateOffTheMenu(t *testing.T) {
	s, mem, _, scopeID := specServer(t)
	sc, err := mem.GetDispatchScope(scopeID, "acme")
	if err != nil {
		t.Fatalf("GetDispatchScope: %v", err)
	}
	if err := mem.TouchHeartbeat(sc.ConnectorID, "v1", nil,
		[]store.RunIdentityTemplate{{ID: "read-configmaps", Label: "Read ConfigMaps"}}, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}

	// One the operator turned on goes through.
	ok := draft(t, s, scopeID, "allowed")
	if rec := call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+ok.ID+"/submit", nil, "alice"); rec.Code != http.StatusOK {
		t.Fatalf("submitting an on-menu template = %d, body %s", rec.Code, rec.Body.String())
	}

	// One they did not is refused, and the refusal explains itself.
	greedy := draft(t, s, scopeID, "greedy")
	if rec := call(t, s, s.updateSASpec, "PUT", "/api/sa-specs/"+greedy.ID, map[string]any{
		"name": "greedy", "templateId": "cluster-admin-please", "userId": "bob", "scopeIds": []string{scopeID},
	}, "alice"); rec.Code != http.StatusOK {
		t.Fatalf("update = %d", rec.Code)
	}
	rec := call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+greedy.ID+"/submit", nil, "alice")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("submitting an off-menu template = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "cluster-admin-please") || !strings.Contains(rec.Body.String(), "Helm values") {
		t.Fatalf("refusal did not explain itself: %s", rec.Body.String())
	}
	denied := specEvents(t, mem, auditActionSASpecSubmit)
	if len(denied) == 0 || denied[len(denied)-1].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("the off-menu refusal was not audited: %+v", denied)
	}
}

// A stock install reports no menu at all, and the builder shows nothing.
func TestEmptyMenuIsTheDefault(t *testing.T) {
	s, _, _, _ := specServer(t)
	rec := call(t, s, s.listRunIdentityTemplates, "GET", "/api/run-identity-templates", nil, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("listRunIdentityTemplates = %d", rec.Code)
	}
	var menus []connectorMenuView
	if err := json.Unmarshal(rec.Body.Bytes(), &menus); err != nil {
		t.Fatalf("decode menus: %v", err)
	}
	for _, m := range menus {
		if len(m.Templates) != 0 {
			t.Fatalf("connector %s offers %d templates on a stock install, want none", m.ConnectorID, len(m.Templates))
		}
	}
}

// A spec cannot name another team's scope, or a person who is not on the team.
func TestSpecCannotReachOutsideTheTeam(t *testing.T) {
	s, mem, _, scopeID := specServer(t)
	other, err := mem.EnsureDispatchScope(store.DispatchScope{OwnerID: "other", ConnectorID: "c", Namespace: "prod"})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	rec := call(t, s, s.createSASpec, "POST", "/api/sa-specs", map[string]any{
		"name": "sneaky", "templateId": "read-configmaps", "userId": "bob", "scopeIds": []string{other.ID},
	}, "alice")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("naming another team's scope = %d, want 400", rec.Code)
	}

	rec = call(t, s, s.createSASpec, "POST", "/api/sa-specs", map[string]any{
		"name": "sneaky", "templateId": "read-configmaps", "userId": "mallory", "scopeIds": []string{scopeID},
	}, "alice")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("naming a non-member = %d, want 404", rec.Code)
	}
}

// A spec belonging to another team reads as absent, so its id cannot be probed.
func TestOtherTeamsSpecIsNotFound(t *testing.T) {
	s, mem, _, _ := specServer(t)
	theirs, err := mem.CreateSASpec(store.SASpec{OwnerID: "other", Name: "theirs", TemplateID: "x"})
	if err != nil {
		t.Fatalf("CreateSASpec: %v", err)
	}
	rec := call(t, s, s.getSASpec, "GET", "/api/sa-specs/"+theirs.ID, nil, "alice")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("reading another team's spec = %d, want 404", rec.Code)
	}
}

// The approver relation is granted by an explicit tuple as well as by the admin role.
func TestExplicitApproverGrant(t *testing.T) {
	s, _, as, scopeID := specServer(t)
	sp := draft(t, s, scopeID, "prod-reader")
	_ = call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "alice")

	ctx := context.Background()
	if err := s.Authz.Grant(ctx, authz.Object{Type: saSpecObjectType, ID: sp.ID}, authz.RelationApprover, authz.Subject{UserID: "bob"}); err != nil {
		t.Fatalf("Grant approver: %v", err)
	}
	_ = as
	rec := call(t, s, s.approveSASpec, "POST", "/api/sa-specs/"+sp.ID+"/approve", nil, "bob")
	if rec.Code != http.StatusOK {
		t.Fatalf("bob with an explicit approver grant = %d, body %s", rec.Code, rec.Body.String())
	}
}

// The team switch is admin-only and audited.
func TestApprovalSwitchIsAdminOnly(t *testing.T) {
	s, mem, _, _ := specServer(t)
	if rec := call(t, s, s.setSAApproval, "PUT", "/api/sa-approval", map[string]bool{"autoApprove": true}, "bob"); rec.Code != http.StatusForbidden {
		t.Fatalf("bob flipping the switch = %d, want 403", rec.Code)
	}
	if rec := call(t, s, s.setSAApproval, "PUT", "/api/sa-approval", map[string]bool{"autoApprove": true}, "alice"); rec.Code != http.StatusOK {
		t.Fatalf("alice flipping the switch = %d", rec.Code)
	}
	if got := specEvents(t, mem, auditActionSASpecMode); len(got) != 1 {
		t.Fatalf("recorded %d saspec.mode events, want 1", len(got))
	}
}

// A half-filled spec cannot be submitted; each missing piece says which one.
func TestIncompleteSpecCannotBeSubmitted(t *testing.T) {
	s, _, _, _ := specServer(t)
	rec := call(t, s, s.createSASpec, "POST", "/api/sa-specs", map[string]any{"name": "bare"}, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("createSASpec = %d, body %s", rec.Code, rec.Body.String())
	}
	var sp saSpecView
	_ = json.Unmarshal(rec.Body.Bytes(), &sp)

	rec = call(t, s, s.submitSASpec, "POST", "/api/sa-specs/"+sp.ID+"/submit", nil, "alice")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("submitting a bare draft = %d, want 400", rec.Code)
	}
}
