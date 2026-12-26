// A whole-connector dispatch grant, through the routes a user actually has. These
// drive the scope pane's own routes through the mux, and one of them pins where the
// grant must not come from: the share flow's gate is object:write, which every editor
// holds, and no coarse role may reach dispatcher.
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

// scopeSession issues a session for one of scopeServer's users, pinned to acme.
func scopeSession(t *testing.T, s *Server, as *auth.MemoryStore, userID string) string {
	t.Helper()
	u, err := as.UserByID(context.Background(), userID)
	if err != nil {
		t.Fatalf("UserByID %s: %v", userID, err)
	}
	return pinnedSession(t, s, as, u)
}

// grantWholeConnector posts the blank-namespace grant through the mounted route.
func grantWholeConnector(t *testing.T, s *Server, session, connID, granteeID string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"connectorId":"` + connID + `","argoInstanceId":"","namespace":"","userId":"` + granteeID + `"}`
	return throughTheMount(s, httptest.NewRequest(http.MethodPost, "/api/dispatch-scopes/grants", strings.NewReader(body)), session)
}

// scopeGrantEvents returns the scope.grant rows recorded so far.
func scopeGrantEvents(t *testing.T, mem *store.Memory, action string) []store.AuditEvent {
	t.Helper()
	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 100})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	out := []store.AuditEvent{}
	for _, e := range events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

// A whole-connector grant: one connector, no namespace named, and the holder
// reaches namespaces nobody ever enumerated. Driven through the mount, because who
// may write it is decided by the wrapper and not by the handler.
func TestWholeConnectorGrantThroughTheMountedRoute(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)

	// bob is a plain editor, so the pane's member:manage gate has to refuse him.
	if w := grantWholeConnector(t, s, scopeSession(t, s, as, "bob"), connID, "bob"); w.Code != http.StatusForbidden {
		t.Fatalf("an editor granting himself the connector: status %d, want 403: %s", w.Code, w.Body.String())
	}

	w := grantWholeConnector(t, s, scopeSession(t, s, as, "alice"), connID, "bob")
	if w.Code != http.StatusOK {
		t.Fatalf("an admin granting the connector: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var sc dispatchScopeView
	if err := json.Unmarshal(w.Body.Bytes(), &sc); err != nil {
		t.Fatalf("decode scope: %v", err)
	}
	if sc.Namespace != "" || sc.ConnectorID != connID {
		t.Fatalf("scope = %+v, want the whole connector", sc)
	}
	enforce(t, as)

	// No row named either namespace before the grant, which is the case the pane could not reach.
	for _, nsName := range []string{"prod", "anything-else"} {
		if _, err := s.dispatchRun("acme", wfID, connID, nsName, "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); err != nil {
			t.Fatalf("the connector grantee was refused %s: %v", nsName, err)
		}
	}
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil); err == nil {
		t.Fatal("an admin holding no dispatch grant was allowed through")
	}

	// The trail has to name the connector; a row saying "namespace" would be a different grant.
	events := scopeGrantEvents(t, mem, auditActionScopeGrant)
	if len(events) != 1 {
		t.Fatalf("recorded %d scope.grant rows, want 1", len(events))
	}
	if events[0].ObjectType != "connector" || events[0].ObjectID != connID {
		t.Fatalf("audit object = %s/%s, want connector/%s", events[0].ObjectType, events[0].ObjectID, connID)
	}
	if events[0].ActorUserID != "alice" {
		t.Fatalf("audit actor = %q, want alice", events[0].ActorUserID)
	}
	var details map[string]any
	if err := json.Unmarshal(events[0].Details, &details); err != nil {
		t.Fatalf("decode details: %v", err)
	}
	if details["relation"] != authz.RelationDispatcher || details["granteeUserId"] != "bob" {
		t.Fatalf("audit details = %v, want dispatcher for bob", details)
	}
	// A click through the mux is a session, and the trail says so.
	if events[0].ActorCredential != "session" {
		t.Fatalf("actor credential = %q, want session", events[0].ActorCredential)
	}
}

// The grant is listed where it was made and comes back off the same row.
func TestWholeConnectorGrantListsAndRevokes(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	session := scopeSession(t, s, as, "alice")
	if w := grantWholeConnector(t, s, session, connID, "bob"); w.Code != http.StatusOK {
		t.Fatalf("grant: status %d: %s", w.Code, w.Body.String())
	}

	w := throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/dispatch-scopes", nil), session)
	if w.Code != http.StatusOK {
		t.Fatalf("listDispatchScopes: status %d: %s", w.Code, w.Body.String())
	}
	var listed []struct {
		dispatchScopeView
		Grants []grantView `json:"grants"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed) != 1 || len(listed[0].Grants) != 1 || listed[0].Grants[0].UserID != "bob" {
		t.Fatalf("listed %+v, want the connector row carrying bob", listed)
	}

	del := "/api/dispatch-scopes/" + listed[0].ID + "/grants/bob"
	if w := throughTheMount(s, httptest.NewRequest(http.MethodDelete, del, nil), session); w.Code != http.StatusNoContent {
		t.Fatalf("revoke: status %d: %s", w.Code, w.Body.String())
	}
	enforce(t, as)
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); err == nil {
		t.Fatal("a revoked connector grantee still dispatched")
	}
	events := scopeGrantEvents(t, mem, auditActionScopeRevoke)
	if len(events) != 1 || events[0].ObjectType != "connector" {
		t.Fatalf("revoke trail = %+v, want one row naming the connector", events)
	}
}

