// Dispatch scoping end to end, through dispatchRun rather than a handler, because
// that is where cron fires and webhooks arrive too. The first test matters most: a
// team nobody configured dispatches exactly as it did before scoping existed.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// scopeServer wires an authed, teams-on server with RBAC, the scope store and a
// live audit trail. acme has alice (admin) and bob (editor), plus one enrolled
// connector and one workflow.
func scopeServer(t *testing.T) (*Server, *store.Memory, *auth.MemoryStore, string, string) {
	t.Helper()
	ctx := context.Background()
	as := auth.NewMemoryStore()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	for user, role := range map[string]authz.Role{"alice": auth.RoleAdmin, "bob": auth.RoleEditor} {
		if err := as.CreateUser(ctx, auth.User{ID: user, Email: user + "@test"}); err != nil {
			t.Fatalf("CreateUser %s: %v", user, err)
		}
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: user, Role: role}); err != nil {
			t.Fatalf("AddMember %s: %v", user, err)
		}
	}

	mem := store.NewMemory()
	s := &Server{
		Store:          mem,
		Templates:      mem,
		Audit:          mem,
		Connectors:     mem,
		Runs:           mem,
		Triggers:       mem,
		DispatchScopes: mem,
		Dispatcher:     NewDispatcher(),
		Auth:           &Auth{Sessions: auth.NewSessions(as, 0), Store: as},
		TeamsEnabled:   true,
		Authz:          BuildEmbeddedChecker(as, true, nil),
	}

	connID, _ := enrolledOwnedConnector(t, mem, "acme")
	wfID, err := mem.Create([]byte(`{"workflowId":"wf","name":"wf","kind":"Workflow","nodes":[],"edges":[]}`), "wf", "", "acme")
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	return s, mem, as, connID, wfID
}

// enforce flips acme's switch on.
func enforce(t *testing.T, as *auth.MemoryStore) {
	t.Helper()
	if err := as.SetDispatchScoping(context.Background(), "acme", auth.DispatchScopingEnforce); err != nil {
		t.Fatalf("SetDispatchScoping: %v", err)
	}
}

// deniedEvents returns the namespace.dispatch refusals recorded so far.
func deniedEvents(t *testing.T, mem *store.Memory) []store.AuditEvent {
	t.Helper()
	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 100})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	out := []store.AuditEvent{}
	for _, e := range events {
		if e.Action == "namespace.dispatch" && e.Outcome == store.AuditOutcomeDenied {
			out = append(out, e)
		}
	}
	return out
}

// The migration test. A team with no scoping switch, scope rows or grants dispatches
// exactly as it always did, under RBAC.
func TestUnscopedTeamDispatchesUnchanged(t *testing.T) {
	s, mem, _, connID, wfID := scopeServer(t)

	for _, tc := range []struct{ name, actor, trigger string }{
		{"a person clicking run", "alice", ""},
		{"a cron fire, nobody logged in", "", "trig-1"},
		{"a webhook with neither", "", ""},
	} {
		runID, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", tc.trigger, "manual", tc.actor, nil, nil, nil, false, nil)
		if err != nil {
			t.Fatalf("%s: dispatchRun refused an unscoped team: %v", tc.name, err)
		}
		if runID == "" {
			t.Fatalf("%s: dispatchRun returned no run id", tc.name)
		}
	}
	if got := deniedEvents(t, mem); len(got) != 0 {
		t.Fatalf("an unconfigured team recorded %d dispatch refusals, want 0", len(got))
	}
	if scopes, _ := mem.ListDispatchScopes("acme"); len(scopes) != 0 {
		t.Fatalf("dispatching created %d scope rows, want 0: rows appear on grant, not on run", len(scopes))
	}
}

// Under enforce, a target nobody has ever granted on is refused, and the refusal is in the trail.
func TestEnforceRefusesUngrantedTarget(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	enforce(t, as)

	_, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil)
	if err == nil {
		t.Fatal("dispatchRun allowed an ungranted namespace under enforce")
	}
	if !errors.Is(err, errDispatchDenied) {
		t.Fatalf("dispatchRun error = %v, want the dispatch refusal", err)
	}

	events := deniedEvents(t, mem)
	if len(events) != 1 {
		t.Fatalf("recorded %d dispatch refusals, want 1: every refusal is logged", len(events))
	}
	var details map[string]any
	if err := json.Unmarshal(events[0].Details, &details); err != nil {
		t.Fatalf("decode audit details: %v", err)
	}
	if details["reason"] != "no_dispatch_scope" || details["namespace"] != "prod" {
		t.Fatalf("audit details = %v, want reason=no_dispatch_scope namespace=prod", details)
	}
	if events[0].ActorUserID != "alice" {
		t.Fatalf("audit actor = %q, want alice", events[0].ActorUserID)
	}
}

