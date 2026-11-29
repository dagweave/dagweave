// Generic OpenID Connect: the ID token checks, discovery against a live fake
// issuer, and the whole team path through the handlers: choose the provider,
// prove the domain with a test sign-in that shows its groups, map one, enforce,
// and watch a mapped group let somebody in while an unmapped one does not.
package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// unsignedJWT is a token the way it comes off a TLS exchange: the signature is not read, so any will do.
func unsignedJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	b, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(b) + ".sig"
}

func TestParseIDTokenChecksItWasMeantForUs(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	good := func() map[string]any {
		return map[string]any{
			"iss": "https://idp.test", "aud": []any{"dw", "other"}, "exp": float64(now.Unix() + 300),
			"sub": "u1", "email": "carol@acme.co.uk", "email_verified": true, "groups": []any{"Engineers", 7},
		}
	}
	c, err := parseIDToken(unsignedJWT(t, good()), "https://idp.test", "dw", "groups", now)
	if err != nil {
		t.Fatalf("a good token was refused: %v", err)
	}
	if c.Sub != "u1" || c.Email != "carol@acme.co.uk" || len(c.Groups) != 1 || c.Groups[0] != "Engineers" {
		t.Fatalf("claims read as %+v", c)
	}
	for name, mutate := range map[string]func(map[string]any){
		"another issuer":  func(m map[string]any) { m["iss"] = "https://evil.test" },
		"another client":  func(m map[string]any) { m["aud"] = "someone-else" },
		"expired":         func(m map[string]any) { m["exp"] = float64(now.Unix() - 120) },
		"no subject":      func(m map[string]any) { delete(m, "sub") },
		"no expiry claim": func(m map[string]any) { delete(m, "exp") },
	} {
		m := good()
		mutate(m)
		if _, err := parseIDToken(unsignedJWT(t, m), "https://idp.test", "dw", "groups", now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// An explicit false withholds the address, so the linker refuses it; Entra sends no flag at all and is trusted.
	m := good()
	m["email_verified"] = false
	if c, _ := parseIDToken(unsignedJWT(t, m), "https://idp.test", "dw", "groups", now); c.Email != "" {
		t.Errorf("an unverified address came through as %q", c.Email)
	}
	m = good()
	delete(m, "email_verified")
	m["roles"] = "admins"
	if c, _ := parseIDToken(unsignedJWT(t, m), "https://idp.test", "dw", "roles", now); c.Email == "" || len(c.Groups) != 1 || c.Groups[0] != "admins" {
		t.Errorf("no email_verified, or a single-string group claim, read as %+v", c)
	}
}

// TestNewOIDCAgainstAnIssuer runs the real provider against a fake issuer: discovery, the authorize URL, the code exchange.
func TestNewOIDCAgainstAnIssuer(t *testing.T) {
	var issuer string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": issuer, "authorization_endpoint": issuer + "/auth", "token_endpoint": issuer + "/token",
		})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "good" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "token_type": "Bearer",
			"id_token": unsignedJWT(t, map[string]any{
				"iss": issuer, "aud": "dw", "exp": float64(time.Now().Add(time.Hour).Unix()),
				"sub": "u1", "email": "carol@acme.co.uk", "groups": []any{"Engineers"},
				// The redirect the exchange named, echoed so the test can see the verify client used its own.
				"redirect": r.Form.Get("redirect_uri"),
			}),
		})
	})
	idp := httptest.NewServer(mux)
	defer idp.Close()
	issuer = idp.URL

	p, err := NewOIDC(context.Background(), OIDCConfig{Issuer: issuer, ClientID: "dw", ClientSecret: "s", RedirectURL: "https://app.test/api/auth/oidc/callback", Name: "Okta"})
	if err != nil {
		t.Fatalf("NewOIDC: %v", err)
	}
	auth, _ := url.Parse(p.AuthCodeURL("st"))
	if auth.Path != "/auth" || auth.Query().Get("redirect_uri") != "https://app.test/api/auth/oidc/callback" || !strings.Contains(auth.Query().Get("scope"), "openid") {
		t.Fatalf("authorize URL %s", auth)
	}
	verify, _ := url.Parse(p.(ssoVerifyProvider).VerifyAuthCodeURL("st"))
	if got := verify.Query().Get("redirect_uri"); got != "https://app.test/api/auth/oidc/verify/callback" {
		t.Fatalf("verification redirect_uri is %q", got)
	}
	c, err := p.(oidcClaimer).loginClaims(context.Background(), "good")
	if err != nil || c.Email != "carol@acme.co.uk" || len(c.Groups) != 1 {
		t.Fatalf("loginClaims: %+v, %v", c, err)
	}
	if _, err := p.(oidcClaimer).loginClaims(context.Background(), "bad"); err == nil {
		t.Fatal("a refused exchange signed somebody in")
	}

	// Discovery naming another issuer is a mix-up, and refused at boot.
	issuer = "https://elsewhere.test"
	if _, err := NewOIDC(context.Background(), OIDCConfig{Issuer: idp.URL, ClientID: "dw"}); err == nil {
		t.Fatal("discovery for another issuer was accepted")
	}
}