// A blank namespace under one Argo instance is narrower than the connector object
// can say, so it is refused rather than silently widened to the whole connector.
func TestWholeConnectorGrantRefusesAnInstance(t *testing.T) {
	s, _, as, connID, _ := scopeServer(t)
	body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"","userId":"bob"}`
	w := throughTheMount(s, httptest.NewRequest(http.MethodPost, "/api/dispatch-scopes/grants", strings.NewReader(body)),
		scopeSession(t, s, as, "alice"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", w.Code, w.Body.String())
	}
}

// Why dispatcher is not in grantableRelations. The share routes gate on
// object:write, which an editor holds, and dispatcher is the one relation the
// model keeps out of every coarse role. Sharing a connector must
// therefore never be able to spell it.
func TestConnectorShareCannotHandOutDispatch(t *testing.T) {
	s, _, as, connID, _ := scopeServer(t)
	session := scopeSession(t, s, as, "alice")
	post := func(relation string) *httptest.ResponseRecorder {
		body := `{"userId":"bob","relation":"` + relation + `"}`
		return throughTheMount(s, httptest.NewRequest(http.MethodPost,
			"/api/connector/"+connID+"/grants", strings.NewReader(body)), session)
	}
	// The gate is real and an admin clears it. An editor does not, since Can edit on a cluster includes delete.
	if w := post("viewer"); w.Code != http.StatusOK {
		t.Fatalf("an admin sharing a connector as viewer: status %d, want 200: %s", w.Code, w.Body.String())
	}
	if w := post(authz.RelationDispatcher); w.Code != http.StatusBadRequest {
		t.Fatalf("an admin sharing a connector as dispatcher: status %d, want 400: %s", w.Code, w.Body.String())
	}
	held, err := s.Authz.Can(context.Background(), authz.Subject{UserID: "bob"}, authz.ActionNamespaceDispatch,
		authz.Object{Type: "connector", ID: connID})
	if err != nil {
		t.Fatalf("Can: %v", err)
	}
	if held {
		t.Fatal("the share route wrote a dispatcher tuple")
	}
}

// The other consumer of the same relation. Adopted-run visibility asks the
// connector object and nothing else, so no number of namespace grants reaches it
// and the pane is the way in.
func TestWholeConnectorGrantOpensAdoptedRuns(t *testing.T) {
	s, mem, as, connID, _ := scopeServer(t)
	if _, err := mem.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: "acme", ConnectorID: connID,
		ArgoUID: "uid-1", SetArgoUID: "uid-1", Phase: "RUNNING", Adopt: true,
	}); err != nil {
		t.Fatalf("adopt: %v", err)
	}

	seen := func() []runSummary {
		t.Helper()
		w := httptest.NewRecorder()
		s.listAdoptedRuns(w, reqAsTeam(http.MethodGet, "", "bob", "acme"))
		if w.Code != http.StatusOK {
			t.Fatalf("listAdoptedRuns: status %d: %s", w.Code, w.Body.String())
		}
		var out []runSummary
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode adopted runs: %v", err)
		}
		return out
	}

	if got := seen(); len(got) != 0 {
		t.Fatalf("an editor with no dispatch grant read %d adopted runs", len(got))
	}
	if w := grantWholeConnector(t, s, scopeSession(t, s, as, "alice"), connID, "bob"); w.Code != http.StatusOK {
		t.Fatalf("grant: status %d: %s", w.Code, w.Body.String())
	}
	if got := seen(); len(got) != 1 {
		t.Fatalf("the connector grantee read %d adopted runs, want 1", len(got))
	}
}

// A schedule saved against a connector grant has to keep firing, and the fire has
// no actor to ask, so the save leaves a row for it to present.
func TestTriggerSavedUnderAConnectorGrantFires(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	if w := grantWholeConnector(t, s, scopeSession(t, s, as, "alice"), connID, "bob"); w.Code != http.StatusOK {
		t.Fatalf("grant: status %d: %s", w.Code, w.Body.String())
	}
	enforce(t, as)

	w := httptest.NewRecorder()
	s.createTrigger(w, reqAsTeam(http.MethodPost, `{"workflowId":"`+wfID+`","connectorId":"`+connID+
		`","namespace":"prod","argoInstanceId":"inst-1","type":"cron","cronSpec":"* * * * *","enabled":true}`, "bob", "acme"))
	if w.Code != http.StatusOK {
		t.Fatalf("createTrigger under a connector grant: status %d: %s", w.Code, w.Body.String())
	}
	var trig struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &trig); err != nil {
		t.Fatalf("decode trigger: %v", err)
	}
	saved, err := mem.GetTrigger(trig.ID, "acme")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if saved.DispatchScopeID == "" {
		t.Fatal("the saved trigger carries no scope id, so its next fire has nothing to present")
	}
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", trig.ID, "cron", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("the schedule was refused while its connector grant stood: %v", err)
	}
}