// A team admin who holds no dispatch grant is refused, and a granted group member is not.
func TestEnforceHonoursGroupGrant(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	ctx := context.Background()
	if err := as.CreateGroup(ctx, auth.Group{ID: "release", TeamID: "acme", Name: "release", Source: auth.GroupSourceManual}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := as.AddGroupMember(ctx, auth.GroupMember{GroupID: "release", UserID: "bob"}); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	sc, err := mem.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "prod"})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	if err := s.Authz.Grant(ctx, authz.Object{Type: "namespace", ID: sc.ID}, authz.RelationDispatcher, authz.Subject{GroupID: "release"}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	enforce(t, as)

	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("bob is in the granted group but was refused: %v", err)
	}
	// alice administers the team and is in no group.
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil); err == nil {
		t.Fatal("a team admin with no dispatch grant was allowed through")
	}
}

// A grant on the connector covers every namespace it serves, without a row per namespace.
func TestConnectorGrantCoversItsNamespaces(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	ctx := context.Background()
	for _, nsName := range []string{"prod", "staging"} {
		if _, err := mem.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: nsName}); err != nil {
			t.Fatalf("EnsureDispatchScope %s: %v", nsName, err)
		}
	}
	if err := s.Authz.Grant(ctx, authz.Object{Type: "connector", ID: connID}, authz.RelationDispatcher, authz.Subject{UserID: "bob"}); err != nil {
		t.Fatalf("Grant on connector: %v", err)
	}
	enforce(t, as)

	for _, nsName := range []string{"prod", "staging"} {
		if _, err := s.dispatchRun("acme", wfID, connID, nsName, "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); err != nil {
			t.Fatalf("connector-wide grant did not cover %s: %v", nsName, err)
		}
	}
	// "every namespace it serves" includes the ones nobody has enumerated, or the words mean the enumeration.
	if _, err := s.dispatchRun("acme", wfID, connID, "secret", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("connector-wide grant did not cover a namespace with no scope row: %v", err)
	}
	// alice administers the team and holds no dispatch grant, so nothing widened for her.
	if _, err := s.dispatchRun("acme", wfID, connID, "secret", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil); err == nil {
		t.Fatal("a team admin with no dispatch grant reached a namespace nobody enumerated")
	}
}

// A trigger fires with nobody logged in, so it presents the scope id it was saved with.
func TestTriggerCarriesItsOwnAuthorization(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	sc, err := mem.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "prod"})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	// The question here is which id a trigger carries, so the target needs a standing grant to carry.
	if err := s.Authz.Grant(context.Background(), authz.Object{Type: "namespace", ID: sc.ID},
		authz.RelationDispatcher, authz.Subject{UserID: "bob"}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	mk := func(id, scopeID string) string {
		tid, err := mem.CreateTrigger(store.Trigger{
			ID: id, OwnerID: "acme", WorkflowID: wfID, ConnectorID: connID,
			Namespace: "prod", ArgoInstanceID: "inst-1", Type: store.TriggerTypeCron,
			Enabled: true, CronSpec: "* * * * *", DispatchScopeID: scopeID,
		})
		if err != nil {
			t.Fatalf("CreateTrigger %s: %v", id, err)
		}
		return tid
	}
	authorized := mk("t-ok", sc.ID)
	stale := mk("t-stale", "some-other-scope")
	unscoped := mk("t-none", "")
	enforce(t, as)

	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", authorized, "cron", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("a trigger holding the target's scope was refused: %v", err)
	}
	for name, tid := range map[string]string{"a stale scope id": stale, "no scope id at all": unscoped} {
		if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", tid, "cron", "", nil, nil, nil, false, nil); err == nil {
			t.Errorf("a trigger with %s was allowed to fire", name)
		}
	}
	if got := deniedEvents(t, mem); len(got) != 2 {
		t.Fatalf("recorded %d refusals, want 2 (one per refused trigger)", len(got))
	}
}

