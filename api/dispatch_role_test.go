// A dispatch grant to a team role, through the handlers, dispatchRun and the token API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
	"github.com/openfga/go-sdk/client"
)

// addTeammate puts one more person on acme.
func addTeammate(t *testing.T, as *auth.MemoryStore, user string, role authz.Role) {
	t.Helper()
	ctx := context.Background()
	if err := as.CreateUser(ctx, auth.User{ID: user, Email: user + "@test"}); err != nil {
		t.Fatalf("CreateUser %s: %v", user, err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: user, Role: role}); err != nil {
		t.Fatalf("AddMember %s: %v", user, err)
	}
}

// grantRole posts a role grant as actor. An empty namespace grants the whole cluster.
func grantRole(t *testing.T, s *Server, actor, connID, namespace, role string) (dispatchScopeView, *httptest.ResponseRecorder) {
	t.Helper()
	instance := ""
	if namespace != "" {
		instance = "inst-1"
	}
	w := httptest.NewRecorder()
	s.grantDispatchScope(w, reqAsTeam(http.MethodPost, fmt.Sprintf(
		`{"connectorId":%q,"argoInstanceId":%q,"namespace":%q,"role":%q}`, connID, instance, namespace, role), actor, "acme"))
	var sc dispatchScopeView
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &sc); err != nil {
			t.Fatalf("decode scope: %v", err)
		}
	}
	return sc, w
}

func mustGrantRole(t *testing.T, s *Server, connID, namespace, role string) dispatchScopeView {
	t.Helper()
	sc, w := grantRole(t, s, "alice", connID, namespace, role)
	if w.Code != http.StatusOK {
		t.Fatalf("grant %s: status %d: %s", role, w.Code, w.Body)
	}
	return sc
}

func revokeRole(t *testing.T, s *Server, actor, scopeID, role string) *httptest.ResponseRecorder {
	t.Helper()
	r := reqAsTeam(http.MethodDelete, "", actor, "acme")
	r.SetPathValue("scopeId", scopeID)
	r.SetPathValue("role", role)
	w := httptest.NewRecorder()
	s.revokeDispatchScope(w, r)
	return w
}

// Only the roles the grant covers get a run through, on a namespace and on a cluster.
func TestDispatchRoleDecidesWhoRuns(t *testing.T) {
	for _, namespace := range []string{"prod", ""} {
		for role, want := range map[string]map[string]bool{
			"editor": {"val": false, "bob": true, "alice": true, "olga": true},
			"admin":  {"val": false, "bob": false, "alice": true, "olga": true},
			"owner":  {"val": false, "bob": false, "alice": false, "olga": true},
		} {
			t.Run(role+" on namespace "+namespace, func(t *testing.T) {
				s, _, as, connID, wfID := scopeServer(t)
				addTeammate(t, as, "val", auth.RoleViewer)
				addTeammate(t, as, "olga", auth.RoleOwner)
				mustGrantRole(t, s, connID, namespace, role)
				enforce(t, as)
				for user, allowed := range want {
					_, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", user, nil, nil, nil, false, nil)
					if (err == nil) != allowed {
						t.Errorf("%s: dispatchRun = %v, want allowed = %v", user, err, allowed)
					}
				}
				_, err := s.dispatchRun("acme", wfID, connID, "elsewhere", "inst-1", "", "manual", "olga", nil, nil, nil, false, nil)
				if (err == nil) != (namespace == "") {
					t.Errorf("a namespace the grant does not name: dispatchRun = %v", err)
				}
			})
		}
	}
}

