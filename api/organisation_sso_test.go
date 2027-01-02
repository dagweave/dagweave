package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

type orgPerson struct{ id, sess string }

// orgSSOFixture is Acme with two teams in it: plat, owned by alice, who is Acme's
// admin, and data, owned by bob. web is carol's and outside. dave edits in plat, and
// erin, whose address is on no domain Acme uses, edits in data.
type orgSSOFixture struct {
	*v1Fixture
	org                           string
	alice, bob, carol, dave, erin orgPerson
	keys                          int
}

func newOrgSSOFixture(t *testing.T) *orgSSOFixture {
	t.Helper()
	f := &orgSSOFixture{v1Fixture: newV1Fixture(t), org: "org-acme"}
	f.srv.TeamsEnabled = true
	f.srv.Auth.Google = googleOn("acme.test")
	for _, p := range []struct {
		who         *orgPerson
		email, team string
		role        authz.Role
	}{
		{&f.alice, "alice@acme.test", "plat", auth.RoleOwner},
		{&f.bob, "bob@acme.test", "data", auth.RoleOwner},
		{&f.carol, "carol@acme.test", "web", auth.RoleOwner},
		{&f.dave, "dave@acme.test", "plat", auth.RoleEditor},
		{&f.erin, "erin@else.test", "data", auth.RoleEditor},
	} {
		p.who.id, _ = f.user(t, p.email)
		if p.role == auth.RoleOwner {
			f.must(t, f.auth.CreateTeam(context.Background(), auth.Team{ID: p.team, Name: "Team " + p.team}))
		}
		f.must(t, f.auth.AddMember(context.Background(), auth.TeamMember{TeamID: p.team, UserID: p.who.id, Role: p.role}))
		p.who.sess = f.signIn(t, p.who.id, p.team)
	}
	f.must(t, f.auth.CreateOrganisation(context.Background(), auth.Organisation{ID: f.org, Name: "Acme", CreatedAt: time.Now()}, "plat", f.alice.id))
	f.must(t, f.auth.InviteTeam(context.Background(), f.org, "data"))
	f.must(t, f.auth.AcceptOrganisationInvite(context.Background(), f.org, "data"))
	return f
}

func (f *orgSSOFixture) must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// signIn is a session of its own with team as the active one.
func (f *orgSSOFixture) signIn(t *testing.T, userID, team string) string {
	t.Helper()
	sess, err := f.srv.Auth.Sessions.Issue(context.Background(), userID)
	f.must(t, err)
	f.must(t, f.auth.SetActiveTeam(context.Background(), auth.HashToken(sess), team))
	return sess
}

func (f *orgSSOFixture) signedIn(p orgPerson) bool {
	_, err := f.auth.SessionByTokenHash(context.Background(), auth.HashToken(p.sess))
	return err == nil
}

// want makes a browser call and fails unless it answers code. It returns the body.
func (f *orgSSOFixture) want(t *testing.T, code int, p orgPerson, method, path, body string) string {
	t.Helper()
	w := f.sessionWrite(method, path, p.sess, body)
	if w.Code != code {
		t.Fatalf("%s %s %s: status %d, want %d: %s", method, path, body, w.Code, code, w.Body)
	}
	return w.Body.String()
}

// startTest begins the organisation's test sign-in and returns the provider's state and the cookie.
func (f *orgSSOFixture) startTest(t *testing.T, p orgPerson, path string) (string, *http.Cookie) {
	t.Helper()
	w := f.session(path, p.sess)
	if w.Code != http.StatusFound {
		t.Fatalf("start the test sign-in: %d %s", w.Code, w.Body)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	f.must(t, err)
	for _, c := range w.Result().Cookies() {
		if strings.HasSuffix(c.Name, ssoVerifyCookie) {
			return loc.Query().Get("state"), c
		}
	}
	t.Fatal("no verification cookie")
	return "", nil
}

func (f *orgSSOFixture) finishTest(t *testing.T, p orgPerson, state string, c *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return doWith(t, f.srv, "/api/auth/sso/verify/callback?code=abc&state="+url.QueryEscape(state),
		&http.Cookie{Name: sessionCookie, Value: p.sess}, c)
}

// verified saves acme.test for the organisation and proves it, both over the API.
func (f *orgSSOFixture) verified(t *testing.T) {
	t.Helper()
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.test"}`)
	state, c := f.startTest(t, f.alice, "/api/organisation/sso/verify")
	if w := f.finishTest(t, f.alice, state, c); w.Code != http.StatusOK {
		t.Fatalf("finish the test sign-in: %d %s", w.Code, w.Body)
	}
}

func (f *orgSSOFixture) required(t *testing.T) {
	t.Helper()
	f.verified(t)
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":true}`)
}

// teamRequires gives a team its own required connection, straight into the store.
func (f *orgSSOFixture) teamRequires(t *testing.T, team, domain string) {
	t.Helper()
	ctx := context.Background()
	f.must(t, f.auth.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: team, Provider: auth.ProviderGoogle, HDDomain: domain}))
	f.must(t, f.auth.VerifySSOConnection(ctx, team, time.Now()))
	f.must(t, f.auth.SetSSOEnforced(ctx, team, true))
}

