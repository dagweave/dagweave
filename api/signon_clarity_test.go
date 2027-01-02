package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/crewjam/saml"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/mailer"
	"golang.org/x/oauth2"
)

func TestInviteLookupNamesTheRequiredSignOn(t *testing.T) {
	ctx := context.Background()
	for _, provider := range []string{auth.ProviderGoogle, auth.ProviderOIDC, auth.ProviderSAML, auth.ProviderGitHub} {
		t.Run(provider, func(t *testing.T) {
			s, as, _, _ := letInServer(t)
			_, mailed := twoLinkInvite(t, as, "mate@example.com")
			if got := lookup(t, s, mailed).SSO; got != nil {
				t.Fatalf("no connection: %+v", got)
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", Provider: provider, HDDomain: "acme"}))
			must(as.VerifySSOConnection(ctx, "acme", time.Now()))
			if got := lookup(t, s, mailed).SSO; got != nil {
				t.Fatalf("not required: %+v", got)
			}
			must(as.SetSSOEnforced(ctx, "acme", true))
			want := inviteSSO{Provider: provider}
			if provider == auth.ProviderGitHub {
				want.Org = "acme"
			}
			// No account yet.
			if got := lookup(t, s, mailed).SSO; got == nil || *got != want {
				t.Fatalf("required, no account: %+v, want %+v", got, want)
			}
		})
	}
}

// An account that the rule doesn't bind keeps its password, so the page keeps its form.
func TestInviteLookupForAnAccountAsksOnlyThoseBound(t *testing.T) {
	ctx := context.Background()
	for email, bound := range map[string]bool{"in@acme.test": true, "out@else.test": false} {
		s, as, _, _ := letInServer(t)
		_, mailed := twoLinkInvite(t, as, email)
		mkAdminUser(t, as, email)
		if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", Provider: auth.ProviderOIDC, HDDomain: "acme.test"}); err != nil {
			t.Fatal(err)
		}
		if err := as.VerifySSOConnection(ctx, "acme", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := as.SetSSOEnforced(ctx, "acme", true); err != nil {
			t.Fatal(err)
		}
		v := lookup(t, s, mailed)
		if !v.Account || (v.SSO != nil) != bound {
			t.Errorf("%s: account %v sso %+v, want bound %v", email, v.Account, v.SSO, bound)
		}
	}
}

func TestInviteLookupSeesTheOrganisationsRule(t *testing.T) {
	f := newOrgSSOFixture(t)
	_, mailed := twoLinkInvite(t, f.auth, "new@acme.test")
	inv, err := f.auth.InviteByHash(context.Background(), auth.HashToken(mailed))
	f.must(t, err)
	// The fixture's organisation holds plat, not acme, so the invite has to be on plat.
	token, _ := auth.NewInviteToken()
	inv.ID, inv.TeamID, inv.TokenHash, inv.MailTokenHash = "", "plat", auth.HashToken(token), ""
	_, err = f.auth.CreateInvite(context.Background(), inv)
	f.must(t, err)
	f.required(t)
	if got := lookup(t, f.srv, token).SSO; got == nil || got.Provider != auth.ProviderGoogle {
		t.Fatalf("organisation rule: %+v", got)
	}
}

func TestConfigSaysWhetherEmailCanBeSent(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*Server)
		want bool
	}{
		"mail on":          {func(*Server) {}, true},
		"console":          {func(s *Server) { s.Auth.Mailer = &mailer.ConsoleMailer{} }, false},
		"verification off": {func(s *Server) { s.Auth.EmailVerification = false }, false},
		"no mailer":        {func(s *Server) { s.Auth.Mailer = nil }, false},
	} {
		s, _, _, _ := letInServer(t)
		c.set(s)
		w := do(t, s, http.MethodGet, "/api/config", "", nil)
		var got map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if got["emailSetUp"] != c.want {
			t.Errorf("%s: emailSetUp %v, want %v", name, got["emailSetUp"], c.want)
		}
	}
}

type signedOutBody struct {
	SignedOut *signedOutView `json:"signedOut"`
}