// Nobody touches the grant: moving a person between roles is what opens and shuts it.
func TestDispatchRoleFollowsTheMembersRole(t *testing.T) {
	s, _, as, connID, wfID := scopeServer(t)
	mustGrantRole(t, s, connID, "prod", "editor")
	enforce(t, as)
	run := func() error {
		_, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil)
		return err
	}
	if err := run(); err != nil {
		t.Fatalf("an editor was refused: %v", err)
	}
	if err := as.UpdateMemberRole(context.Background(), "acme", "bob", auth.RoleViewer); err != nil {
		t.Fatalf("UpdateMemberRole: %v", err)
	}
	if err := run(); !errors.Is(err, errDispatchDenied) {
		t.Fatalf("after bob became a viewer dispatchRun = %v, want the dispatch refusal", err)
	}
	if err := as.UpdateMemberRole(context.Background(), "acme", "bob", auth.RoleAdmin); err != nil {
		t.Fatalf("UpdateMemberRole: %v", err)
	}
	if err := run(); err != nil {
		t.Fatalf("after bob became an admin: %v", err)
	}
	if err := as.RemoveMember(context.Background(), "acme", "bob"); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	if err := run(); !errors.Is(err, errDispatchDenied) {
		t.Fatalf("after bob left the team dispatchRun = %v, want the dispatch refusal", err)
	}
}

// A team's token acts as an admin of its team, so it is covered like one.
func TestDispatchRoleCoversATeamTokenLikeAnAdmin(t *testing.T) {
	for role, allowed := range map[string]bool{"editor": true, "admin": true, "owner": false} {
		s, _, as, connID, wfID := scopeServer(t)
		tokenID, err := as.CreateAPIToken(context.Background(), auth.APIToken{Kind: auth.APITokenKindTeam, CreatedBy: "alice", TeamID: "acme", Name: "ci", TokenHash: "h1"})
		if err != nil {
			t.Fatalf("CreateAPIToken: %v", err)
		}
		mustGrantRole(t, s, connID, "prod", role)
		enforce(t, as)
		_, err = s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", auth.TokenPrincipal(tokenID), nil, nil, nil, false, nil)
		if (err == nil) != allowed {
			t.Errorf("a grant to %s: the team token's dispatchRun = %v, want allowed = %v", role, err, allowed)
		}
	}
}

// The grant is made on the caller's own team whatever the request says, and the owner of
// another team gets nothing from it.
func TestDispatchRoleStaysInItsTeam(t *testing.T) {
	s, _, as, connID, wfID := scopeServer(t)
	ctx := context.Background()
	if err := as.CreateTeam(ctx, auth.Team{ID: "other"}); err != nil {
		t.Fatal(err)
	}
	if err := as.CreateUser(ctx, auth.User{ID: "carol", Email: "carol@test"}); err != nil {
		t.Fatal(err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "other", UserID: "carol", Role: auth.RoleOwner}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.grantDispatchScope(w, reqAsTeam(http.MethodPost,
		`{"connectorId":"`+connID+`","argoInstanceId":"inst-1","namespace":"prod","role":"editor","teamId":"other"}`, "alice", "acme"))
	var sc dispatchScopeView
	if err := json.Unmarshal(w.Body.Bytes(), &sc); err != nil || w.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", w.Code, w.Body)
	}
	grants, err := s.Authz.GrantsFor(ctx, authz.Object{Type: "namespace", ID: sc.ID})
	if want := (authz.Grantee{TeamID: "acme", Role: auth.RoleEditor, Relation: authz.RelationDispatcher}); err != nil || len(grants) != 1 || grants[0] != want {
		t.Fatalf("stored grants = %+v, %v; want only %+v", grants, err, want)
	}
	enforce(t, as)
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "carol", nil, nil, nil, false, nil); !errors.Is(err, errDispatchDenied) {
		t.Fatalf("another team's owner: dispatchRun = %v, want the dispatch refusal", err)
	}

	// carol can neither grant on acme's cluster nor revoke acme's grant from her own team.
	w = httptest.NewRecorder()
	s.grantDispatchScope(w, reqAsTeam(http.MethodPost, `{"connectorId":"`+connID+`","argoInstanceId":"","namespace":"","role":"owner"}`, "carol", "other"))
	if w.Code != http.StatusNotFound {
		t.Errorf("another team's owner granting on this cluster: %d %s, want 404", w.Code, w.Body)
	}
	r := reqAsTeam(http.MethodDelete, "", "carol", "other")
	r.SetPathValue("scopeId", sc.ID)
	r.SetPathValue("role", "editor")
	w = httptest.NewRecorder()
	s.revokeDispatchScope(w, r)
	if w.Code != http.StatusNotFound {
		t.Errorf("another team's owner revoking: %d %s, want 404", w.Code, w.Body)
	}
}

