package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/dagweave/dagweave/auth"
)

// stubGitHubIssuer signs ID tokens with a test key and serves that key as GitHub's JWKS.
type stubGitHubIssuer struct {
	key     *rsa.PrivateKey
	kid     string
	fetches atomic.Int32
	srv     *httptest.Server
}

func newStubGitHubIssuer(t *testing.T) *stubGitHubIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g := &stubGitHubIssuer{key: key, kid: "test-kid"}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		g.fetches.Add(1)
		pub := g.key.PublicKey
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": g.kid, "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		}}})
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *stubGitHubIssuer) verifier(now func() time.Time) *GitHubOIDC {
	return &GitHubOIDC{
		audience: DefaultGitHubOIDCAudience, issuer: GitHubOIDCIssuer, jwksURL: g.srv.URL,
		client: g.srv.Client(), now: now,
	}
}

// jobClaims is a real GitHub Actions claim set for acme/infra on main.
func jobClaims(now time.Time) jwt.MapClaims {
	return jwt.MapClaims{
		"iss": GitHubOIDCIssuer, "aud": DefaultGitHubOIDCAudience,
		"sub":        "repo:acme/infra:ref:refs/heads/main",
		"repository": "acme/infra", "ref": "refs/heads/main", "run_id": "42",
		"iat": now.Unix(), "nbf": now.Add(-5 * time.Second).Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
}

func (g *stubGitHubIssuer) sign(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = g.kid
	s, err := tok.SignedString(g.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// oidcFixture is the team fixture with a stubbed GitHub and one trust rule for acme/infra on main.
func newOIDCFixture(t *testing.T, rule auth.GitHubTrustRule) (*teamTokenFixture, *stubGitHubIssuer) {
	t.Helper()
	f := newTeamTokenFixture(t)
	g := newStubGitHubIssuer(t)
	f.srv.GitHubOIDC = g.verifier(time.Now)
	if rule.Repository != "" {
		rule.TeamID = testTeam
		if _, err := f.auth.CreateGitHubTrustRule(context.Background(), rule); err != nil {
			t.Fatal(err)
		}
	}
	return f, g
}

func (f *teamTokenFixture) exchange(idToken, teamID string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"idToken": idToken, "teamId": teamID})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/oidc/github/token", strings.NewReader(string(body)))
	r.RemoteAddr = "192.0.2.1:1234"
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

func TestGitHubExchangeMintsAShortLivedTeamToken(t *testing.T) {
	f, g := newOIDCFixture(t, auth.GitHubTrustRule{Repository: "acme/infra", Ref: "refs/heads/main", Scopes: []string{scopeWorkflowsRead}})
	w := f.exchange(g.sign(t, jobClaims(time.Now())), testTeam)
	if w.Code != http.StatusCreated {
		t.Fatalf("exchange = %d, body %s", w.Code, w.Body.String())
	}
	var v apiTokenView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Name != "github: acme/infra@refs/heads/main (workflow run 42)" || v.Kind != auth.APITokenKindGitHub {
		t.Fatalf("minted %+v, want the job's name on a github token", v)
	}
	exp, _ := time.Parse(time.RFC3339, v.ExpiresAt)
	if left := time.Until(exp); left <= 14*time.Minute || left > 15*time.Minute {
		t.Errorf("the token lives %s, want fifteen minutes", left)
	}
	if got := f.get("/api/v1/workflows", v.Token); got.Code != http.StatusOK {
		t.Fatalf("GET workflows with the minted token = %d, body %s", got.Code, got.Body.String())
	}
	if got := f.get("/api/v1/runs", v.Token); got.Code != http.StatusForbidden {
		t.Errorf("GET runs = %d, want 403: the rule gave workflows:read only", got.Code)
	}
	ev := f.auditFor(t, testTeam, auditActionAPITokenGitHub)
	if len(ev) != 1 || ev[0].ActorEmail != v.Name || ev[0].ActorTokenID != v.ID {
		t.Fatalf("apitoken.github events = %+v, want one naming the job", ev)
	}
	if strings.Contains(string(ev[0].Details), v.Token) {
		t.Fatal("the audit row carries the token")
	}
}

// Every way a token could be not-quite GitHub's, or not-quite for us, is a 401.
func TestGitHubExchangeRefusesTokensThatDoNotVerify(t *testing.T) {
	f, g := newOIDCFixture(t, auth.GitHubTrustRule{Repository: "acme/infra", Scopes: []string{scopeWorkflowsRead}})
	now := time.Now()
	with := func(k string, v any) jwt.MapClaims {
		c := jobClaims(now)
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
		return c
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	signedBy := func(k *rsa.PrivateKey) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jobClaims(now))
		tok.Header["kid"] = g.kid
		s, _ := tok.SignedString(k)
		return s
	}
	// An HMAC keyed with the public key is the classic confusion; RS256 alone refuses it.
	hmac := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jobClaims(now))
		tok.Header["kid"] = g.kid
		s, _ := tok.SignedString(g.key.PublicKey.N.Bytes())
		return s
	}()
	none := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodNone, jobClaims(now))
		s, _ := tok.SignedString(jwt.UnsafeAllowNoneSignatureType)
		return s
	}()
	unknownKid := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jobClaims(now))
		tok.Header["kid"] = "someone-else"
		s, _ := tok.SignedString(g.key)
		return s
	}()

	for name, raw := range map[string]string{
		"wrong audience":    g.sign(t, with("aud", "https://evil.example")),
		"no audience":       g.sign(t, with("aud", nil)),
		"wrong issuer":      g.sign(t, with("iss", "https://token.actions.githubusercontent.com.evil.example")),
		"expired":           g.sign(t, with("exp", now.Add(-time.Minute).Unix())),
		"no expiry":         g.sign(t, with("exp", nil)),
		"not yet valid":     g.sign(t, with("nbf", now.Add(5*time.Minute).Unix())),
		"no nbf":            g.sign(t, with("nbf", nil)),
		"no run id":         g.sign(t, with("run_id", nil)),
		"another key":       signedBy(other),
		"hmac with pub key": hmac,
		"alg none":          none,
		"unknown kid":       unknownKid,
		"not a jwt":         "dwk_notajwt",
		"tampered payload":  tamper(t, g.sign(t, jobClaims(now))),
	} {
		if w := f.exchange(raw, testTeam); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: exchange = %d, want 401 (%s)", name, w.Code, w.Body.String())
		}
	}
}

