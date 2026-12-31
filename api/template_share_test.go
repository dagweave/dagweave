package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// mintShared registers the same base in each team, so every team holds a template of
// the same name, and returns that name.
func mintShared(t *testing.T, mem store.TemplateStore, teams ...string) string {
	t.Helper()
	var name string
	for _, team := range teams {
		got, _, err := mem.ResolveOrMint(team, "build", "hash-"+team, []byte(`{"kind":"WorkflowTemplate","team":"`+team+`"}`), nil)
		if err != nil {
			t.Fatalf("mint in %s: %v", team, err)
		}
		if name != "" && got != name {
			t.Fatalf("names differ: %s, %s", name, got)
		}
		name = got
	}
	return name
}

func sharePublish(s *Server, uid, team, name string) int {
	r := reqAsTeam(http.MethodPut, `{"published":true}`, uid, team)
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	s.setPublished(w, r)
	return w.Code
}

// twoTeams is grantsServer with dave a viewer in both teams, each holding a template of one name.
func twoTeams(t *testing.T) (*Server, *store.Memory, string) {
	t.Helper()
	s, mem := grantsServer(t)
	addViewer(t, s, "other", "dave")
	return s, mem, mintShared(t, mem, "acme", "other")
}

func TestTemplateShareAppliesToItsOwnTeam(t *testing.T) {
	s, _, name := twoTeams(t)
	for _, team := range []string{"acme", "other"} {
		if code := sharePublish(s, "dave", team, name); code != http.StatusForbidden {
			t.Fatalf("viewer write in %s before any share = %d, want 403", team, code)
		}
	}
	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"dave","relation":"editor"}`, "alice", "acme", "template", name, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGrant: %d %s", w.Code, w.Body.String())
	}
	if code := sharePublish(s, "dave", "acme", name); code != http.StatusOK {
		t.Fatalf("shared editor write in the sharing team = %d, want 200", code)
	}
	if code := sharePublish(s, "dave", "other", name); code != http.StatusForbidden {
		t.Fatalf("write on the other team's same-named template = %d, want 403", code)
	}
}

func addViewer(t *testing.T, s *Server, team, user string) {
	t.Helper()
	if err := s.Auth.Store.(*auth.MemoryStore).AddMember(context.Background(), auth.TeamMember{TeamID: team, UserID: user, Role: authz.RoleViewer}); err != nil {
		t.Fatalf("AddMember %s/%s: %v", team, user, err)
	}
}

// shareScenario is two teams holding a template of one name, over whichever
// stores the server was built on. alice edits both, bob is a viewer in both, and
// each team has a group bob is in.
func shareScenario(t *testing.T, s *Server, teams [2]string, groups [2]string, alice, bob string) {
	t.Helper()
	name := mintShared(t, s.Templates, teams[0], teams[1])
	call := func(h http.HandlerFunc, method, body, team, userID, groupID, relation string) {
		t.Helper()
		r := grantReq(method, body, alice, team, "template", name, userID, relation)
		if groupID != "" {
			r.SetPathValue("groupId", groupID)
		}
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != http.StatusOK && w.Code != http.StatusNoContent {
			t.Fatalf("%s in %s: %d %s", method, team, w.Code, w.Body.String())
		}
	}
	held := func(team string) string {
		t.Helper()
		var out []string
		for _, g := range listGrantsAs(t, s, alice, team, "template", name) {
			out = append(out, g.UserID+g.GroupID+":"+g.Relation)
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	want := func(team string, grants ...string) {
		t.Helper()
		sort.Strings(grants)
		if got := held(team); got != strings.Join(grants, " ") {
			t.Fatalf("grants in %s = %q, want %q", team, got, grants)
		}
	}
	writes := func(team string, code int) {
		t.Helper()
		if got := sharePublish(s, bob, team, name); got != code {
			t.Fatalf("bob writing in %s = %d, want %d", team, got, code)
		}
	}
	a, b := teams[0], teams[1]

	// A share to a person.
	call(s.createGrant, http.MethodPost, `{"userId":"`+bob+`","relation":"editor"}`, a, "", "", "")
	writes(a, http.StatusOK)
	writes(b, http.StatusForbidden)
	want(a, bob+":editor")
	want(b)

	// And to a group, whose members get it in that team alone.
	call(s.createGrant, http.MethodPost, `{"groupId":"`+groups[1]+`","relation":"editor"}`, b, "", "", "")
	writes(b, http.StatusOK)
	want(a, bob+":editor")
	want(b, groups[1]+":editor")

	// Revoking in one team leaves the other's in place.
	call(s.createGrant, http.MethodPost, `{"userId":"`+bob+`","relation":"editor"}`, b, "", "", "")
	call(s.revokeGrant, http.MethodDelete, "", a, bob, "", "editor")
	want(a)
	want(b, bob+":editor", groups[1]+":editor")
	writes(a, http.StatusForbidden)
	writes(b, http.StatusOK)

	call(s.createGrant, http.MethodPost, `{"groupId":"`+groups[0]+`","relation":"editor"}`, a, "", "", "")
	call(s.revokeGroupGrant, http.MethodDelete, "", b, "", groups[1], "editor")
	call(s.revokeGrant, http.MethodDelete, "", b, bob, "", "editor")
	want(a, groups[0]+":editor")
	want(b)
	writes(a, http.StatusOK)
	writes(b, http.StatusForbidden)
}

// seedScenario adds shareScenario's people, teams and groups to an auth store.
func seedScenario(t *testing.T, as auth.Store) (teams, groups [2]string, alice, bob string) {
	t.Helper()
	ctx := context.Background()
	ts, gs := as.(auth.TeamStore), as.(auth.GroupStore)
	teams, groups, alice, bob = [2]string{"acme", "other"}, [2]string{"g-acme", "g-other"}, "alice", "bob"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	for _, u := range []string{alice, bob} {
		must(as.CreateUser(ctx, auth.User{ID: u, Email: u + "@test"}))
	}
	for i, team := range teams {
		must(ts.CreateTeam(ctx, auth.Team{ID: team, Name: team}))
		must(ts.AddMember(ctx, auth.TeamMember{TeamID: team, UserID: alice, Role: authz.RoleEditor}))
		must(ts.AddMember(ctx, auth.TeamMember{TeamID: team, UserID: bob, Role: authz.RoleViewer}))
		must(gs.CreateGroup(ctx, auth.Group{ID: groups[i], TeamID: team, Name: groups[i]}))
		must(gs.AddGroupMember(ctx, auth.GroupMember{GroupID: groups[i], UserID: bob}))
	}
	return teams, groups, alice, bob
}

func TestTemplateShareListAndRevokePerTeam(t *testing.T) {
	as := auth.NewMemoryStore()
	teams, groups, alice, bob := seedScenario(t, as)
	s := &Server{Templates: store.NewMemory(), Auth: &Auth{Store: as}, TeamsEnabled: true, Authz: BuildEmbeddedChecker(as, true, nil)}
	shareScenario(t, s, teams, groups, alice, bob)
}

// routeFixture is the whole mounted surface with alice and bob on one team.
func routeFixture(t *testing.T) (f *v1Fixture, name, session, bob string) {
	t.Helper()
	f = newV1Fixture(t)
	f.srv.Templates = f.store
	f.srv.TeamsEnabled = true
	f.srv.Authz = BuildEmbeddedChecker(f.auth, true, nil)
	alice, session := f.user(t, "alice@test")
	bob, _ = f.user(t, "bob@test")
	ctx := context.Background()
	if err := f.auth.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	for _, u := range []string{alice, bob} {
		if err := f.auth.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: u, Role: authz.RoleEditor}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
	}
	if err := f.auth.SetActiveTeam(ctx, auth.HashToken(session), "acme"); err != nil {
		t.Fatalf("SetActiveTeam: %v", err)
	}
	return f, mintShared(t, f.store, "acme"), session, bob
}

// stored is who holds a share on acme's template of that name.
func stored(t *testing.T, f *v1Fixture, name string) []authz.Grantee {
	t.Helper()
	_, obj, err := store.OwnedTemplate(f.store, name, "acme")
	if err != nil {
		t.Fatalf("OwnedTemplate: %v", err)
	}
	got, err := f.srv.Authz.GrantsFor(context.Background(), obj)
	if err != nil {
		t.Fatalf("GrantsFor: %v", err)
	}
	return got
}

func TestTemplateShareRoutesUseTheName(t *testing.T) {
	f, name, session, bob := routeFixture(t)
	token := f.mint(t, session, allScopes()...).Token
	do := func(method, path, body string, web bool, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if web {
			r.Header.Set(csrfHeader, "1")
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
		} else {
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Idempotency-Key", method+path+body)
		}
		w := httptest.NewRecorder()
		f.srv.Handler().ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	share := `{"userId":"` + bob + `","relation":"editor"}`

	web := "/api/template/" + name + "/grants"
	do(http.MethodPost, web, share, true, http.StatusOK)
	if got := do(http.MethodGet, web, "", true, http.StatusOK); !strings.Contains(got, bob) || len(stored(t, f, name)) != 1 {
		t.Fatalf("web list = %s", got)
	}
	do(http.MethodDelete, web+"/"+bob+"?relation=editor", "", true, http.StatusNoContent)
	if got := stored(t, f, name); len(got) != 0 {
		t.Fatalf("after web revoke: %v", got)
	}

	v1 := "/api/v1/grants/template/" + name
	do(http.MethodPost, v1, share, false, http.StatusOK)
	if got := do(http.MethodGet, v1, "", false, http.StatusOK); !strings.Contains(got, bob) || len(stored(t, f, name)) != 1 {
		t.Fatalf("v1 list = %s", got)
	}
	do(http.MethodDelete, v1, share, false, http.StatusNoContent)
	if got := stored(t, f, name); len(got) != 0 {
		t.Fatalf("after v1 revoke: %v", got)
	}
}

func TestTemplateShareMCPUsesTheName(t *testing.T) {
	f, name, session, bob := routeFixture(t)
	token := f.mint(t, session, allScopes()...).Token
	call := func(tool string, extra map[string]any) string {
		t.Helper()
		args := map[string]any{"objectType": "template", "objectId": name}
		for k, v := range extra {
			args[k] = v
		}
		_, resp := f.callTool(t, token, tool, args)
		text, isErr := toolText(t, resp)
		if isErr {
			t.Fatalf("%s: %s", tool, text)
		}
		return text
	}
	call("dagweave_share", map[string]any{"userId": bob, "relation": "editor", mcpIdempotencyArg: "1"})
	if got := call("dagweave_list_grants", nil); !strings.Contains(got, bob) || len(stored(t, f, name)) != 1 {
		t.Fatalf("list = %s", got)
	}
	call("dagweave_unshare", map[string]any{"userId": bob, "relation": "editor", mcpIdempotencyArg: "2"})
	if got := stored(t, f, name); len(got) != 0 {
		t.Fatalf("after unshare: %v", got)
	}
}

func TestTemplateShareAuditShowsTheName(t *testing.T) {
	s, mem, name := twoTeams(t)
	s.Audit = mem
	post := func(body string) {
		s.createGrant(httptest.NewRecorder(), grantReq(http.MethodPost, body, "alice", "acme", "template", name, "", ""))
	}
	post(`{"userId":"bob","relation":"editor"}`)
	post(`{"userId":"carol","relation":"editor"}`)
	s.revokeGrant(httptest.NewRecorder(), grantReq(http.MethodDelete, "", "alice", "acme", "template", name, "bob", "editor"))
	if code := sharePublish(s, "dave", "acme", name); code != http.StatusForbidden {
		t.Fatalf("viewer write = %d", code)
	}

	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	seen := map[string]bool{}
	for _, e := range events {
		if e.ObjectType != "template" {
			continue
		}
		seen[e.Action+" "+string(e.Outcome)] = true
		if e.ObjectID != name {
			t.Errorf("%s %s objectId = %q, want the name %q", e.Action, e.Outcome, e.ObjectID, name)
		}
		var d map[string]any
		if err := json.Unmarshal(e.Details, &d); err != nil {
			t.Fatalf("details: %v", err)
		}
		if got, ok := d["objectName"]; ok && got != name {
			t.Errorf("%s objectName = %v, want %q", e.Action, got, name)
		}
		if strings.HasPrefix(e.Action, "grant.") && e.Outcome == store.AuditOutcomeSuccess && d["objectName"] != name {
			t.Errorf("%s has no objectName: %v", e.Action, d)
		}
	}
	for _, row := range []string{
		auditActionGrantCreate + " " + string(store.AuditOutcomeSuccess),
		auditActionGrantCreate + " " + string(store.AuditOutcomeDenied),
		auditActionGrantRevoke + " " + string(store.AuditOutcomeSuccess),
		"template.write " + string(store.AuditOutcomeDenied),
	} {
		if !seen[row] {
			t.Errorf("no %q row in %v", row, seen)
		}
	}
}

func TestTemplateShareReadFromAnotherTeam(t *testing.T) {
	mem := store.NewMemory()
	name := mintShared(t, mem, "acme", "other")
	if err := mem.SetVisibility("other", name, store.VisibilityTeam); err != nil {
		t.Fatalf("SetVisibility: %v", err)
	}
	_, shared, err := store.OwnedTeamTemplate(mem, name, []string{"acme", "other"})
	if err != nil {
		t.Fatalf("OwnedTeamTemplate: %v", err)
	}
	_, theirs, err := store.OwnedTemplate(mem, name, "other")
	if err != nil {
		t.Fatalf("OwnedTemplate: %v", err)
	}
	_, ours, err := store.OwnedTemplate(mem, name, "acme")
	if err != nil {
		t.Fatalf("OwnedTemplate: %v", err)
	}
	if shared != theirs || shared.ID == ours.ID || shared.ID == name || shared.Label() != name {
		t.Fatalf("shared = %+v, theirs = %+v, ours = %+v", shared, theirs, ours)
	}
}