// Anything but one subject, or a role that is not on offer, is a 400 that writes nothing.
func TestDispatchRoleRefusesABadSubject(t *testing.T) {
	s, mem, _, connID, _ := scopeServer(t)
	for _, tc := range []struct{ subject, want string }{
		{`"role":"viewer"`, errDispatchRole.Error()},
		{`"role":"superuser"`, errDispatchRole.Error()},
		{`"role":"Editor"`, errDispatchRole.Error()},
		{`"role":"editor","userId":"bob"`, errDispatchSubject.Error()},
		{`"role":"editor","groupId":"g"`, errDispatchSubject.Error()},
		{`"userId":"bob","groupId":"g"`, errDispatchSubject.Error()},
		{`"role":" "`, errDispatchSubject.Error()},
	} {
		w := httptest.NewRecorder()
		s.grantDispatchScope(w, reqAsTeam(http.MethodPost,
			`{"connectorId":"`+connID+`","argoInstanceId":"inst-1","namespace":"prod",`+tc.subject+`}`, "alice", "acme"))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want 400 %q", tc.subject, w.Code, w.Body, tc.want)
		}
	}
	if scopes, _ := mem.ListDispatchScopes("acme"); len(scopes) != 0 {
		t.Errorf("refused grants left %d scope rows", len(scopes))
	}
	if w := revokeRole(t, s, "alice", "any", "viewer"); w.Code != http.StatusBadRequest {
		t.Errorf("revoking a viewer grant: %d %s, want 400", w.Code, w.Body)
	}
}

// Who may grant has not moved: an editor covered by a role grant still cannot make or drop one.
func TestDispatchRoleGrantNeedsAnAdmin(t *testing.T) {
	s, _, _, connID, _ := scopeServer(t)
	sc := mustGrantRole(t, s, connID, "prod", "admin")
	if _, w := grantRole(t, s, "bob", connID, "prod", "editor"); w.Code != http.StatusForbidden {
		t.Errorf("an editor granting editors: %d %s, want 403", w.Code, w.Body)
	}
	if w := revokeRole(t, s, "bob", sc.ID, "admin"); w.Code != http.StatusForbidden {
		t.Errorf("an editor revoking: %d %s, want 403", w.Code, w.Body)
	}
}

// The list names the role, granting twice lists it once, a revoke takes it off, and both
// changes are in the audit trail by role with no person's or group's id.
func TestDispatchRoleIsListedAuditedAndRevoked(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	sc := mustGrantRole(t, s, connID, "prod", "editor")
	mustGrantRole(t, s, connID, "prod", "editor")
	enforce(t, as)

	list := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		s.listDispatchScopes(w, reqAsTeam(http.MethodGet, "", "alice", "acme"))
		if w.Code != http.StatusOK {
			t.Fatalf("list: %d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	if got := list(); !strings.Contains(got, `"grants":[{"role":"editor","relation":"dispatcher"}]`) {
		t.Fatalf("list = %s, want exactly one editor grant", got)
	}
	r := reqAsTeam(http.MethodDelete, "", "alice", "acme")
	r.SetPathValue("scopeId", sc.ID)
	w := httptest.NewRecorder()
	if s.deleteDispatchScope(w, r); w.Code != http.StatusConflict {
		t.Fatalf("deleting a target a role can run in: %d %s, want 409", w.Code, w.Body)
	}

	if w := revokeRole(t, s, "alice", sc.ID, "editor"); w.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if got := list(); strings.Contains(got, "editor") {
		t.Fatalf("list after the revoke = %s", got)
	}
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); !errors.Is(err, errDispatchDenied) {
		t.Fatalf("after the revoke dispatchRun = %v, want the dispatch refusal", err)
	}

	for action, want := range map[string]int{auditActionScopeGrant: 2, auditActionScopeRevoke: 1} {
		events := scopeGrantEvents(t, mem, action)
		if len(events) != want {
			t.Fatalf("%s: %d audit rows, want %d", action, len(events), want)
		}
		var details map[string]string
		if err := json.Unmarshal(events[0].Details, &details); err != nil {
			t.Fatal(err)
		}
		if details["granteeRole"] != "editor" || details["namespace"] != "prod" || details["relation"] != authz.RelationDispatcher {
			t.Errorf("%s details = %v", action, details)
		}
		for _, key := range []string{"granteeUserId", "granteeGroupId", "granteeEmail", "granteeGroupName"} {
			if v, ok := details[key]; ok {
				t.Errorf("%s details carry %s=%q for a role", action, key, v)
			}
		}
	}
}