// tamper swaps the repository in a signed token's payload, keeping the signature.
func tamper(t *testing.T, raw string) string {
	parts := strings.Split(raw, ".")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	parts[1] = base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(payload), "acme/infra", "acme/other", 1)))
	return strings.Join(parts, ".")
}

// A verified job that no rule on the named team covers is refused, and the claims
// cannot be shaped to widen a rule.
func TestGitHubTrustRulesCannotBeWidenedByClaims(t *testing.T) {
	cases := []struct {
		name string
		rule auth.GitHubTrustRule
		job  map[string]any
		want int
	}{
		{"exact match", auth.GitHubTrustRule{Repository: "acme/infra", Ref: "refs/heads/main"}, nil, http.StatusCreated},
		{"repository case", auth.GitHubTrustRule{Repository: "Acme/Infra"}, nil, http.StatusCreated},
		{"repository prefix", auth.GitHubTrustRule{Repository: "acme/infra"}, map[string]any{"repository": "acme/infra-evil"}, http.StatusForbidden},
		{"repository suffix", auth.GitHubTrustRule{Repository: "acme/infra"}, map[string]any{"repository": "evil/acme/infra"}, http.StatusForbidden},
		{"sub names the repo, the claim does not", auth.GitHubTrustRule{Repository: "acme/infra"},
			map[string]any{"repository": "evil/app", "sub": "repo:acme/infra:ref:refs/heads/main"}, http.StatusForbidden},
		{"ref prefix", auth.GitHubTrustRule{Repository: "acme/infra", Ref: "refs/heads/main"}, map[string]any{"ref": "refs/heads/main-evil"}, http.StatusForbidden},
		{"ref glob in the claim is literal", auth.GitHubTrustRule{Repository: "acme/infra", Ref: "refs/heads/main"}, map[string]any{"ref": "refs/heads/*"}, http.StatusForbidden},
		{"wildcard covers below", auth.GitHubTrustRule{Repository: "acme/infra", Ref: "refs/heads/release/*"}, map[string]any{"ref": "refs/heads/release/1.2"}, http.StatusCreated},
		{"wildcard does not cover a sibling", auth.GitHubTrustRule{Repository: "acme/infra", Ref: "refs/heads/release/*"}, map[string]any{"ref": "refs/heads/releases/x"}, http.StatusForbidden},
		{"wildcard does not cover itself", auth.GitHubTrustRule{Repository: "acme/infra", Ref: "refs/heads/release/*"}, map[string]any{"ref": "refs/heads/release/"}, http.StatusForbidden},
		{"environment required and missing", auth.GitHubTrustRule{Repository: "acme/infra", Environment: "production"}, nil, http.StatusForbidden},
		{"environment matches", auth.GitHubTrustRule{Repository: "acme/infra", Environment: "production"}, map[string]any{"environment": "production"}, http.StatusCreated},
		{"environment smuggled into the ref", auth.GitHubTrustRule{Repository: "acme/infra", Environment: "production"},
			map[string]any{"ref": "refs/heads/main:environment:production"}, http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.rule.Scopes = []string{scopeWorkflowsRead}
			f, g := newOIDCFixture(t, c.rule)
			claims := jobClaims(time.Now())
			for k, v := range c.job {
				claims[k] = v
			}
			if w := f.exchange(g.sign(t, claims), testTeam); w.Code != c.want {
				t.Fatalf("exchange = %d, want %d (%s)", w.Code, c.want, w.Body.String())
			}
		})
	}
}