func meSignedOut(t *testing.T, s *Server, session string) *signedOutView {
	t.Helper()
	w := do(t, s, http.MethodGet, "/api/auth/me", "", &http.Cookie{Name: sessionCookie, Value: session})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("me: %d %s", w.Code, w.Body)
	}
	var b signedOutBody
	_ = json.Unmarshal(w.Body.Bytes(), &b)
	return b.SignedOut
}

func TestMeSaysRequiredSignOnEndedTheSession(t *testing.T) {
	t.Run("organisation", func(t *testing.T) {
		f := newOrgSSOFixture(t)
		loggedOut := f.signIn(t, f.dave.id, "plat")
		f.want(t, http.StatusOK, orgPerson{id: f.dave.id, sess: loggedOut}, http.MethodPost, "/api/auth/logout", "")
		f.required(t)
		want := signedOutView{Provider: auth.ProviderGoogle, Organisation: true}
		if got := meSignedOut(t, f.srv, f.dave.sess); got == nil || *got != want {
			t.Fatalf("dave: %+v, want %+v", got, want)
		}
		for name, session := range map[string]string{"logged out": loggedOut, "unknown": "nonsense"} {
			if got := meSignedOut(t, f.srv, session); got != nil {
				t.Errorf("%s: %+v", name, got)
			}
		}
	})
	t.Run("team", func(t *testing.T) {
		f := newOrgSSOFixture(t)
		f.teamRequiresByAPI(t)
		want := signedOutView{Provider: auth.ProviderGoogle}
		if got := meSignedOut(t, f.srv, f.dave.sess); got == nil || *got != want {
			t.Fatalf("dave: %+v, want %+v", got, want)
		}
	})
}

// teamRequiresByAPI turns plat's own rule on through the route that signs people out.
func (f *orgSSOFixture) teamRequiresByAPI(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	f.must(t, f.auth.CreateTeam(ctx, auth.Team{ID: "solo", Name: "Solo"}))
	f.must(t, f.auth.AddMember(ctx, auth.TeamMember{TeamID: "solo", UserID: f.alice.id, Role: auth.RoleOwner}))
	f.must(t, f.auth.AddMember(ctx, auth.TeamMember{TeamID: "solo", UserID: f.dave.id, Role: auth.RoleEditor}))
	f.must(t, f.auth.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "solo", HDDomain: "acme.test"}))
	f.must(t, f.auth.VerifySSOConnection(ctx, "solo", time.Now()))
	f.want(t, http.StatusOK, f.alice, http.MethodPut, "/api/teams/solo/sso/enforced", `{"enforced":true}`)
}

func TestSSOProvidersListTheirRedirectAddresses(t *testing.T) {
	s, _, _ := auditedAdminServer(t)
	s.Auth.Google = NewGoogleOAuth("id", "secret", "https://app.test/api/auth/google/callback")
	s.Auth.GitHub = NewGitHubOAuth("id", "secret", "https://app.test/api/auth/github/callback")
	s.Auth.OIDC = &oidcProvider{cfg: &oauth2.Config{RedirectURL: "https://app.test/api/auth/oidc/callback"},
		verify: &oauth2.Config{RedirectURL: "https://app.test/api/auth/oidc/verify/callback"}}
	newSAMLTest(t, s)
	got := map[string][]string{}
	for _, p := range s.ssoProviders() {
		got[p.ID] = p.Redirects
	}
	for id, want := range map[string][]string{
		auth.ProviderGoogle: {"https://app.test/api/auth/google/callback", "https://app.test/api/auth/sso/verify/callback"},
		auth.ProviderOIDC:   {"https://app.test/api/auth/oidc/callback", "https://app.test/api/auth/oidc/verify/callback"},
		auth.ProviderSAML:   {"https://app.test/api/auth/saml/acs", "https://app.test/api/auth/saml/metadata"},
		auth.ProviderGitHub: {"https://app.test/api/auth/github/callback"},
	} {
		if id == auth.ProviderGitHub && !s.githubOrgOn() {
			continue
		}
		if !slices.Equal(got[id], want) {
			t.Errorf("%s: %v, want %v", id, got[id], want)
		}
	}
}

var ssoResultAttr = regexp.MustCompile(`data-key="([^"]*)" data-result="([^"]*)"`)

