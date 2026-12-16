package api

import (
	"bytes"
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

const testTeam = "team-acme"

// teamTokenFixture is the v1 fixture with teams and RBAC switched on, and
// one shared team whose owner is signed in with it active.
type teamTokenFixture struct {
	*v1Fixture
	ownerID, ownerSess string
}

func newTeamTokenFixture(t *testing.T) *teamTokenFixture {
	t.Helper()
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	f.srv.Authz = BuildEmbeddedChecker(f.auth, true, nil)
	ctx := context.Background()
	if err := f.auth.CreateTeam(ctx, auth.Team{ID: testTeam, Name: "Acme"}); err != nil {
		t.Fatalf("create team: %v", err)
	}
	uid, sess := f.user(t, "owner@acme.test")
	tf := &teamTokenFixture{v1Fixture: f, ownerID: uid, ownerSess: sess}
	tf.join(t, uid, sess, auth.RoleOwner)
	return tf
}

// join puts a user on the team at role and makes it their active team.
func (f *teamTokenFixture) join(t *testing.T, uid, sess string, role authz.Role) {
	t.Helper()
	ctx := context.Background()
	if err := f.auth.AddMember(ctx, auth.TeamMember{TeamID: testTeam, UserID: uid, Role: role}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	if err := f.auth.SetActiveTeam(ctx, auth.HashToken(sess), testTeam); err != nil {
		t.Fatalf("set active team: %v", err)
	}
}

// call sends a session-authed request with the CSRF header the UI adds.
func (f *teamTokenFixture) call(method, path, sess string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	r := httptest.NewRequest(method, path, &buf)
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

func (f *teamTokenFixture) mintTeam(t *testing.T, sess, name string, scopes ...string) teamTokenView {
	t.Helper()
	w := f.call(http.MethodPost, "/api/tokens/team", sess, map[string]any{"name": name, "scopes": scopes})
	if w.Code != http.StatusCreated {
		t.Fatalf("mint team token = %d, body %s", w.Code, w.Body.String())
	}
	var v teamTokenView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return v
}

// The run is the team's and reads as the token's, and the trail says so, while
// the create row still names the person who made it.
func TestTeamTokenRunsAreAttributedToTheToken(t *testing.T) {
	f := newTeamTokenFixture(t)
	wfID, connID := f.runnable(t, testTeam)
	tok := f.mintTeam(t, f.ownerSess, "ci-provisioner", scopeRunsWrite, scopeRunsRead)
	if tok.Token == "" || tok.Kind != auth.APITokenKindTeam || tok.CreatedByEmail != "owner@acme.test" {
		t.Fatalf("minted %+v, want a team token naming its creator", tok)
	}

	w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "k1", runBody(connID))
	if w.Code != http.StatusOK {
		t.Fatalf("POST run = %d, body %s", w.Code, w.Body.String())
	}
	runs := f.runsFor(t, testTeam)
	if len(runs) != 1 || runs[0].ActorID != auth.TokenPrincipal(tok.ID) {
		t.Fatalf("runs = %+v, want one run started by the token", runs)
	}

	list := f.get("/api/v1/runs", tok.Token)
	var summaries []runSummary
	if err := json.Unmarshal(list.Body.Bytes(), &summaries); err != nil || len(summaries) != 1 {
		t.Fatalf("list runs = %d %s", list.Code, list.Body.String())
	}
	if summaries[0].ActorEmail != "ci-provisioner (team token)" {
		t.Errorf("the run reads as started by %q, want the token's name", summaries[0].ActorEmail)
	}

	runEvents := f.auditFor(t, testTeam, auditActionWorkflowRun)
	if len(runEvents) != 1 || runEvents[0].ActorEmail != "ci-provisioner (team token)" || runEvents[0].ActorTokenID != tok.ID {
		t.Fatalf("workflow.run events = %+v, want one naming the token", runEvents)
	}
	created := f.auditFor(t, testTeam, auditActionAPITokenCreate)
	if len(created) != 1 || created[0].ActorUserID != f.ownerID {
		t.Fatalf("apitoken.create events = %+v, want one by the owner", created)
	}
}

// The reason team tokens exist: the person who made one leaving does not break it.
func TestTeamTokenSurvivesItsCreatorLeaving(t *testing.T) {
	f := newTeamTokenFixture(t)
	adminID, adminSess := f.user(t, "admin@acme.test")
	f.join(t, adminID, adminSess, auth.RoleAdmin)
	tok := f.mintTeam(t, adminSess, "nightly", scopeWorkflowsRead)

	if err := f.auth.RemoveMember(context.Background(), testTeam, adminID); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	if w := f.get("/api/v1/workflows", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("GET workflows after the creator left = %d, body %s", w.Code, w.Body.String())
	}
}

// Only Owners and Admins see, make and revoke them, and a person's own list never shows them.
func TestTeamTokensAreForOwnersAndAdmins(t *testing.T) {
	f := newTeamTokenFixture(t)
	editorID, editorSess := f.user(t, "editor@acme.test")
	f.join(t, editorID, editorSess, auth.RoleEditor)
	tok := f.mintTeam(t, f.ownerSess, "deploy", scopeWorkflowsRead)

	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/tokens/team"},
		{http.MethodPost, "/api/tokens/team"},
		{http.MethodDelete, "/api/tokens/team/" + tok.ID},
		{http.MethodGet, "/api/tokens/github-trust"},
	} {
		if w := f.call(c.method, c.path, editorSess, map[string]any{"name": "x", "scopes": []string{"runs:read"}}); w.Code != http.StatusForbidden {
			t.Errorf("%s %s as an editor = %d, want 403", c.method, c.path, w.Code)
		}
	}

	var mine []apiTokenView
	_ = json.Unmarshal(f.call(http.MethodGet, "/api/tokens", f.ownerSess, nil).Body.Bytes(), &mine)
	if len(mine) != 0 {
		t.Errorf("the owner's personal list = %+v, want no team tokens in it", mine)
	}
	// The personal revoke is scoped to the person, so it cannot reach a team token.
	if w := f.call(http.MethodDelete, "/api/tokens/"+tok.ID, f.ownerSess, nil); w.Code != http.StatusNotFound {
		t.Errorf("personal revoke of a team token = %d, want 404", w.Code)
	}

	var team []teamTokenView
	_ = json.Unmarshal(f.call(http.MethodGet, "/api/tokens/team", f.ownerSess, nil).Body.Bytes(), &team)
	if len(team) != 1 || team[0].ID != tok.ID || team[0].Token != "" {
		t.Fatalf("team list = %+v, want the one token without its secret", team)
	}

	if w := f.call(http.MethodDelete, "/api/tokens/team/"+tok.ID, f.ownerSess, nil); w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d, body %s", w.Code, w.Body.String())
	}
	if w := f.get("/api/v1/workflows", tok.Token); w.Code != http.StatusUnauthorized {
		t.Fatalf("GET after revoke = %d, want 401", w.Code)
	}
}