// fakeOIDC is the provider seam with the claims a test wants to come back.
type fakeOIDC struct{ claims oidcClaims }

const (
	oidcLoginCallback  = "https://app.test/api/auth/oidc/callback"
	oidcVerifyCallback = "https://app.test/api/auth/oidc/verify/callback"
)

func (f fakeOIDC) AuthCodeURL(state string) string {
	return "https://idp.test/auth?redirect_uri=" + url.QueryEscape(oidcLoginCallback) + "&state=" + url.QueryEscape(state)
}
func (f fakeOIDC) VerifyAuthCodeURL(state string) string {
	return "https://idp.test/auth?redirect_uri=" + url.QueryEscape(oidcVerifyCallback) + "&state=" + url.QueryEscape(state)
}
func (f fakeOIDC) Identity(context.Context, string) (string, string, error) {
	return f.claims.Sub, f.claims.Email, nil
}
func (f fakeOIDC) loginClaims(context.Context, string) (oidcClaims, error)  { return f.claims, nil }
func (f fakeOIDC) verifyClaims(context.Context, string) (oidcClaims, error) { return f.claims, nil }
func (f fakeOIDC) displayName() string                                      { return "Okta" }

func TestOIDCTeamSetupThroughEnforcement(t *testing.T) {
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
	signIn := func(c oidcClaims) *httptest.ResponseRecorder {
		t.Helper()
		s.Auth.OIDC = fakeOIDC{claims: c}
		state := &http.Cookie{Name: s.oauthStateCookieName(auth.ProviderOIDC), Value: "st"}
		return doWith(t, s, "/api/auth/oidc/callback?state=st&code=abc", state)
	}
	s.Auth.OIDC = fakeOIDC{}

	// The pane offers what the server runs, and a directory account makes no sense here.
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"oidc","domain":"acme.co.uk","adminSubject":"it@acme.co.uk"}`, owner); w.Code != http.StatusBadRequest {
		t.Fatalf("an admin subject on an OIDC connection: status %d, body %s", w.Code, w.Body)
	}
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"saml","domain":"acme.co.uk"}`, owner); w.Code != http.StatusBadRequest {
		t.Fatalf("a provider this server has no client for: status %d", w.Code)
	}
	w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"oidc","domain":"acme.co.uk"}`, owner)
	var view ssoConnectionView
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Provider != auth.ProviderOIDC || len(view.Providers) != 1 || view.Providers[0].Name != "Okta" {
		t.Fatalf("save: status %d, body %s", w.Code, w.Body)
	}

	// The test sign-in: the wrong domain proves nothing, the right one stamps it and leaves its groups.
	verify := func(c oidcClaims) int {
		t.Helper()
		s.Auth.OIDC = fakeOIDC{claims: c}
		w := do(t, s, http.MethodGet, "/api/teams/alice@test/sso/verify", "", owner)
		loc, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || loc.Query().Get("redirect_uri") != oidcVerifyCallback {
			t.Fatalf("start verify: status %d, location %s", w.Code, loc)
		}
		var vc *http.Cookie
		for _, c := range w.Result().Cookies() {
			if strings.HasSuffix(c.Name, ssoVerifyCookie) {
				vc = c
			}
		}
		return doWith(t, s, "/api/auth/oidc/verify/callback?state="+url.QueryEscape(loc.Query().Get("state"))+"&code=abc", owner, vc).Code
	}
	if code := verify(oidcClaims{Sub: "x", Email: "it@globex.example", Groups: []string{"Engineers"}}); code != http.StatusBadRequest {
		t.Fatalf("another domain verified the team: status %d", code)
	}
	if code := verify(oidcClaims{Sub: "x", Email: ""}); code != http.StatusBadRequest {
		t.Fatalf("an unverified address verified the team: status %d", code)
	}
	if code := verify(oidcClaims{Sub: "x", Email: "it@acme.co.uk", Groups: []string{"Engineers", "Sales"}}); code != http.StatusOK {
		t.Fatalf("the matching domain was refused: status %d", code)
	}
	w = do(t, s, http.MethodGet, "/api/teams/alice@test/sso", "", owner)
	view = ssoConnectionView{}
	_ = json.Unmarshal(w.Body.Bytes(), &view)
	if !view.Verified || strings.Join(view.TestGroups, ",") != "Engineers,Sales" {
		t.Fatalf("after the test sign-in: %s", w.Body)
	}

	// Map Engineers to editor, then enforce.
	if w := do(t, s, http.MethodPost, "/api/teams/alice@test/groups", `{"name":"Engineering","idpGroupId":"Engineers","ssoRole":"editor"}`, owner); w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("map a group: status %d, body %s", w.Code, w.Body)
	}
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso/enforced", `{"enforced":true}`, owner); w.Code != http.StatusOK {
		t.Fatalf("enforce: status %d, body %s", w.Code, w.Body)
	}

	// Signup is closed, but a mapped group is the team letting carol in, as an editor.
	if w := signIn(oidcClaims{Sub: "carol", Email: "carol@acme.co.uk", Groups: []string{"engineers"}}); w.Code != http.StatusFound {
		t.Fatalf("a mapped group was refused: status %d, body %s", w.Code, w.Body)
	}
	carol, err := as.UserByEmail(ctx, "carol@acme.co.uk")
	if err != nil {
		t.Fatalf("no account for carol: %v", err)
	}
	members, _ := as.ListMembers(ctx, "alice@test")
	joined := false
	for _, m := range members {
		if m.UserID == carol.ID {
			joined = m.Role == auth.RoleEditor
		}
	}
	if !joined {
		t.Fatalf("carol is not an editor of the team: %+v", members)
	}

	// Somebody in no mapped group gets nothing on a closed deployment.
	if w := signIn(oidcClaims{Sub: "dave", Email: "dave@acme.co.uk", Groups: []string{"Sales"}}); w.Code != http.StatusForbidden {
		t.Fatalf("an unmapped group got in: status %d", w.Code)
	}

	// Leaving the group in the IdP takes carol out of the team at her next sign-in.
	if w := signIn(oidcClaims{Sub: "carol", Email: "carol@acme.co.uk"}); w.Code != http.StatusFound {
		t.Fatalf("carol's second sign-in: status %d", w.Code)
	}
	members, _ = as.ListMembers(ctx, "alice@test")
	for _, m := range members {
		if m.UserID == carol.ID {
			t.Fatalf("carol left Engineers and is still a %s", m.Role)
		}
	}

	// A password on the domain is refused, and the refusal names the provider.
	mkAdminUser(t, as, "erin@acme.co.uk")
	erin, _ := as.UserByEmail(ctx, "erin@acme.co.uk")
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: erin.ID, Role: auth.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	w = do(t, s, http.MethodPost, "/api/auth/login", `{"email":"erin@acme.co.uk","password":"correct-horse"}`, nil)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Okta") {
		t.Fatalf("password on an OIDC-enforced domain: status %d, body %s", w.Code, w.Body)
	}

	// Switching the provider drops the proof, since it was about a different identity provider.
	s.Auth.Google = googleOn("acme.co.uk")
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"google","domain":"acme.co.uk"}`, owner); w.Code != http.StatusOK {
		t.Fatalf("switch to google: status %d, body %s", w.Code, w.Body)
	}
	conn, _ := as.SSOConnectionByTeam(ctx, "alice@test")
	if conn.VerifiedAt != nil || conn.Enforced || len(conn.TestGroups) != 0 {
		t.Fatalf("the OIDC proof survived a switch to Google: %+v", conn)
	}
}