func TestSSOTestPageHandsTheReasonToThePane(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	ctx := context.Background()
	alice, err := as.UserByEmail(ctx, "alice@test")
	if err != nil {
		t.Fatal(err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: alice.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatal(err)
	}
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "alice@test", HDDomain: "acme.co.uk"}); err != nil {
		t.Fatal(err)
	}
	cookie := issueCookie(t, s, as, "alice@test")
	s.Auth.Google = googleOn("acme.co.uk")

	finish := func(query string, forge bool) (int, string, string, string) {
		t.Helper()
		start := do(t, s, http.MethodGet, "/api/teams/alice@test/sso/verify", "", cookie)
		loc, _ := url.Parse(start.Header().Get("Location"))
		var verify *http.Cookie
		for _, c := range start.Result().Cookies() {
			if strings.HasSuffix(c.Name, ssoVerifyCookie) {
				verify = c
			}
		}
		state := loc.Query().Get("state")
		if forge {
			state = "forged"
		}
		r := httptest.NewRequest(http.MethodGet, "/api/auth/sso/verify/callback?state="+url.QueryEscape(state)+query, nil)
		r.Header.Set("Accept", "text/html")
		r.AddCookie(cookie)
		r.AddCookie(verify)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		m := ssoResultAttr.FindStringSubmatch(w.Body.String())
		if m == nil {
			return w.Code, "", "", w.Body.String()
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "'sha256-") {
			t.Errorf("the page's script is blocked: %s", w.Header().Get("Content-Security-Policy"))
		}
		return w.Code, html.UnescapeString(m[1]), html.UnescapeString(m[2]), w.Body.String()
	}
	errq := func(code, desc string) string {
		return "&" + url.Values{"error": {code}, "error_description": {desc}}.Encode()
	}

	code, key, result, _ := finish(errq("invalid_request", "Unregistered <redirect_uri>"), false)
	if code != http.StatusBadRequest || key != "dagweave-sso-test:alice@test" || result != "Google Workspace said \"Unregistered <redirect_uri>\"" {
		t.Errorf("provider error: %d %q %q", code, key, result)
	}
	if _, _, result, _ := finish(errq("access_denied", ""), false); result != "Google Workspace said \"access_denied\"" {
		t.Errorf("no description: %q", result)
	}
	if _, _, result, _ := finish(errq("access_denied", " \u0000\u202e\n "), false); result != "Google Workspace said \"access_denied\"" {
		t.Errorf("only control characters: %q", result)
	}
	if _, _, result, _ := finish(errq("x", "a\x00b\u202ec\r\nd"), false); result != "Google Workspace said \"abcd\"" {
		t.Errorf("control characters: %q", result)
	}
	if _, _, result, _ := finish(errq(" \u202e\u0000 ", "\n"), false); result != "Google Workspace refused the sign-in." {
		t.Errorf("nothing left to quote: %q", result)
	}
	_, _, result, _ = finish(errq("x", strings.Repeat("é", 500)), false)
	if n := strings.Count(result, "é"); n != 200 || !utf8.ValidString(result) {
		t.Errorf("long text: %d characters", n)
	}
	if _, _, result, body := finish(errq("x", "planted"), true); result != "" || strings.Contains(body, "planted") {
		t.Errorf("text taken without a matching state: %q", body)
	}
	if _, _, result, _ := finish("", false); result != "" {
		t.Errorf("no code and no error: %q", result)
	}
	s.Auth.Google = googleOn("globex.example")
	if _, _, result, _ := finish("&code=abc", false); result != errSSODomainMismatch.Error() {
		t.Errorf("mismatch: %q", result)
	}
	s.Auth.Google = googleOn("acme.co.uk")
	code, key, result, body := finish("&code=abc", false)
	if code != http.StatusOK || key != "" || !strings.Contains(body, "dagweave-sso-test:alice@test") {
		t.Errorf("success must clear the kept reason: %d %q %q %s", code, key, result, body)
	}
}

// startSSOTest begins a team's test sign-in and returns where the provider was sent and the cookie naming the team.
func startSSOTest(t *testing.T, s *Server, owner *http.Cookie) (string, *http.Cookie) {
	t.Helper()
	w := do(t, s, http.MethodGet, "/api/teams/alice@test/sso/verify", "", owner)
	var verify *http.Cookie
	for _, c := range w.Result().Cookies() {
		if strings.HasSuffix(c.Name, ssoVerifyCookie) {
			verify = c
		}
	}
	if w.Code != http.StatusFound || verify == nil {
		t.Fatalf("start verify: %d %s", w.Code, w.Body)
	}
	return w.Header().Get("Location"), verify
}