// The team in the body only chooses which rules are read: another team's trust is not ours.
func TestGitHubExchangeReadsOnlyTheNamedTeamsRules(t *testing.T) {
	f, g := newOIDCFixture(t, auth.GitHubTrustRule{Repository: "acme/infra", Scopes: []string{scopeWorkflowsRead}})
	if w := f.exchange(g.sign(t, jobClaims(time.Now())), "some-other-team"); w.Code != http.StatusForbidden {
		t.Fatalf("exchange naming another team = %d, want 403", w.Code)
	}
}

func TestGitHubTrustRulesRefuseAmbiguousPatterns(t *testing.T) {
	for _, r := range []auth.GitHubTrustRule{
		{Repository: "acme/*"},
		{Repository: "*"},
		{Repository: "acme"},
		{Repository: "acme/infra:ref:refs/heads/main"},
		{Repository: "acme/infra", Ref: "main"},
		{Repository: "acme/infra", Ref: "refs/heads/*main"},
		{Repository: "acme/infra", Ref: "refs/*/main"},
		{Repository: "acme/infra", Ref: "refs/heads/../tags/x"},
		{Repository: "acme/infra", Environment: "prod:ref:x"},
	} {
		if _, err := auth.NormalizeGitHubTrustRule(r); err == nil {
			t.Errorf("rule %+v was accepted", r)
		}
	}
	f, _ := newOIDCFixture(t, auth.GitHubTrustRule{})
	w := f.call(http.MethodPost, "/api/tokens/github-trust", f.ownerSess, map[string]any{"repository": "acme/*", "scopes": []string{"runs:read"}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("create with a wildcard repository = %d, want 400", w.Code)
	}
	w = f.call(http.MethodPost, "/api/tokens/github-trust", f.ownerSess, map[string]any{"repository": "acme/infra", "ref": "refs/tags/*", "scopes": []string{"runs:write"}})
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d, body %s", w.Code, w.Body.String())
	}
	var list githubTrustView
	_ = json.Unmarshal(f.call(http.MethodGet, "/api/tokens/github-trust", f.ownerSess, nil).Body.Bytes(), &list)
	if list.TeamID != testTeam || list.Audience != DefaultGitHubOIDCAudience || len(list.Rules) != 1 {
		t.Fatalf("list = %+v, want the team, the audience and one rule", list)
	}
	if w := f.call(http.MethodDelete, "/api/tokens/github-trust/"+list.Rules[0].ID, f.ownerSess, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", w.Code)
	}
}