// A saved trigger fires for as long as somebody holds the role grant behind it.
func TestDispatchRoleKeepsATriggerUntilRevoked(t *testing.T) {
	s, _, as, connID, wfID := scopeServer(t)
	sc := mustGrantRole(t, s, connID, "prod", "editor")
	enforce(t, as)
	w := httptest.NewRecorder()
	s.createTrigger(w, reqAsTeam(http.MethodPost, `{"workflowId":"`+wfID+`","connectorId":"`+connID+
		`","namespace":"prod","argoInstanceId":"inst-1","type":"cron","cronSpec":"* * * * *","enabled":true}`, "bob", "acme"))
	var trig struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &trig); err != nil || w.Code != http.StatusOK {
		t.Fatalf("createTrigger: %d %s", w.Code, w.Body)
	}
	fire := func() error {
		_, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", trig.ID, "cron", "", nil, nil, nil, false, nil)
		return err
	}
	if err := fire(); err != nil {
		t.Fatalf("the schedule was refused while its grant stood: %v", err)
	}
	if w := revokeRole(t, s, "alice", sc.ID, "editor"); w.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if err := fire(); !errors.Is(err, errDispatchDenied) {
		t.Fatalf("after the revoke the schedule = %v, want the dispatch refusal", err)
	}

	// acme has no owner, so nobody holds this one and nothing may run on it.
	mustGrantRole(t, s, connID, "prod", "owner")
	if err := fire(); !errors.Is(err, errDispatchDenied) {
		t.Fatalf("on a role grant nobody holds the schedule = %v, want the dispatch refusal", err)
	}
	addTeammate(t, as, "olga", auth.RoleOwner)
	if err := fire(); err != nil {
		t.Fatalf("once somebody holds the role the schedule = %v", err)
	}
}

// A role tuple naming another team holds nothing for a trigger either.
func TestDispatchRoleOfAnotherTeamKeepsNoTrigger(t *testing.T) {
	s, mem, _, connID, _ := scopeServer(t)
	sc, err := mem.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Authz.Grant(context.Background(), authz.Object{Type: "namespace", ID: sc.ID},
		authz.RelationDispatcher, authz.Subject{TeamID: "other", Role: auth.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	if live, err := s.scopeHasDispatcher(context.Background(), sc); live || err != nil {
		t.Fatalf("scopeHasDispatcher = %v, %v; want false", live, err)
	}
}

// The token API and the MCP tools take the same subject and store the same grant.
func TestDispatchRoleThroughTheV1APIAndMCP(t *testing.T) {
	f := fullV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeTeamWrite)
	const missing = `{"connectorId":"no-such-cluster","argoInstanceId":"i","namespace":"prod","role":%q}`

	// The role is read before the cluster is looked up, so the two answers tell them apart.
	if w := f.post("/api/v1/dispatch-scopes/grants", tok.Token, "r-1", fmt.Sprintf(missing, "viewer")); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), errDispatchRole.Error()) {
		t.Errorf("v1 grant to viewer: %d %s, want 400", w.Code, w.Body)
	}
	if w := f.post("/api/v1/dispatch-scopes/grants", tok.Token, "r-2", fmt.Sprintf(missing, "editor")); w.Code != http.StatusNotFound {
		t.Errorf("v1 grant to editor on an unknown cluster: %d %s, want 404", w.Code, w.Body)
	}
	_, resp := f.callTool(t, tok.Token, "dagweave_grant_dispatch_scope", map[string]any{
		"connectorId": "no-such-cluster", "argoInstanceId": "i", "namespace": "prod", "role": "viewer", "idempotencyKey": "r-3"})
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, errDispatchRole.Error()) {
		t.Errorf("MCP grant to viewer = %q, error %v", text, isErr)
	}
	_, resp = f.callTool(t, tok.Token, "dagweave_revoke_dispatch_scope", map[string]any{
		"scopeId": "sc-x", "role": "viewer", "idempotencyKey": "r-4"})
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, errDispatchRole.Error()) {
		t.Errorf("MCP revoke of viewer = %q, error %v", text, isErr)
	}
}