// A team token holds Admin in its own team and nothing in any other.
func TestTeamTokenRoleIsAdminInItsOwnTeamOnly(t *testing.T) {
	as := auth.NewMemoryStore()
	ctx := context.Background()
	_, hash, _ := auth.NewAPIToken()
	id, err := as.CreateAPIToken(ctx, auth.APIToken{Kind: auth.APITokenKindTeam, TeamID: "t1", Name: "ci", TokenHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	personal, err := as.CreateAPIToken(ctx, auth.APIToken{UserID: "u1", TeamID: "t1", TokenHash: "h2"})
	if err != nil {
		t.Fatal(err)
	}
	m := membershipAdapter{teams: as}
	for _, c := range []struct {
		team, principal string
		want            authz.Role
	}{
		{"t1", auth.TokenPrincipal(id), authz.RoleAdmin},
		{"t2", auth.TokenPrincipal(id), authz.RoleNone},
		{"t1", auth.TokenPrincipal(personal), authz.RoleNone},
		{"t1", auth.TokenPrincipal("missing"), authz.RoleNone},
	} {
		got, err := m.Role(ctx, c.team, c.principal)
		if err != nil || got != c.want {
			t.Errorf("Role(%s, %s) = %v %v, want %v", c.team, c.principal, got, err, c.want)
		}
	}
}

func TestTeamTokenNeedsAName(t *testing.T) {
	f := newTeamTokenFixture(t)
	if w := f.call(http.MethodPost, "/api/tokens/team", f.ownerSess, map[string]any{"name": "  ", "scopes": []string{"runs:read"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("unnamed team token = %d, want 400", w.Code)
	}
	if ev := f.auditFor(t, testTeam, auditActionAPITokenCreate); len(ev) != 1 || ev[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("apitoken.create events = %+v, want one denial", ev)
	}
}

// A team token is an Admin of its own team, so the Team settings tools work with
// it as they do for a person who is one. Light's 16 December report: every one of
// these answered "team not found" because the token has no membership row.
func TestTeamTokenManagesItsTeamOverMCP(t *testing.T) {
	f := newTeamTokenFixture(t)
	tok := f.mintTeam(t, f.ownerSess, "provisioner", scopeTeamRead, scopeTeamWrite)
	seedUser(t, f.auth, "joiner@acme.test", "correct-horse")

	text, isErr := toolText(t, second(f.callTool(t, tok.Token, "dagweave_list_teams", nil)))
	if isErr || !strings.Contains(text, `"id":"`+testTeam+`"`) || !strings.Contains(text, `"activeTeamId":"`+testTeam+`"`) {
		t.Fatalf("list teams = %s, want its own team, active", text)
	}
	for _, tool := range []string{"dagweave_list_members", "dagweave_list_invites", "dagweave_list_groups"} {
		if text, isErr := toolText(t, second(f.callTool(t, tok.Token, tool, map[string]any{"teamId": testTeam}))); isErr {
			t.Errorf("%s = %s", tool, text)
		}
	}
	if text, isErr := toolText(t, second(f.callTool(t, tok.Token, "dagweave_add_member", map[string]any{
		"teamId": testTeam, "email": "joiner@acme.test", "role": "editor", mcpIdempotencyArg: "m-1"}))); isErr {
		t.Fatalf("add member = %s", text)
	}

	// Another team is still nobody's business.
	if err := f.auth.CreateTeam(context.Background(), auth.Team{ID: "team-other", Name: "Other"}); err != nil {
		t.Fatalf("create team: %v", err)
	}
	if text, isErr := toolText(t, second(f.callTool(t, tok.Token, "dagweave_list_members", map[string]any{"teamId": "team-other"}))); !isErr {
		t.Fatalf("members of another team = %s, want team not found", text)
	}
}

// With no mailer the link is the only way the invite reaches anyone, so the reply
// carries it, as the app's does. The replay record keeps the reply without it.
func TestV1InviteHandsOverTheLinkWhenNobodyWasEmailed(t *testing.T) {
	f := newTeamTokenFixture(t)
	tok := f.mintTeam(t, f.ownerSess, "provisioner", scopeTeamWrite)
	body := `{"email":"new@acme.test","role":"editor"}`

	w := f.post("/api/v1/teams/"+testTeam+"/invites", tok.Token, "i-1", body)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/invite?token=") || !strings.Contains(w.Body.String(), `"mail":"off"`) {
		t.Fatalf("invite = %d %s, want the link with mail off", w.Code, w.Body.String())
	}
	again := f.post("/api/v1/teams/"+testTeam+"/invites", tok.Token, "i-1", body)
	if again.Header().Get(idempotencyReplayed) != "true" || strings.Contains(again.Body.String(), "token=") || !strings.Contains(again.Body.String(), `"note"`) {
		t.Fatalf("replay = %s, want the reply without the link and with the note", again.Body.String())
	}
}

func second[A, B any](_ A, b B) B { return b }
