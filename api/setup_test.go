package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// fakeIdP is an issuer with discovery and a token endpoint that hands back one ID token.
func fakeIdP(t *testing.T, groups []string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/auth", "token_endpoint": srv.URL + "/token"})
		case "/token":
			g := make([]any, len(groups))
			for i, v := range groups {
				g[i] = v
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "a", "token_type": "Bearer",
				"id_token": unsignedJWT(t, map[string]any{"iss": srv.URL, "aud": "dw-client", "exp": float64(time.Now().Add(5 * time.Minute).Unix()), "sub": "u1", "email": "carol@acme.co.uk", "groups": g}),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setupServer(t *testing.T) (*Server, *auth.MemoryStore, *store.Memory) {
	s, as, ms := auditedAdminServer(t)
	s.Auth.InstanceOIDC = as
	s.Auth.BaseURL = "https://app.test"
	return s, as, ms
}

func TestSetupRoutesAnswer404ToAnyoneButAnInstanceAdmin(t *testing.T) {
	s, as, _ := setupServer(t)
	alice := issueCookie(t, s, as, "alice@test")
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/admin/setup", ""},
		{http.MethodGet, "/api/admin/setup/checks", ""},
		{http.MethodPost, "/api/admin/setup/oidc/discover", `{"issuer":"https://x.test"}`},
		{http.MethodPut, "/api/admin/setup/oidc", `{"issuer":"https://x.test","clientId":"a","clientSecret":"b"}`},
		{http.MethodGet, "/api/admin/setup/oidc/test", ""},
		{http.MethodPut, "/api/admin/setup/oidc/enforced", `{"enforced":true}`},
	}
	for _, rt := range routes {
		if w := do(t, s, rt.method, rt.path, rt.body, alice); w.Code != http.StatusNotFound {
			t.Errorf("an ordinary user on %s %s: status %d, want 404", rt.method, rt.path, w.Code)
		}
		if w := do(t, s, rt.method, rt.path, rt.body, nil); w.Code != http.StatusNotFound {
			t.Errorf("an anonymous caller on %s %s: status %d, want 404", rt.method, rt.path, w.Code)
		}
	}
	// The seeded first account is an instance admin, and only while its address is verified.
	s.Auth.InstanceAdminEmail = "alice@test"
	if w := do(t, s, http.MethodGet, "/api/admin/setup", "", alice); w.Code != http.StatusOK {
		t.Errorf("the seeded admin was refused: status %d", w.Code)
	}
	w := do(t, s, http.MethodGet, "/api/auth/me", "", alice)
	if !strings.Contains(w.Body.String(), `"isInstanceAdmin":true`) {
		t.Errorf("me does not reveal the setup entry to the seeded admin: %s", w.Body)
	}
}

func TestSetupDiscoverShowsTheExactError(t *testing.T) {
	s, as, _ := setupServer(t)
	admin := issueCookie(t, s, as, "admin@test")
	idp := fakeIdP(t, nil)
	var got struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Issuer string `json:"issuer"`
	}
	w := do(t, s, http.MethodPost, "/api/admin/setup/oidc/discover", `{"issuer":"`+idp.URL+`"}`, admin)
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || !got.OK || got.Issuer != idp.URL {
		t.Fatalf("a reachable issuer: status %d, body %s", w.Code, w.Body)
	}
	w = do(t, s, http.MethodPost, "/api/admin/setup/oidc/discover", `{"issuer":"`+idp.URL+`/nowhere"}`, admin)
	got.OK = true
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.OK || !strings.Contains(got.Error, "returned 404") {
		t.Fatalf("a wrong issuer: status %d, body %s", w.Code, w.Body)
	}
}