// oldModelChecker answers a role grant the way a server pinned to an old OpenFGA model does.
type oldModelChecker struct{ authz.Checker }

func (oldModelChecker) Grant(context.Context, authz.Object, string, authz.Subject) error {
	return fmt.Errorf("%w: type 'team#editor_or_above' is not allowed", errFGAModelTooOld)
}

// The refusal says what to do about it, keeps OpenFGA's own words off the wire and
// records no grant.
func TestDispatchRoleOnAnOldModelIsA409(t *testing.T) {
	s, mem, _, connID, _ := scopeServer(t)
	s.Authz = oldModelChecker{s.Authz}
	_, w := grantRole(t, s, "alice", connID, "prod", "editor")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "OPENFGA_MODEL_ID") || strings.Contains(w.Body.String(), "team#") {
		t.Fatalf("grant = %d %s, want a 409 naming OPENFGA_MODEL_ID", w.Code, w.Body)
	}
	if events := scopeGrantEvents(t, mem, auditActionScopeGrant); len(events) != 0 {
		t.Fatalf("a grant that was not stored left %d audit rows", len(events))
	}
}

// stubFGA is an sdkClient talking to a server that gives one answer, and the last body sent to it.
func stubFGA(t *testing.T, status int, answer string) (sdkClient, *string) {
	t.Helper()
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	c, err := client.NewSdkClient(&client.ClientConfiguration{ApiUrl: srv.URL, StoreId: "01ARZ3NDEKTSV4RRFFQ69G5FAV"})
	if err != nil {
		t.Fatal(err)
	}
	return sdkClient{c: c}, &sent
}

// The OpenFGA adapter writes a role grant as the team's userset and reads it back, and
// only a role grant's refusal is blamed on the model.
func TestDispatchRoleInTheOpenFGAAdapter(t *testing.T) {
	ctx := context.Background()
	c, sent := stubFGA(t, http.StatusOK, `{}`)
	if err := c.Write(ctx, "team:acme#editor_or_above", authz.RelationDispatcher, "namespace:s"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !strings.Contains(*sent, `"team:acme#editor_or_above"`) || !strings.Contains(*sent, `"on_duplicate":"ignore"`) {
		t.Errorf("Write sent %s", *sent)
	}
	if err := c.Delete(ctx, "team:acme#editor_or_above", authz.RelationDispatcher, "namespace:s"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if !strings.Contains(*sent, `"on_missing":"ignore"`) {
		t.Errorf("Delete sent %s", *sent)
	}

	refused, _ := stubFGA(t, http.StatusBadRequest, `{"code":"validation_error","message":"type 'team#editor_or_above' is not an allowed type restriction"}`)
	if err := refused.Write(ctx, "team:acme#editor_or_above", authz.RelationDispatcher, "namespace:s"); !errors.Is(err, errFGAModelTooOld) {
		t.Errorf("a refused role grant = %v, want errFGAModelTooOld", err)
	}
	if err := refused.Write(ctx, "user:bob", authz.RelationDispatcher, "namespace:s"); err == nil || errors.Is(err, errFGAModelTooOld) {
		t.Errorf("a refused personal grant = %v, want OpenFGA's own error", err)
	}

	for subject, want := range map[string]authz.Grantee{
		"team:acme#editor_or_above": {TeamID: "acme", Role: auth.RoleEditor},
		"team:acme#admin_or_above":  {TeamID: "acme", Role: auth.RoleAdmin},
		"team:acme#owner":           {TeamID: "acme", Role: auth.RoleOwner},
	} {
		if g, ok := granteeFromFGASubject(subject); !ok || g != want {
			t.Errorf("granteeFromFGASubject(%q) = %+v, %v; want %+v", subject, g, ok, want)
		}
	}
	for _, subject := range []string{"team:acme", "team:acme#viewer", "team:acme#member"} {
		if g, ok := granteeFromFGASubject(subject); ok {
			t.Errorf("granteeFromFGASubject(%q) = %+v, want it skipped", subject, g)
		}
	}
}