// paneReason is what the callback page leaves for the settings pane, following it as the browser would.
func paneReason(t *testing.T, s *Server, path string, cookies ...*http.Cookie) (string, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set("Accept", "text/html")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	m := ssoResultAttr.FindStringSubmatch(w.Body.String())
	if m == nil {
		return "", w.Body.String()
	}
	return html.UnescapeString(m[1]), html.UnescapeString(m[2])
}

func ssoTestOwner(t *testing.T) (*Server, *auth.MemoryStore, *http.Cookie) {
	t.Helper()
	s, as, _ := auditedAdminServer(t)
	alice, err := as.UserByEmail(context.Background(), "alice@test")
	if err != nil {
		t.Fatal(err)
	}
	if err := as.AddMember(context.Background(), auth.TeamMember{TeamID: "alice@test", UserID: alice.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatal(err)
	}
	return s, as, issueCookie(t, s, as, "alice@test")
}

func TestSSOTestPageKeepsASAMLFailure(t *testing.T) {
	s, _, owner := ssoTestOwner(t)
	sessions, idpTrip := newSAMLTest(t, s)
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"saml","domain":"acme.co.uk"}`, owner); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	run := func(person *saml.Session, tamper bool) (string, string) {
		t.Helper()
		sessions.session = person
		location, verify := startSSOTest(t, s, owner)
		form := idpTrip(location)
		if tamper {
			form.Set("SAMLResponse", base64.StdEncoding.EncodeToString([]byte("<nonsense/>")))
		}
		acs := postACS(s, form)
		if acs.Code != http.StatusSeeOther {
			t.Fatalf("verify ACS: %d %s", acs.Code, acs.Body)
		}
		return paneReason(t, s, acs.Header().Get("Location"), owner, verify)
	}
	key, result := run(samlPerson("it", "it@acme.co.uk"), true)
	if key != "dagweave-sso-test:alice@test" || result != "Dagweave couldn't accept the response from Keycloak." {
		t.Errorf("a refused response: %q %q", key, result)
	}
	key, result = run(samlPerson("it", "it@globex.example"), false)
	if key != "dagweave-sso-test:alice@test" || result != errSSODomainMismatch.Error() {
		t.Errorf("another domain: %q %q", key, result)
	}
}

func TestSSOTestPageKeepsAGitHubFailure(t *testing.T) {
	s, _, owner := ssoTestOwner(t)
	s.Auth.GitHub = fakeGitHubOrg{claims: githubOrgClaims{Sub: "1", Email: "a@x.test"}}
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"github","domain":"acme"}`, owner); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	run := func(query string) (string, string) {
		t.Helper()
		location, verify := startSSOTest(t, s, owner)
		loc, err := url.Parse(location)
		if err != nil {
			t.Fatal(err)
		}
		return paneReason(t, s, "/api/auth/github/callback/verify?state="+url.QueryEscape(loc.Query().Get("state"))+query, owner, verify)
	}
	if key, result := run("&error=access_denied"); key != "dagweave-sso-test:alice@test" || result != "GitHub organisation said \"access_denied\"" {
		t.Errorf("refused at GitHub: %q %q", key, result)
	}
	if key, result := run("&code=abc"); key != "dagweave-sso-test:alice@test" || result == "" {
		t.Errorf("not a member: %q %q", key, result)
	}
	s.Auth.GitHub = uncheckableGitHubOrg{}
	if key, result := run("&code=abc"); key != "dagweave-sso-test:alice@test" || !strings.HasSuffix(result, "couldn't check the sign-in: github: acme has not approved this app") {
		t.Errorf("membership unreadable: %q %q", key, result)
	}
}

// uncheckableGitHubOrg signs people in, but can't read whether they are members.
type uncheckableGitHubOrg struct{ fakeGitHubOrg }

func (uncheckableGitHubOrg) orgClaims(context.Context, string, string, bool) (githubOrgClaims, error) {
	return githubOrgClaims{}, errors.New("github: acme has not approved this app")
}