// Granting through the handler creates the scope row, and revoking closes the door again.
func TestGrantHandlerCreatesScopeAndRevokeCloses(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"prod","userId":"bob"}`
	w := httptest.NewRecorder()
	s.grantDispatchScope(w, reqAsTeam(http.MethodPost, body, "alice", "acme"))
	if w.Code != http.StatusOK {
		t.Fatalf("grantDispatchScope: status %d: %s", w.Code, w.Body.String())
	}
	var sc dispatchScopeView
	if err := json.Unmarshal(w.Body.Bytes(), &sc); err != nil {
		t.Fatalf("decode scope: %v", err)
	}
	enforce(t, as)
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("the granted user was refused: %v", err)
	}

	// bob is a plain editor, so he must not be able to widen his own dispatch rights.
	w = httptest.NewRecorder()
	s.grantDispatchScope(w, reqAsTeam(http.MethodPost, body, "bob", "acme"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("an editor granting himself dispatch: status %d, want 403", w.Code)
	}

	r := reqAsTeam(http.MethodDelete, "", "alice", "acme")
	r.SetPathValue("scopeId", sc.ID)
	r.SetPathValue("userId", "bob")
	w = httptest.NewRecorder()
	s.revokeDispatchScope(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revokeDispatchScope: status %d: %s", w.Code, w.Body.String())
	}
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); err == nil {
		t.Fatal("a revoked user still dispatched")
	}
	// The scope row survives the revoke, so the target keeps the id anything else references.
	if _, err := mem.GetDispatchScope(sc.ID, "acme"); err != nil {
		t.Fatalf("revoking a grant deleted the scope row: %v", err)
	}
}

// Scope paths against grant paths is TestHandlerBuildsUnderProductionConfig's question.

// The scope id outlives the grant, so a schedule saved under a grant must stop
// when that grant goes, and start again when another one reaches the same target.
func TestRevokedGrantStopsTheTriggerItLeftBehind(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	grant := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"prod","userId":"bob"}`
	w := httptest.NewRecorder()
	s.grantDispatchScope(w, reqAsTeam(http.MethodPost, grant, "alice", "acme"))
	if w.Code != http.StatusOK {
		t.Fatalf("grantDispatchScope: status %d: %s", w.Code, w.Body.String())
	}
	var sc dispatchScopeView
	if err := json.Unmarshal(w.Body.Bytes(), &sc); err != nil {
		t.Fatalf("decode scope: %v", err)
	}
	enforce(t, as)

	w = httptest.NewRecorder()
	s.createTrigger(w, reqAsTeam(http.MethodPost, `{"workflowId":"`+wfID+`","connectorId":"`+connID+
		`","namespace":"prod","argoInstanceId":"inst-1","type":"cron","cronSpec":"* * * * *","enabled":true}`, "bob", "acme"))
	if w.Code != http.StatusOK {
		t.Fatalf("createTrigger as the granted user: status %d: %s", w.Code, w.Body.String())
	}
	var trig struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &trig); err != nil {
		t.Fatalf("decode trigger: %v", err)
	}
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", trig.ID, "cron", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("the schedule was refused while its grant stood: %v", err)
	}

	r := reqAsTeam(http.MethodDelete, "", "alice", "acme")
	r.SetPathValue("scopeId", sc.ID)
	r.SetPathValue("userId", "bob")
	w = httptest.NewRecorder()
	s.revokeDispatchScope(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revokeDispatchScope: status %d: %s", w.Code, w.Body.String())
	}

	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", trig.ID, "cron", "", nil, nil, nil, false, nil); err == nil {
		t.Fatal("the schedule kept firing after the grant behind it was revoked")
	}
	events := deniedEvents(t, mem)
	if len(events) != 1 {
		t.Fatalf("recorded %d dispatch refusals, want 1", len(events))
	}
	var details map[string]any
	if err := json.Unmarshal(events[0].Details, &details); err != nil {
		t.Fatalf("decode audit details: %v", err)
	}
	// A stale id and a dead grant are different faults, and the trail has to say which.
	if details["reason"] != "trigger_scope_revoked" {
		t.Fatalf("refusal reason = %v, want trigger_scope_revoked", details["reason"])
	}
	if _, err := mem.GetDispatchScope(sc.ID, "acme"); err != nil {
		t.Fatalf("the scope row did not survive the revoke: %v", err)
	}

	// A grant on the connector covers every namespace it serves, so the same schedule is live again.
	if err := s.Authz.Grant(context.Background(), authz.Object{Type: "connector", ID: connID},
		authz.RelationDispatcher, authz.Subject{UserID: "bob"}); err != nil {
		t.Fatalf("Grant on connector: %v", err)
	}
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", trig.ID, "cron", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("a connector-wide grant did not carry the schedule: %v", err)
	}
}