func TestSetupFromPasteToEnforceWithNoRestart(t *testing.T) {
	s, as, _ := setupServer(t)
	ctx := context.Background()
	admin := issueCookie(t, s, as, "admin@test")
	idp := fakeIdP(t, []string{"Engineers", "Sales"})
	if err := as.CreateGroup(ctx, auth.Group{ID: "g1", TeamID: "alice@test", Name: "Engineers", Source: auth.GroupSourceIDP, IDPGroupID: "engineers", SSORole: auth.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	state := func() setupStateView {
		t.Helper()
		var v setupStateView
		if w := do(t, s, http.MethodGet, "/api/admin/setup", "", admin); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("state: status %d, body %s", w.Code, w.Body)
		}
		return v
	}

	// A bad issuer is refused with discovery's own words, and nothing is saved.
	if w := do(t, s, http.MethodPut, "/api/admin/setup/oidc", `{"issuer":"`+idp.URL+`/x","clientId":"dw-client","clientSecret":"s"}`, admin); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "discovery") {
		t.Fatalf("a bad issuer: status %d, body %s", w.Code, w.Body)
	}
	if state().Config != nil {
		t.Fatal("a refused client was saved")
	}
	w := do(t, s, http.MethodPut, "/api/admin/setup/oidc", `{"issuer":"`+idp.URL+`","clientId":"dw-client","clientSecret":"s3cret"}`, admin)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "s3cret") {
		t.Fatalf("save: status %d, body %s (the secret must not come back)", w.Code, w.Body)
	}
	if v := state(); v.Config == nil || !v.Config.HasSecret || v.Tested || v.Live {
		t.Fatalf("after save: %+v", v)
	}
	// No test sign-in yet, so there is nothing to enforce.
	if w := do(t, s, http.MethodPut, "/api/admin/setup/oidc/enforced", `{"enforced":true}`, admin); w.Code != http.StatusConflict {
		t.Fatalf("enforce before the test: status %d", w.Code)
	}

	// The test sign-in, as the popup runs it.
	w = do(t, s, http.MethodGet, "/api/admin/setup/oidc/test", "", admin)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || loc.Query().Get("redirect_uri") != "https://app.test/api/auth/oidc/verify/callback" {
		t.Fatalf("start test: status %d, location %s", w.Code, loc)
	}
	var vc *http.Cookie
	for _, c := range w.Result().Cookies() {
		if strings.HasSuffix(c.Name, ssoVerifyCookie) {
			vc = c
		}
	}
	// Another user finishing it records nothing.
	alice := issueCookie(t, s, as, "alice@test")
	if w := doWith(t, s, "/api/auth/oidc/verify/callback?state="+url.QueryEscape(loc.Query().Get("state"))+"&code=abc", alice, vc); w.Code != http.StatusNotFound {
		t.Fatalf("an ordinary user finished the test: status %d", w.Code)
	}
	if w := doWith(t, s, "/api/auth/oidc/verify/callback?state="+url.QueryEscape(loc.Query().Get("state"))+"&code=abc", admin, vc); w.Code != http.StatusOK {
		t.Fatalf("finish test: status %d, body %s", w.Code, w.Body)
	}
	v := state()
	if !v.Tested || v.TestedEmail != "carol@acme.co.uk" || len(v.Groups) != 2 {
		t.Fatalf("after the test: %+v", v)
	}
	if g := v.Groups[0]; g.Group != "Engineers" || len(g.Mappings) != 1 || g.Mappings[0].TeamName != "alice@test" || g.Mappings[0].Role != "editor" {
		t.Fatalf("Engineers should land in alice's team as editor: %+v", g)
	}
	if g := v.Groups[1]; g.Group != "Sales" || len(g.Mappings) != 0 {
		t.Fatalf("Sales maps nowhere: %+v", g)
	}

	// Enforcing puts the provider live on the running server.
	if w := do(t, s, http.MethodGet, "/api/auth/oidc", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("login before enforce: status %d", w.Code)
	}
	if w := do(t, s, http.MethodPut, "/api/admin/setup/oidc/enforced", `{"enforced":true}`, admin); w.Code != http.StatusOK {
		t.Fatalf("enforce: status %d, body %s", w.Code, w.Body)
	}
	if w := do(t, s, http.MethodGet, "/api/auth/oidc", "", nil); w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), idp.URL+"/auth") {
		t.Fatalf("login after enforce: status %d, location %s", w.Code, w.Header().Get("Location"))
	}
	// Changing the client drops the proof and the provider with it.
	if w := do(t, s, http.MethodPut, "/api/admin/setup/oidc", `{"issuer":"`+idp.URL+`","clientId":"other","clientSecret":""}`, admin); w.Code != http.StatusOK {
		t.Fatalf("edit: status %d, body %s", w.Code, w.Body)
	}
	if v := state(); v.Tested || v.Enforced || v.Live {
		t.Fatalf("an edited client stayed on: %+v", v)
	}
	if w := do(t, s, http.MethodGet, "/api/auth/oidc", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("login after the edit: status %d", w.Code)
	}
}

func TestSetupEnvProviderWins(t *testing.T) {
	s, as, _ := setupServer(t)
	admin := issueCookie(t, s, as, "admin@test")
	s.Auth.OIDC = fakeOIDC{}
	if w := do(t, s, http.MethodPut, "/api/admin/setup/oidc/enforced", `{"enforced":true}`, admin); w.Code != http.StatusConflict {
		t.Fatalf("enforcing over OIDC_ISSUER: status %d", w.Code)
	}
}

func TestSetupChecksNameEachFailure(t *testing.T) {
	s, as, ms := setupServer(t)
	admin := issueCookie(t, s, as, "admin@test")
	s.Auth.BaseURL = ""
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		http.NotFound(w, r)
	}))
	defer loki.Close()
	s.LokiURL = loki.URL
	checks := func() map[string]setupCheck {
		var body struct{ Checks []setupCheck }
		w := do(t, s, http.MethodGet, "/api/admin/setup/checks", "", admin)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("checks: status %d, body %s", w.Code, w.Body)
		}
		out := map[string]setupCheck{}
		for _, c := range body.Checks {
			out[c.ID] = c
		}
		return out
	}
	got := checks()
	for _, id := range []string{"appUrl", "artifactUrl", "connector", "loki", "provider"} {
		if c, ok := got[id]; !ok || c.OK || c.Detail == "" {
			t.Errorf("%s should fail with a reason: %+v", id, c)
		}
	}
	if !strings.Contains(got["loki"].Detail, "503") {
		t.Errorf("loki detail %q should carry the status", got["loki"].Detail)
	}
	s.Auth.BaseURL = "https://app.test"
	s.ArtifactOrigin = "https://app.test"
	if c := checks()["artifactUrl"]; c.OK || !strings.Contains(c.Detail, "same host") {
		t.Errorf("artifacts on the app host: %+v", c)
	}
	s.ArtifactOrigin = "https://files.test"
	s.LokiURL = ""
	if _, _, err := ms.CreateConnector("alice@test", "in-cluster"); err != nil {
		t.Fatal(err)
	}
	got = checks()
	if c := got["connector"]; c.OK || !strings.Contains(c.Detail, "none is online") {
		t.Errorf("an enrolled connector that is not online: %+v", c)
	}
	if !got["appUrl"].OK || !got["artifactUrl"].OK {
		t.Errorf("appUrl and artifactUrl should pass: %+v %+v", got["appUrl"], got["artifactUrl"])
	}
}