// A removal at the provider takes the member out of the mapped group on the
// request path, with no new sign-in: a stale session trades its refresh token
// for a fresh ID token, keeps the rotated token, and a fresh session asks nothing.
func TestOIDCRecheckReadsGroupsThroughTheRefreshToken(t *testing.T) {
	var issuer string
	groups := []any{"platform"}
	refreshes := 0
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": issuer, "authorization_endpoint": issuer + "/auth", "token_endpoint": issuer + "/token",
		})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		want := "rt-" + string(rune('1'+refreshes))
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != want {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		refreshes++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "token_type": "Bearer", "refresh_token": "rt-" + string(rune('1'+refreshes)),
			"id_token": unsignedJWT(t, map[string]any{
				"iss": issuer, "aud": "dw", "exp": float64(time.Now().Add(time.Hour).Unix()),
				"sub": "u-bob", "email": "bob@test", "groups": groups,
			}),
		})
	})
	idp := httptest.NewServer(mux)
	defer idp.Close()
	issuer = idp.URL

	s, _, as := groupsServer(t)
	s.Auth.Sessions = auth.NewSessions(as, 0)
	p, err := NewOIDC(context.Background(), OIDCConfig{Issuer: issuer, ClientID: "dw", ClientSecret: "s", RedirectURL: "https://app.test/api/auth/oidc/callback"})
	if err != nil {
		t.Fatalf("NewOIDC: %v", err)
	}
	s.Auth.OIDC = p
	ctx := context.Background()
	gid := createMappedGroupAs(t, s, "alice", "acme", "Platform", "platform", auth.RoleEditor.String())
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", HDDomain: "test", Provider: auth.ProviderOIDC}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, "acme", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := as.SetSSOEnforced(ctx, "acme", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}

	token, err := s.Auth.Sessions.IssueVia(ctx, "bob", auth.ProviderOIDC)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	hash := auth.HashToken(token)
	s.keepRefreshToken(ctx, hash, "bob@test", "rt-1")
	req := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		return r
	}
	inGroup := func() bool {
		ids, err := as.GroupIDsForUser(ctx, "acme", "bob")
		if err != nil {
			t.Fatalf("group ids: %v", err)
		}
		return len(ids) == 1 && ids[0] == gid
	}

	s.syncSSOGroups(req(), "acme")
	if refreshes != 1 || !inGroup() {
		t.Fatalf("after the first recheck: %d refreshes, in the group %v; want 1 and true", refreshes, inGroup())
	}
	if sess, _ := as.SessionByTokenHash(ctx, hash); sess.OIDCRefreshToken != "rt-2" {
		t.Fatalf("the session kept refresh token %q, want the rotated rt-2", sess.OIDCRefreshToken)
	}

	groups = []any{}
	s.syncSSOGroups(req(), "acme")
	if refreshes != 1 || !inGroup() {
		t.Fatalf("a session checked moments ago refreshed again (%d) or lost the group early", refreshes)
	}

	if err := as.TouchSessionGroups(ctx, hash, time.Now().Add(-ssoGroupRecheck-time.Minute)); err != nil {
		t.Fatalf("age the check: %v", err)
	}
	s.syncSSOGroups(req(), "acme")
	if refreshes != 2 || inGroup() {
		t.Fatalf("after the provider dropped the group: %d refreshes, in the group %v; want 2 and false", refreshes, inGroup())
	}
}

// Only a team whose enforced OIDC connection owns the roster keeps a refresh token at all.
func TestRefreshTokenKeptOnlyForAnEnforcedOIDCTeam(t *testing.T) {
	s, _, as := groupsServer(t)
	s.Auth.Sessions = auth.NewSessions(as, 0)
	ctx := context.Background()
	token, err := s.Auth.Sessions.IssueVia(ctx, "bob", auth.ProviderOIDC)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	hash := auth.HashToken(token)
	kept := func() string {
		sess, _ := as.SessionByTokenHash(ctx, hash)
		return sess.OIDCRefreshToken
	}
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", HDDomain: "test", Provider: auth.ProviderOIDC}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, "acme", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	s.keepRefreshToken(ctx, hash, "bob@test", "rt-1")
	if got := kept(); got != "" {
		t.Fatalf("an unenforced connection kept refresh token %q", got)
	}
	if err := as.SetSSOEnforced(ctx, "acme", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	s.keepRefreshToken(ctx, hash, "bob@test", "rt-1")
	if got := kept(); got != "rt-1" {
		t.Fatalf("an enforced connection kept %q, want rt-1", got)
	}
}