// Saving a trigger under enforce stamps the scope, and refuses outright when the saver holds none.
func TestTriggerSaveStampsScope(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	ctx := context.Background()
	sc, err := mem.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "prod"})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	if err := s.Authz.Grant(ctx, authz.Object{Type: "namespace", ID: sc.ID}, authz.RelationDispatcher, authz.Subject{UserID: "alice"}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	enforce(t, as)

	create := func(uid, nsName string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"` + nsName +
			`","argoInstanceId":"inst-1","type":"cron","cronSpec":"* * * * *","enabled":true}`
		s.createTrigger(w, reqAsTeam(http.MethodPost, body, uid, "acme"))
		return w
	}

	w := create("alice", "prod")
	if w.Code != http.StatusOK {
		t.Fatalf("createTrigger as a granted user: status %d: %s", w.Code, w.Body.String())
	}
	var got struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode trigger: %v", err)
	}
	saved, err := mem.GetTrigger(got.ID, "acme")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if saved.DispatchScopeID != sc.ID {
		t.Fatalf("saved trigger scope = %q, want %q", saved.DispatchScopeID, sc.ID)
	}

	if w := create("alice", "secret"); w.Code != http.StatusForbidden {
		t.Fatalf("createTrigger into an ungranted namespace: status %d, want 403", w.Code)
	}
}

// A deployment that never wired the seam answers 404, pinned at the source the
// settings modal reads it from. The UI words that status, so a change to it
// would be a silent copy regression.
func TestScopeAdminAnswers404ForSeam(t *testing.T) {
	off, _, _, _, _ := scopeServer(t)
	off.DispatchScopes = nil
	rec := httptest.NewRecorder()
	off.listDispatchScopes(rec, reqAsTeam("GET", "", "alice", "acme"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("listDispatchScopes with the seam unmounted = %d, want 404", rec.Code)
	}
}

// The reason TeamSettingsModal must not ask for this unless the caller manages the
// ACTIVE team. scopeAdmin gates on member:manage against the team ownerID resolves
// to, which is the session's pin, so an editor there is refused however they got to
// the pane. Relax this and the client guard beside it stops making sense.
func TestListDispatchScopesRefusesAnEditorOfTheActiveTeam(t *testing.T) {
	s, _, _, _, _ := scopeServer(t)
	rec := httptest.NewRecorder()
	s.listDispatchScopes(rec, reqAsTeam("GET", "", "bob", "acme"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("listDispatchScopes as an editor of the active team = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

// A typo in a namespace left a scope row nothing could remove. It can go once
// nobody holds a grant on it; while somebody does, or for an editor, it stays.
func TestDeleteDispatchScopeOnlyOnceNobodyCanRunThere(t *testing.T) {
	s, mem, _, connID, _ := scopeServer(t)
	body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"prdo","userId":"bob"}`
	w := httptest.NewRecorder()
	s.grantDispatchScope(w, reqAsTeam(http.MethodPost, body, "alice", "acme"))
	var sc dispatchScopeView
	if err := json.Unmarshal(w.Body.Bytes(), &sc); err != nil || w.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", w.Code, w.Body)
	}
	del := func(as string) int {
		t.Helper()
		r := reqAsTeam(http.MethodDelete, "", as, "acme")
		r.SetPathValue("scopeId", sc.ID)
		w := httptest.NewRecorder()
		s.deleteDispatchScope(w, r)
		return w.Code
	}

	if code := del("alice"); code != http.StatusConflict {
		t.Fatalf("delete with bob still granted: %d, want 409", code)
	}
	r := reqAsTeam(http.MethodDelete, "", "alice", "acme")
	r.SetPathValue("scopeId", sc.ID)
	r.SetPathValue("userId", "bob")
	s.revokeDispatchScope(httptest.NewRecorder(), r)

	if code := del("bob"); code != http.StatusForbidden {
		t.Fatalf("an editor deleting a scope: %d, want 403", code)
	}
	if code := del("alice"); code != http.StatusNoContent {
		t.Fatalf("delete with no grants: %d, want 204", code)
	}
	if _, err := mem.GetDispatchScope(sc.ID, "acme"); err == nil {
		t.Fatal("the scope row is still there")
	}
	if code := del("alice"); code != http.StatusNotFound {
		t.Fatalf("deleting it twice: %d, want 404", code)
	}
}