func (f *orgSSOFixture) conn(t *testing.T) auth.SSOConnection {
	t.Helper()
	c, err := f.auth.SSOConnectionByOrganisation(context.Background(), f.org)
	f.must(t, err)
	return c
}

var orgSSORoutes = []struct{ method, suffix, body, tool string }{
	{http.MethodGet, "", "", "dagweave_get_organisation_sso"},
	{http.MethodPut, "", `{"domain":"acme.test"}`, "dagweave_set_organisation_sso"},
	{http.MethodPut, "/enforced", `{"enforced":false}`, "dagweave_set_organisation_sso_enforced"},
	{http.MethodPut, "/machine-sign-in", `{"days":3}`, "dagweave_set_organisation_sso_machine_sign_in"},
	{http.MethodDelete, "", "", "dagweave_delete_organisation_sso"},
}

func TestOrganisationSSOOnlyItsAdminChangesIt(t *testing.T) {
	f := newOrgSSOFixture(t)
	key := func() string { f.keys++; return "k" + strconv.Itoa(f.keys) }
	// tool calls the MCP tool for a route and reports whether it worked.
	tool := func(tok, name, body string) (string, bool) {
		t.Helper()
		args := map[string]any{}
		if body != "" {
			f.must(t, json.Unmarshal([]byte(body), &args))
		}
		if name != "dagweave_get_organisation_sso" {
			args[mcpIdempotencyArg] = key()
		}
		_, resp := f.callTool(t, tok, name, args)
		if resp.Error != nil {
			return resp.Error.Message, false
		}
		text, isErr := toolText(t, resp)
		return text, !isErr
	}

	// bob owns a team in the organisation and dave is on the admin's own team. Neither is its admin.
	for name, p := range map[string]orgPerson{"a team's owner": f.bob, "a member": f.dave} {
		tok := f.mint(t, p.sess, scopeTeamRead, scopeTeamWrite).Token
		f.want(t, http.StatusForbidden, p, http.MethodGet, "/api/organisation/sso/verify", "")
		for _, r := range orgSSORoutes {
			f.want(t, http.StatusForbidden, p, r.method, "/api/organisation/sso"+r.suffix, r.body)
			if w := f.send(r.method, "/api/v1/organisation/sso"+r.suffix, tok, key(), r.body); w.Code != http.StatusForbidden {
				t.Errorf("%s, v1 %s%s: %d %s", name, r.method, r.suffix, w.Code, w.Body)
			}
			if text, ok := tool(tok, r.tool, r.body); ok || !strings.Contains(text, errNotOrganisationSSOAdmin.Error()) {
				t.Errorf("%s, %s: worked %v, %s", name, r.tool, ok, text)
			}
		}
	}
	if _, err := f.auth.SSOConnectionByOrganisation(context.Background(), f.org); !errors.Is(err, auth.ErrSSONotConfigured) {
		t.Fatalf("a refused call left a connection: %v", err)
	}
	// carol's team is in no organisation, so there is nothing of hers to set.
	f.want(t, http.StatusBadRequest, f.carol, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.test"}`)
	// A token the team owns is an admin of the team and of no organisation.
	made := f.want(t, http.StatusCreated, f.alice, http.MethodPost, "/api/tokens/team", `{"name":"ci","scopes":["team:read","team:write"]}`)
	var teamTok struct{ Token string }
	f.must(t, json.Unmarshal([]byte(made), &teamTok))
	if w := f.get("/api/v1/organisation/sso", teamTok.Token); w.Code != http.StatusForbidden {
		t.Errorf("a team's token reads the organisation's sign-on: %d %s", w.Code, w.Body)
	}

	// The admin can do all of it, all three ways, on whichever team of the organisation they are.
	f.must(t, f.auth.AddMember(context.Background(), auth.TeamMember{TeamID: "data", UserID: f.alice.id, Role: auth.RoleViewer}))
	onData := orgPerson{f.alice.id, f.signIn(t, f.alice.id, "data")}
	for _, p := range []orgPerson{f.alice, onData} {
		reader := f.mint(t, p.sess, scopeTeamRead).Token
		writer := f.mint(t, p.sess, scopeTeamRead, scopeTeamWrite).Token
		for _, r := range orgSSORoutes {
			code := http.StatusOK
			if r.method == http.MethodDelete {
				code = http.StatusNoContent
			}
			// Each way starts from a saved connection, so the days have something to go on.
			f.want(t, http.StatusOK, p, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.test"}`)
			f.want(t, code, p, r.method, "/api/organisation/sso"+r.suffix, r.body)
			f.want(t, http.StatusOK, p, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.test"}`)
			if w := f.send(r.method, "/api/v1/organisation/sso"+r.suffix, writer, key(), r.body); w.Code != code {
				t.Errorf("admin, v1 %s%s: %d %s", r.method, r.suffix, w.Code, w.Body)
			}
			f.want(t, http.StatusOK, p, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.test"}`)
			if text, ok := tool(writer, r.tool, r.body); !ok {
				t.Errorf("admin, %s: %s", r.tool, text)
			}
			if r.method == http.MethodGet {
				continue
			}
			if w := f.send(r.method, "/api/v1/organisation/sso"+r.suffix, reader, key(), r.body); w.Code != http.StatusForbidden {
				t.Errorf("team:read, v1 %s%s: %d %s", r.method, r.suffix, w.Code, w.Body)
			}
		}
		if w := f.get("/api/v1/organisation/sso", reader); w.Code != http.StatusOK {
			t.Errorf("team:read reads it: %d %s", w.Code, w.Body)
		}
	}

	// The bodies are held to the team routes' rules.
	for body, want := range map[string]error{
		`{"domain":" "}`: errSSODomainRequired,
		`{"domain":"acme.test","adminSubject":"a@b.test"}`:            errSSOSubjectDomain,
		`{"provider":"github","domain":"acme"}`:                       errSSOProviderOff,
		`{"provider":"nonsense","domain":"acme.test"}`:                errSSOProviderOff,
		`{"provider":"google","domain":"acme.test","adminSubject":1}`: nil,
	} {
		got := f.want(t, http.StatusBadRequest, f.alice, http.MethodPut, "/api/organisation/sso", body)
		if want != nil && !strings.Contains(got, want.Error()) {
			t.Errorf("%s answers %s, want %v", body, got, want)
		}
	}
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.test"}`)
	for _, body := range []string{`{}`, `{"days":null}`, `{"days":-1}`, `{"days":31}`, `{"days":1.5}`} {
		f.want(t, http.StatusBadRequest, f.alice, http.MethodPut, "/api/organisation/sso/machine-sign-in", body)
	}
	for _, days := range []int{0, 1, 30} {
		got := f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/machine-sign-in", `{"days":`+strconv.Itoa(days)+`}`)
		if !strings.Contains(got, `"machineSignInDays":`+strconv.Itoa(days)) {
			t.Errorf("%d days: %s", days, got)
		}
	}
}

// A superadmin wearing the admin's account can look and not touch.
func TestOrganisationSSORefusesAnImpersonator(t *testing.T) {
	s, as, _, secret := impServer(t)
	s.TeamsEnabled = true
	s.Auth.Google = googleOn("acme.test")
	ctx := context.Background()
	target, err := as.UserByEmail(ctx, "target@test")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(
		as.CreateTeam(ctx, auth.Team{ID: target.ID, Name: "Plat"}),
		as.AddMember(ctx, auth.TeamMember{TeamID: target.ID, UserID: target.ID, Role: auth.RoleOwner}),
		as.CreateOrganisation(ctx, auth.Organisation{ID: "org-acme", Name: "Acme"}, target.ID, target.ID),
		as.SaveOrganisationSSO(ctx, auth.SSOConnection{OrganisationID: "org-acme", HDDomain: "acme.test"}),
	); err != nil {
		t.Fatal(err)
	}
	imp := startImp(t, s, as, secret)
	if w := do(t, s, http.MethodGet, "/api/organisation/sso", "", imp); w.Code != http.StatusOK {
		t.Errorf("reading while impersonating: %d %s", w.Code, w.Body)
	}
	refused := func(method, path, body string) {
		t.Helper()
		if w := do(t, s, method, path, body, imp); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), errImpersonationReadOnly.Error()) {
			t.Errorf("%s %s while impersonating: %d %s", method, path, w.Code, w.Body)
		}
	}
	refused(http.MethodGet, "/api/organisation/sso/verify", "")
	for _, r := range orgSSORoutes[1:] {
		refused(r.method, "/api/organisation/sso"+r.suffix, r.body)
	}
}

func TestOrganisationSSONeedsATestSignIn(t *testing.T) {
	f := newOrgSSOFixture(t)
	const enforce = "/api/organisation/sso/enforced"

	if got := f.want(t, http.StatusNotFound, f.alice, http.MethodPut, enforce, `{"enforced":true}`); strings.Contains(got, "team") {
		t.Errorf("an organisation with no connection is told about a team: %s", got)
	}
	f.want(t, http.StatusNotFound, f.alice, http.MethodGet, "/api/organisation/sso/verify", "")
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.test"}`)
	f.want(t, http.StatusConflict, f.alice, http.MethodPut, enforce, `{"enforced":true}`)

	// An account on another domain proves nothing.
	f.srv.Auth.Google = googleOn("globex.example")
	state, c := f.startTest(t, f.alice, "/api/organisation/sso/verify")
	if w := f.finishTest(t, f.alice, state, c); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "organisation") {
		t.Fatalf("the wrong domain: %d %s", w.Code, w.Body)
	}
	f.srv.Auth.Google = googleOn("ACME.test")

	// The callback asks again who is finishing it: bob holds a good cookie and is no admin.
	state, c = f.startTest(t, f.alice, "/api/organisation/sso/verify")
	if w := f.finishTest(t, f.bob, state, c); w.Code != http.StatusForbidden {
		t.Fatalf("a team's owner finishes the admin's test: %d %s", w.Code, w.Body)
	}
	if w := f.finishTest(t, f.alice, "forged", c); w.Code != http.StatusBadRequest {
		t.Fatalf("a forged state: %d %s", w.Code, w.Body)
	}
	if f.conn(t).VerifiedAt != nil {
		t.Fatal("a refused test sign-in proved the domain")
	}
	f.want(t, http.StatusConflict, f.alice, http.MethodPut, enforce, `{"enforced":true}`)

	if w := f.finishTest(t, f.alice, state, c); w.Code != http.StatusOK {
		t.Fatalf("the round trip: %d %s", w.Code, w.Body)
	}
	if _, err := f.auth.SSOConnectionByTeam(context.Background(), "plat"); !errors.Is(err, auth.ErrSSONotConfigured) {
		t.Fatalf("the organisation's test reached the team's own connection: %v", err)
	}
	if got := f.want(t, http.StatusOK, f.alice, http.MethodPut, enforce, `{"enforced":true}`); !strings.Contains(got, `"enforced":true`) || !strings.Contains(got, `"verified":true`) {
		t.Fatalf("requiring it after the test: %s", got)
	}

	// A new domain is unproved again, and so not required.
	got := f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.example"}`)
	if !strings.Contains(got, `"enforced":false`) || !strings.Contains(got, `"verified":false`) {
		t.Fatalf("after changing the domain: %s", got)
	}
}

func TestOrganisationSSORefusesADomainHeldOutside(t *testing.T) {
	f := newOrgSSOFixture(t)
	ctx := context.Background()
	f.must(t, f.auth.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "web", Provider: auth.ProviderGoogle, HDDomain: "outside.test"}))
	f.must(t, f.auth.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "data", Provider: auth.ProviderGoogle, HDDomain: "acme.test"}))

	got := f.want(t, http.StatusConflict, f.alice, http.MethodPut, "/api/organisation/sso", `{"domain":"Outside.test"}`)
	if !strings.Contains(got, auth.ErrSSODomainTaken.Error()) {
		t.Errorf("a domain a team outside holds: %s", got)
	}
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso", `{"domain":"acme.test"}`)

	// Nor can a team outside take the organisation's.
	f.want(t, http.StatusConflict, f.carol, http.MethodPut, "/api/teams/web/sso", `{"domain":"acme.test"}`)
}

