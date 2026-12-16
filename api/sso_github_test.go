// GitHub organisation sign-in: the real provider against a fake GitHub API, and
// the team path through the handlers (connect an org, prove it, map a GitHub
// team, enforce) with the provider seam faked.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"golang.org/x/oauth2"
)

// fakeGitHub answers the four GitHub calls an org sign-in makes. members maps a bearer token to its state in acme.
func fakeGitHubOrgAPI(t *testing.T, members map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") == "bad" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"error":"bad_verification_code"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": r.Form.Get("code"), "token_type": "bearer"})
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id": 4242}`))
	})
	mux.HandleFunc("GET /user/emails", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"email":"x@elsewhere.test","primary":false,"verified":true},{"email":"carol@gh.test","primary":true,"verified":true}]`))
	})
	mux.HandleFunc("GET /user/memberships/orgs/{org}", func(w http.ResponseWriter, r *http.Request) {
		state, ok := members[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok || r.PathValue("org") != "acme" {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"state":"` + state + `"}`))
	})
	// Two pages, to prove the second is read; another org's team has to be ignored.
	mux.HandleFunc("GET /user/teams", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(`[{"slug":"Platform","organization":{"login":"Acme"}}]`))
			return
		}
		var page []string
		for i := 0; i < 100; i++ {
			page = append(page, `{"slug":"other-`+string(rune('a'+i%26))+`","organization":{"login":"globex"}}`)
		}
		_, _ = w.Write([]byte("[" + strings.Join(page, ",") + "]"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestGitHubOrgProviderAgainstFakeGitHub(t *testing.T) {
	gh := fakeGitHubOrgAPI(t, map[string]string{"member": "active", "invited": "pending"})
	p := NewGitHubOAuth("id", "secret", "https://app.test/api/auth/github/callback").(*githubProvider)
	for _, c := range []*oauth2.Config{p.cfg, p.verify} {
		c.Endpoint = oauth2.Endpoint{AuthURL: gh.URL + "/login/oauth/authorize", TokenURL: gh.URL + "/login/oauth/access_token"}
	}
	p.apiBase = gh.URL
	ctx := context.Background()

	// The personal sign-in keeps its narrow scopes; only the org routes ask to read membership.
	login, _ := url.Parse(p.AuthCodeURL("st"))
	if strings.Contains(login.Query().Get("scope"), "read:org") {
		t.Fatalf("a personal sign-in asks for read:org: %s", login)
	}
	org, _ := url.Parse(p.OrgAuthCodeURL("st"))
	if !strings.Contains(org.Query().Get("scope"), "read:org") || org.Query().Get("redirect_uri") != "https://app.test/api/auth/github/callback" {
		t.Fatalf("org authorize URL %s", org)
	}
	verify, _ := url.Parse(p.VerifyAuthCodeURL("st"))
	if !strings.Contains(verify.Query().Get("scope"), "read:org") || verify.Query().Get("redirect_uri") != "https://app.test/api/auth/github/callback/verify" {
		t.Fatalf("verify authorize URL %s", verify)
	}

	c, err := p.orgClaims(ctx, "member", "Acme", false)
	if err != nil || !c.Member || c.Sub != "4242" || c.Email != "carol@gh.test" {
		t.Fatalf("a member: %+v, %v", c, err)
	}
	if len(c.Teams) != 1 || c.Teams[0] != "platform" {
		t.Fatalf("teams read as %v, want only acme's, lowercased, from both pages", c.Teams)
	}
	// A pending invitation is not membership, and neither is an account GitHub has never heard of in the org.
	for _, code := range []string{"invited", "stranger"} {
		c, err := p.orgClaims(ctx, code, "acme", false)
		if err != nil || c.Member || len(c.Teams) != 0 {
			t.Errorf("%s read as %+v, %v", code, c, err)
		}
	}
	if _, err := p.orgClaims(ctx, "bad", "acme", false); err == nil {
		t.Fatal("a refused code exchange signed somebody in")
	}
}

// fakeGitHubOrg is the provider seam with the answer a test wants.
type fakeGitHubOrg struct{ claims githubOrgClaims }

const (
	ghLoginCallback  = "https://app.test/api/auth/github/callback"
	ghVerifyCallback = "https://app.test/api/auth/github/callback/verify"
)

func (f fakeGitHubOrg) AuthCodeURL(state string) string { return "https://gh.test/auth?state=" + state }
func (f fakeGitHubOrg) OrgAuthCodeURL(state string) string {
	return "https://gh.test/auth?scope=read:org&redirect_uri=" + url.QueryEscape(ghLoginCallback) + "&state=" + url.QueryEscape(state)
}
func (f fakeGitHubOrg) VerifyAuthCodeURL(state string) string {
	return "https://gh.test/auth?scope=read:org&redirect_uri=" + url.QueryEscape(ghVerifyCallback) + "&state=" + url.QueryEscape(state)
}
func (f fakeGitHubOrg) Identity(context.Context, string) (string, string, error) {
	return f.claims.Sub, f.claims.Email, nil
}
func (f fakeGitHubOrg) orgClaims(context.Context, string, string, bool) (githubOrgClaims, error) {
	return f.claims, nil
}

func TestGitHubOrgTeamSetupThroughEnforcement(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	ctx := context.Background()
	s.Auth.SignupClosed = true
	alice, err := as.UserByEmail(ctx, "alice@test")
	if err != nil {
		t.Fatal(err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: alice.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatalf("membership: %v", err)
	}
	owner := issueCookie(t, s, as, "alice@test")
	// The org cookie the login route sets, which the callback reads back.
	orgSignIn := func(c githubOrgClaims, org string) *httptest.ResponseRecorder {
		t.Helper()
		s.Auth.GitHub = fakeGitHubOrg{claims: c}
		return doWith(t, s, "/api/auth/github/callback?state=st&code=abc",
			&http.Cookie{Name: s.oauthStateCookieName(auth.ProviderGitHub), Value: "st"},
			&http.Cookie{Name: s.oauthOrgCookieName(), Value: org})
	}
	s.Auth.GitHub = fakeGitHubOrg{}

	// Only an organisation name is a connection, and a directory account has no meaning for it.
	for _, body := range []string{
		`{"provider":"github","domain":"acme.co.uk"}`,
		`{"provider":"github","domain":"-acme"}`,
		`{"provider":"github","domain":"acme","adminSubject":"it@acme"}`,
	} {
		if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", body, owner); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d, body %s", body, w.Code, w.Body)
		}
	}
	w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"github","domain":"Acme"}`, owner)
	var view ssoConnectionView
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Provider != auth.ProviderGitHub || view.Domain != "acme" {
		t.Fatalf("save: status %d, body %s", w.Code, w.Body)
	}
	if len(view.Providers) != 1 || view.Providers[0].ID != auth.ProviderGitHub {
		t.Fatalf("the pane is offered %+v", view.Providers)
	}

	// The check: somebody outside the org proves nothing, an active member stamps it and leaves their teams.
	verify := func(c githubOrgClaims) int {
		t.Helper()
		s.Auth.GitHub = fakeGitHubOrg{claims: c}
		w := do(t, s, http.MethodGet, "/api/teams/alice@test/sso/verify", "", owner)
		loc, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || loc.Query().Get("redirect_uri") != ghVerifyCallback {
			t.Fatalf("start verify: status %d, location %s", w.Code, loc)
		}
		var vc *http.Cookie
		for _, c := range w.Result().Cookies() {
			if strings.HasSuffix(c.Name, ssoVerifyCookie) {
				vc = c
			}
		}
		return doWith(t, s, "/api/auth/github/callback/verify?state="+url.QueryEscape(loc.Query().Get("state"))+"&code=abc", owner, vc).Code
	}
	if code := verify(githubOrgClaims{Sub: "1", Email: "a@x.test", Member: false}); code != http.StatusBadRequest {
		t.Fatalf("a non-member verified the org: status %d", code)
	}
	if code := verify(githubOrgClaims{Sub: "1", Email: "a@x.test", Member: true, Teams: []string{"platform", "docs"}}); code != http.StatusOK {
		t.Fatalf("a member was refused: status %d", code)
	}
	w = do(t, s, http.MethodGet, "/api/teams/alice@test/sso", "", owner)
	view = ssoConnectionView{}
	_ = json.Unmarshal(w.Body.Bytes(), &view)
	if !view.Verified || strings.Join(view.TestGroups, ",") != "platform,docs" {
		t.Fatalf("after the check: %s", w.Body)
	}

	if w := do(t, s, http.MethodPost, "/api/teams/alice@test/groups", `{"name":"Platform","idpGroupId":"platform","ssoRole":"editor"}`, owner); w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("map a team: status %d, body %s", w.Code, w.Body)
	}
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso/enforced", `{"enforced":true}`, owner); w.Code != http.StatusOK {
		t.Fatalf("enforce: status %d, body %s", w.Code, w.Body)
	}

	// Signup is closed, but a mapped GitHub team is the team letting carol in, as an editor.
	if w := orgSignIn(githubOrgClaims{Sub: "11", Email: "carol@gh.test", Member: true, Teams: []string{"platform"}}, "acme"); w.Code != http.StatusFound {
		t.Fatalf("a mapped team was refused: status %d, body %s", w.Code, w.Body)
	}
	carol, err := as.UserByEmail(ctx, "carol@gh.test")
	if err != nil {
		t.Fatalf("no account for carol: %v", err)
	}
	role := func() string {
		members, _ := as.ListMembers(ctx, "alice@test")
		for _, m := range members {
			if m.UserID == carol.ID {
				return m.Role.String()
			}
		}
		return ""
	}
	if role() != auth.RoleEditor.String() {
		t.Fatalf("carol is %q, want editor", role())
	}

	// An org member in no mapped team gets nothing on a closed deployment, and a stranger gets nothing anywhere.
	if w := orgSignIn(githubOrgClaims{Sub: "12", Email: "dave@gh.test", Member: true, Teams: []string{"docs"}}, "acme"); w.Code != http.StatusForbidden {
		t.Fatalf("an unmapped team got in: status %d", w.Code)
	}
	if w := orgSignIn(githubOrgClaims{Sub: "11", Email: "carol@gh.test", Member: false}, "acme"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "acme") {
		t.Fatalf("a non-member signed in: status %d, body %s", w.Code, w.Body)
	}
	if role() != auth.RoleEditor.String() {
		t.Fatalf("a refused sign-in moved carol to %q", role())
	}
	// An org nobody connected is not a way in.
	if w := orgSignIn(githubOrgClaims{Sub: "11", Email: "carol@gh.test", Member: true}, "globex"); w.Code != http.StatusForbidden {
		t.Fatalf("an unconnected org: status %d", w.Code)
	}

	// Erin had a password account first. Once the org has put her in a team she is org-managed: a password and a plain GitHub sign-in are refused, naming the way in.
	mkAdminUser(t, as, "erin@gh.test")
	if w := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"erin@gh.test","password":"correct-horse"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("erin's password before the org knew her: status %d", w.Code)
	}
	if w := orgSignIn(githubOrgClaims{Sub: "13", Email: "erin@gh.test", Member: true, Teams: []string{"platform"}}, "acme"); w.Code != http.StatusFound {
		t.Fatalf("erin's org sign-in: status %d, body %s", w.Code, w.Body)
	}
	if w := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"erin@gh.test","password":"correct-horse"}`, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "GitHub") {
		t.Fatalf("password for an org-managed member: status %d, body %s", w.Code, w.Body)
	}
	if w := orgSignIn(githubOrgClaims{Sub: "13", Email: "erin@gh.test"}, ""); w.Code != http.StatusForbidden {
		t.Fatalf("a plain GitHub sign-in for an org-managed member: status %d", w.Code)
	}

	// Leaving the team on GitHub takes carol out of the dagweave team at her next org sign-in.
	if w := orgSignIn(githubOrgClaims{Sub: "11", Email: "carol@gh.test", Member: true, Teams: []string{"docs"}}, "acme"); w.Code != http.StatusFound {
		t.Fatalf("carol's second sign-in: status %d", w.Code)
	}
	if role() != "" {
		t.Fatalf("carol left the GitHub team and is still a %s", role())
	}

	// The login route asks for membership only when told which org, and refuses a name that is not one.
	s.Auth.GitHub = fakeGitHubOrg{}
	w = do(t, s, http.MethodGet, "/api/auth/github?org=acme", "", nil)
	if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.Contains(loc, "read:org") {
		t.Fatalf("org login: status %d, location %s", w.Code, loc)
	}
	w = do(t, s, http.MethodGet, "/api/auth/github", "", nil)
	if loc := w.Header().Get("Location"); strings.Contains(loc, "read:org") {
		t.Fatalf("personal login asked for read:org: %s", loc)
	}
	if w := do(t, s, http.MethodGet, "/api/auth/github?org=a/b", "", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("a bad org name: status %d", w.Code)
	}
}