// The key set is fetched once and reused; an unknown kid goes back for fresh keys
// at most once a minute, so forged kids cannot turn into a stream of fetches.
func TestGitHubKeysAreCached(t *testing.T) {
	g := newStubGitHubIssuer(t)
	now := time.Now()
	clock := now
	v := g.verifier(func() time.Time { return clock })
	ctx := context.Background()
	for range 3 {
		if _, err := v.Verify(ctx, g.sign(t, jobClaims(now))); err != nil {
			t.Fatalf("verify: %v", err)
		}
	}
	if n := g.fetches.Load(); n != 1 {
		t.Fatalf("fetched %d times for three verifies, want once", n)
	}
	for range 5 {
		_, _ = v.key(ctx, "forged")
	}
	if n := g.fetches.Load(); n != 1 {
		t.Fatalf("fetched %d times after forged kids inside a minute, want still once", n)
	}
	clock = now.Add(2 * time.Hour)
	if _, err := v.key(ctx, g.kid); err != nil {
		t.Fatalf("key after refresh: %v", err)
	}
	if n := g.fetches.Load(); n != 2 {
		t.Fatalf("fetched %d times after the refresh window, want twice", n)
	}
}

// A trust rule's scopes change in place, so a workflow that needs one more scope
// is not left failing between a remove and an add. The next exchange mints with
// the new set; an Editor, a bearer, another team's id and a bad scope are refused.
func TestGitHubTrustScopesChangeInPlace(t *testing.T) {
	f, g := newOIDCFixture(t, auth.GitHubTrustRule{Repository: "acme/infra", Scopes: []string{scopeWorkflowsRead}})
	var list githubTrustView
	_ = json.Unmarshal(f.call(http.MethodGet, "/api/tokens/github-trust", f.ownerSess, nil).Body.Bytes(), &list)
	if len(list.Rules) != 1 {
		t.Fatalf("rules = %+v, want the one the fixture made", list.Rules)
	}
	path := "/api/tokens/github-trust/" + list.Rules[0].ID
	editorID, editorSess := f.user(t, "editor@acme.test")
	f.join(t, editorID, editorSess, auth.RoleEditor)

	if w := f.call(http.MethodPatch, path, editorSess, map[string]any{"scopes": []string{scopeRunsWrite}}); w.Code != http.StatusForbidden {
		t.Fatalf("editor edit = %d, want 403", w.Code)
	}
	if w := f.call(http.MethodPatch, "/api/tokens/github-trust/nope", f.ownerSess, map[string]any{"scopes": []string{scopeRunsWrite}}); w.Code != http.StatusNotFound {
		t.Fatalf("unknown rule = %d, want 404", w.Code)
	}
	if w := f.call(http.MethodPatch, path, f.ownerSess, map[string]any{"scopes": []string{"admin"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown scope = %d, want 400", w.Code)
	}
	r := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(`{"scopes":["runs:write"]}`))
	r.Header.Set(csrfHeader, "1")
	r.Header.Set("Authorization", "Bearer dwk_not_a_session")
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("a bearer reached the edit = %d, want 401", w.Code)
	}

	w = f.call(http.MethodPatch, path, f.ownerSess, map[string]any{"scopes": []string{scopeRunsWrite, scopeWorkflowsRead}})
	if w.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", w.Code, w.Body)
	}
	var got githubTrustRuleView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Repository != "acme/infra" || len(got.Scopes) != 2 {
		t.Fatalf("reply = %+v (%v), want the rule with both scopes", got, err)
	}
	ev := f.auditFor(t, testTeam, auditActionGitHubTrustUpdate)
	if len(ev) == 0 || ev[len(ev)-1].Outcome == "" {
		t.Fatalf("the edit left no audit rows: %+v", ev)
	}

	ex := f.exchange(g.sign(t, jobClaims(time.Now())), testTeam)
	var minted apiTokenView
	if err := json.Unmarshal(ex.Body.Bytes(), &minted); err != nil || ex.Code != http.StatusCreated {
		t.Fatalf("exchange = %d %s", ex.Code, ex.Body)
	}
	if !slices.Contains(minted.Scopes, scopeRunsWrite) {
		t.Fatalf("the next exchange minted %v, want the new scope in it", minted.Scopes)
	}
}