// failingSessionStore can't end sessions, which is the store being down halfway through.
type failingSessionStore struct{ *auth.MemoryStore }

func (failingSessionStore) EndSessionsForSSO(context.Context, string, auth.SSOEnding) error {
	return errors.New("store down")
}

func TestOrganisationSSOSignsOutThePeopleItBinds(t *testing.T) {
	signedIn := func(t *testing.T, f *orgSSOFixture, want map[string]bool) {
		t.Helper()
		for name, p := range map[string]orgPerson{"alice": f.alice, "bob": f.bob, "carol": f.carol, "dave": f.dave, "erin": f.erin} {
			if got := f.signedIn(p); got != want[name] {
				t.Errorf("%s signed in: %v, want %v", name, got, want[name])
			}
		}
	}

	t.Run("requiring it, then a team joining", func(t *testing.T) {
		f := newOrgSSOFixture(t)
		f.must(t, f.auth.AddMember(context.Background(), auth.TeamMember{TeamID: "web", UserID: f.erin.id, Role: auth.RoleEditor}))
		f.verified(t)
		f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":false}`)
		signedIn(t, f, map[string]bool{"alice": true, "bob": true, "carol": true, "dave": true, "erin": true})
		f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":true}`)
		// carol is on the domain but her team is outside, and erin is inside but on another domain.
		signedIn(t, f, map[string]bool{"alice": true, "carol": true, "erin": true})

		// frank is on carol's team and the domain.
		frank := orgPerson{}
		frank.id, _ = f.user(t, "frank@acme.test")
		f.must(t, f.auth.AddMember(context.Background(), auth.TeamMember{TeamID: "web", UserID: frank.id, Role: auth.RoleEditor}))
		frank.sess = f.signIn(t, frank.id, "web")
		f.dave.sess = f.signIn(t, f.dave.id, "plat")
		f.want(t, http.StatusNoContent, f.alice, http.MethodPost, "/api/organisation/invites", `{"teamId":"web"}`)
		f.want(t, http.StatusNoContent, f.carol, http.MethodPost, "/api/organisation/accept", `{"organisationId":"org-acme"}`)
		if f.signedIn(frank) {
			t.Error("frank is still signed in after his team joined")
		}
		// Joining touches the joining team only, so dave's new session stays.
		signedIn(t, f, map[string]bool{"alice": true, "carol": true, "dave": true, "erin": true})
	})

	t.Run("joining one that doesn't require it", func(t *testing.T) {
		f := newOrgSSOFixture(t)
		f.verified(t)
		f.must(t, f.auth.AddMember(context.Background(), auth.TeamMember{TeamID: "web", UserID: f.dave.id, Role: auth.RoleEditor}))
		f.want(t, http.StatusNoContent, f.alice, http.MethodPost, "/api/organisation/invites", `{"teamId":"web"}`)
		f.want(t, http.StatusNoContent, f.carol, http.MethodPost, "/api/organisation/accept", `{"organisationId":"org-acme"}`)
		signedIn(t, f, map[string]bool{"alice": true, "bob": true, "carol": true, "dave": true, "erin": true})
	})

	t.Run("a team that requires its own joining one that doesn't", func(t *testing.T) {
		f := newOrgSSOFixture(t)
		ctx := context.Background()
		f.teamRequires(t, "web", "else.test")
		f.must(t, f.auth.AddMember(ctx, auth.TeamMember{TeamID: "web", UserID: f.erin.id, Role: auth.RoleEditor}))
		f.want(t, http.StatusNoContent, f.alice, http.MethodPost, "/api/organisation/invites", `{"teamId":"web"}`)
		f.want(t, http.StatusNoContent, f.carol, http.MethodPost, "/api/organisation/accept", `{"organisationId":"org-acme"}`)
		// erin is bound by web's own connection, which joining didn't change.
		signedIn(t, f, map[string]bool{"alice": true, "bob": true, "carol": true, "dave": true, "erin": true})
	})

	t.Run("a GitHub organisation", func(t *testing.T) {
		f := newOrgSSOFixture(t)
		ctx := context.Background()
		f.srv.Auth.GitHub = fakeGitHubOrg{}
		f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso", `{"provider":"github","domain":"acme"}`)
		f.must(t, f.auth.VerifyOrganisationSSO(ctx, f.org, time.Now()))
		// erin came in through a mapped GitHub team. Nobody else did, whatever their address.
		f.must(t, f.auth.CreateGroup(ctx, auth.Group{ID: "g1", TeamID: "data", Name: "data", Source: auth.GroupSourceIDP, IDPGroupID: "data"}))
		f.must(t, f.auth.AddGroupMember(ctx, auth.GroupMember{GroupID: "g1", UserID: f.erin.id}))
		f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":true}`)
		signedIn(t, f, map[string]bool{"alice": true, "bob": true, "carol": true, "dave": true})
	})

	t.Run("a sign-out that fails says so", func(t *testing.T) {
		f := newOrgSSOFixture(t)
		f.verified(t)
		f.srv.Auth.Store = failingSessionStore{f.auth}
		got := f.want(t, http.StatusServiceUnavailable, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":true}`)
		if !strings.Contains(got, errSSOSignOutFailed.Error()) || !f.conn(t).Enforced {
			t.Errorf("requiring it: %s", got)
		}
		f.must(t, f.auth.AddMember(context.Background(), auth.TeamMember{TeamID: "web", UserID: f.dave.id, Role: auth.RoleEditor}))
		f.want(t, http.StatusNoContent, f.alice, http.MethodPost, "/api/organisation/invites", `{"teamId":"web"}`)
		got = f.want(t, http.StatusServiceUnavailable, f.carol, http.MethodPost, "/api/organisation/accept", `{"organisationId":"org-acme"}`)
		if !strings.Contains(got, errJoinSignOutFailed.Error()) {
			t.Errorf("joining: %s", got)
		}
		// The admin turning it on again is the retry, and it covers the team that joined.
		f.srv.Auth.Store = f.auth
		f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":true}`)
		signedIn(t, f, map[string]bool{"alice": true, "erin": true})
	})
}

func TestOrganisationSSOIsAudited(t *testing.T) {
	f := newOrgSSOFixture(t)
	row := func(action string, want map[string]any) {
		t.Helper()
		events := f.auditFor(t, "plat", action)
		if len(events) == 0 {
			t.Fatalf("no %s row", action)
		}
		e := events[0]
		if e.ObjectType != "organisation" || e.ObjectID != f.org || e.ActorUserID != f.alice.id || e.Outcome != store.AuditOutcomeSuccess {
			t.Errorf("%s row = %+v", action, e)
		}
		d := detailsOf(t, e)
		for k, v := range want {
			if d[k] != v {
				t.Errorf("%s: %s = %v, want %v", action, k, d[k], v)
			}
		}
	}
	f.verified(t)
	row(auditActionOrganisationSSOUpdate, map[string]any{"provider": "google", "domain": "acme.test", "enforced": false})
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":true}`)
	row(auditActionOrganisationSSOEnforce, map[string]any{"domain": "acme.test", "enforced": true})
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":false}`)
	row(auditActionOrganisationSSOEnforce, map[string]any{"enforced": false})
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/machine-sign-in", `{"days":3}`)
	row(auditActionOrganisationSSOMachineLimit, map[string]any{"old": 7.0, "new": 3.0})
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/machine-sign-in", `{"days":3}`)
	if n := len(f.auditFor(t, "plat", auditActionOrganisationSSOMachineLimit)); n != 1 {
		t.Errorf("setting the same limit again: %d rows, want 1", n)
	}
	f.want(t, http.StatusNoContent, f.alice, http.MethodDelete, "/api/organisation/sso", "")
	row(auditActionOrganisationSSORemove, map[string]any{"domain": "acme.test"})
	f.want(t, http.StatusNoContent, f.alice, http.MethodDelete, "/api/organisation/sso", "")
	if n := len(f.auditFor(t, "plat", auditActionOrganisationSSORemove)); n != 1 {
		t.Errorf("removing nothing: %d rows, want 1", n)
	}

	// A token's read, and a write its scope refuses.
	tok := f.mint(t, f.alice.sess, scopeTeamRead).Token
	if w := f.get("/api/v1/organisation/sso", tok); w.Code != http.StatusOK {
		t.Fatalf("read: %d %s", w.Code, w.Body)
	}
	if e := f.auditFor(t, "plat", "organisation.sso.read"); len(e) != 1 || !e[0].Read || e[0].ObjectType != "organisation" {
		t.Errorf("read rows = %+v", e)
	}
	f.send(http.MethodDelete, "/api/v1/organisation/sso", tok, "k1", "")
	if e := f.auditFor(t, "plat", auditActionOrganisationSSORemove); len(e) != 2 || e[0].Outcome != store.AuditOutcomeDenied {
		t.Errorf("refused removal rows = %+v", e)
	}
}

func TestTeamSSOIsManagedByTheOrganisation(t *testing.T) {
	f := newOrgSSOFixture(t)
	ctx := context.Background()
	const path = "/api/teams/data/sso"
	f.want(t, http.StatusOK, f.bob, http.MethodPut, path, `{"domain":"data.test"}`)
	f.verified(t)
	if got := f.want(t, http.StatusOK, f.bob, http.MethodGet, path, ""); strings.Contains(got, "managedBy") {
		t.Fatalf("a connection nobody requires manages the team: %s", got)
	}
	// Started before the organisation required its own, and finished after.
	f.srv.Auth.Google = googleOn("data.test")
	state, c := f.startTest(t, f.bob, path+"/verify")
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":true}`)
	f.bob.sess = f.signIn(t, f.bob.id, "data")

	var view ssoConnectionView
	f.must(t, json.Unmarshal([]byte(f.want(t, http.StatusOK, f.bob, http.MethodGet, path, "")), &view))
	if view.ManagedBy == nil || *view.ManagedBy != (orgTeamView{ID: f.org, Name: "Acme"}) || view.Domain != "data.test" {
		t.Fatalf("the team's answer = %+v, want its own domain and managedBy Acme", view)
	}
	// A team with none of its own is told too.
	view = ssoConnectionView{}
	f.must(t, json.Unmarshal([]byte(f.want(t, http.StatusOK, f.alice, http.MethodGet, "/api/teams/plat/sso", "")), &view))
	if view.ManagedBy == nil || view.Domain != "" {
		t.Fatalf("plat's answer = %+v, want managedBy and no domain", view)
	}

	tok := f.mint(t, f.bob.sess, scopeTeamRead, scopeTeamWrite).Token
	for i, r := range v1SSORoutes[1:] {
		body := strings.Replace(r.body, "saml", "google", 1)
		if got := f.want(t, http.StatusConflict, f.bob, r.method, path+r.suffix, body); !strings.Contains(got, errSSOManaged.Error()) {
			t.Errorf("%s%s: %s", r.method, r.suffix, got)
		}
		if w := f.send(r.method, "/api/v1/teams/data/sso"+r.suffix, tok, "m"+strconv.Itoa(i), body); w.Code != http.StatusConflict {
			t.Errorf("v1 %s%s: %d %s", r.method, r.suffix, w.Code, w.Body)
		}
	}
	f.want(t, http.StatusConflict, f.bob, http.MethodGet, path+"/verify", "")
	if w := f.finishTest(t, f.bob, state, c); w.Code != http.StatusConflict {
		t.Errorf("finishing the team's test: %d %s", w.Code, w.Body)
	}
	if own, err := f.auth.SSOConnectionByTeam(ctx, "data"); err != nil || own.HDDomain != "data.test" || own.VerifiedAt != nil {
		t.Errorf("the team's own connection = %+v, %v, want it untouched", own, err)
	}
	// Group mappings stay the team's to edit.
	f.want(t, http.StatusOK, f.bob, http.MethodPost, "/api/teams/data/groups", `{"name":"eng","idpGroupId":"eng@acme.test","ssoRole":"editor"}`)
	// dave edits in plat, which is still no answer to who may read it.
	f.dave.sess = f.signIn(t, f.dave.id, "plat")
	f.want(t, http.StatusForbidden, f.dave, http.MethodPut, "/api/teams/plat/sso", `{"domain":"x.test"}`)

	// The organisation's own screen says it is required, to members and to the teams it invites.
	required := func(p orgPerson, want bool) {
		t.Helper()
		var got struct {
			Organisation *struct {
				SSORequired *bool `json:"ssoRequired"`
			} `json:"organisation"`
			Invitations []struct {
				Name        string `json:"name"`
				SSORequired *bool  `json:"ssoRequired"`
			} `json:"invitations"`
		}
		f.must(t, json.Unmarshal([]byte(f.want(t, http.StatusOK, p, http.MethodGet, "/api/organisation", "")), &got))
		var flag *bool
		if got.Organisation != nil {
			flag = got.Organisation.SSORequired
		} else if len(got.Invitations) == 1 && got.Invitations[0].Name == "Acme" {
			flag = got.Invitations[0].SSORequired
		}
		if flag == nil || *flag != want {
			t.Errorf("ssoRequired = %v, want %v", flag, want)
		}
	}
	f.want(t, http.StatusNoContent, f.alice, http.MethodPost, "/api/organisation/invites", `{"teamId":"web"}`)
	required(f.bob, true)
	required(f.carol, true)

	// It is the team's again once the organisation stops requiring its own.
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/organisation/sso/enforced", `{"enforced":false}`)
	required(f.bob, false)
	required(f.carol, false)
	if got := f.want(t, http.StatusOK, f.bob, http.MethodPut, path+"/machine-sign-in", `{"days":5}`); strings.Contains(got, "managedBy") {
		t.Errorf("still managed: %s", got)
	}
}

func TestOrganisationRefusesASecondRequiredConnection(t *testing.T) {
	f := newOrgSSOFixture(t)
	ctx := context.Background()
	f.teamRequires(t, "plat", "plat.test")

	// Requiring: data is in the organisation beside plat.
	f.must(t, f.auth.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "data", Provider: auth.ProviderGoogle, HDDomain: "data.test"}))
	f.must(t, f.auth.VerifySSOConnection(ctx, "data", time.Now()))
	got := f.want(t, http.StatusConflict, f.bob, http.MethodPut, "/api/teams/data/sso/enforced", `{"enforced":true}`)
	if !strings.Contains(got, "Set single sign-on for the organisation instead") {
		t.Errorf("requiring a second: %s", got)
	}

	// Joining: web requires its own.
	f.teamRequires(t, "web", "web.test")
	f.want(t, http.StatusNoContent, f.alice, http.MethodPost, "/api/organisation/invites", `{"teamId":"web"}`)
	got = f.want(t, http.StatusConflict, f.carol, http.MethodPost, "/api/organisation/accept", `{"organisationId":"org-acme"}`)
	if !strings.Contains(got, "Set single sign-on for the organisation instead") {
		t.Errorf("joining with a second: %s", got)
	}
	if team, err := f.auth.GetTeam(ctx, "web"); err != nil || team.OrganisationID != nil {
		t.Errorf("web joined anyway: %+v, %v", team, err)
	}
	if e := f.auditFor(t, "web", auditActionOrganisationJoin); len(e) != 0 {
		t.Errorf("a refused join is in the trail as done: %+v", e)
	}

	// Doing what the message says clears the way.
	f.required(t)
	f.want(t, http.StatusNoContent, f.carol, http.MethodPost, "/api/organisation/accept", `{"organisationId":"org-acme"}`)
}

func TestSuperadminRemovesAnOrganisationsSSO(t *testing.T) {
	f := newOrgSSOFixture(t)
	f.srv.Auth.AdminEmails = map[string]bool{"root@ops.test": true}
	mkAdminUser(t, f.auth, "root@ops.test")
	root := orgPerson{sess: issueCookie(t, f.srv, f.auth, "root@ops.test").Value}
	const path = "/api/admin/organisations/org-acme/sso"

	team := func() adminTeam {
		t.Helper()
		var got adminTeam
		f.must(t, json.Unmarshal([]byte(f.want(t, http.StatusOK, root, http.MethodGet, "/api/admin/teams/data", "")), &got))
		return got
	}
	if o := team().Organisation; o == nil || o.ID != f.org || o.Name != "Acme" || o.SSO != nil {
		t.Fatalf("organisation = %+v, want Acme with no sign-on", o)
	}
	f.want(t, http.StatusNotFound, root, http.MethodDelete, path, "")
	f.required(t)
	if o := team().Organisation; o == nil || o.SSO == nil || *o.SSO != (adminTeamSSO{Domain: "acme.test", Enforced: true, Provider: "google", ProviderName: "Google"}) {
		t.Fatalf("organisation = %+v, want acme.test, required", o)
	}
	var outside adminTeam
	f.must(t, json.Unmarshal([]byte(f.want(t, http.StatusOK, root, http.MethodGet, "/api/admin/teams/web", "")), &outside))
	if outside.Organisation != nil {
		t.Errorf("web, in no organisation, shows %+v", outside.Organisation)
	}

	// The organisation's own admin has the ordinary route and not this one.
	f.want(t, http.StatusNotFound, f.alice, http.MethodDelete, path, "")
	if !f.conn(t).Enforced {
		t.Fatal("a refused removal changed the connection")
	}
	// The way back in can't rest on the provider still being set up.
	f.srv.Auth.Google = nil
	f.want(t, http.StatusOK, root, http.MethodDelete, path, "")
	if _, err := f.auth.SSOConnectionByOrganisation(context.Background(), f.org); !errors.Is(err, auth.ErrSSONotConfigured) {
		t.Fatalf("the connection survived: %v", err)
	}
	// Each team whose sign-in changed has the row in its own trail.
	for _, id := range []string{"plat", "data"} {
		e := f.auditFor(t, id, auditActionAdminSSOOverride)
		if len(e) != 1 || e[0].ActorEmail != "root@ops.test" || e[0].ObjectType != "organisation" || e[0].ObjectID != f.org {
			t.Fatalf("%s's rows = %+v", id, e)
		}
		if d := detailsOf(t, e[0]); d["domain"] != "acme.test" || d["enforced"] != true {
			t.Errorf("%s's details = %v", id, d)
		}
	}

	// Once every team has left there is no team's trail to write to, so the row is in the superadmin's.
	f.srv.Auth.Google = googleOn("acme.test")
	f.required(t)
	for _, id := range []string{"plat", "data"} {
		f.must(t, f.auth.LeaveOrganisation(context.Background(), id))
	}
	f.want(t, http.StatusOK, root, http.MethodDelete, path, "")
	admin, err := f.auth.UserByEmail(context.Background(), "root@ops.test")
	f.must(t, err)
	if e := f.auditFor(t, admin.ID, auditActionAdminSSOOverride); len(e) != 1 || e[0].ObjectID != f.org {
		t.Errorf("the superadmin's rows = %+v", e)
	}
}
