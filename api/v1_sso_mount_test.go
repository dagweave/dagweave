package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

var v1SSORoutes = []struct{ method, suffix, body string }{
	{http.MethodGet, "", ""},
	{http.MethodPut, "", `{"provider":"saml","domain":"acme.test"}`},
	{http.MethodPut, "/enforced", `{"enforced":false}`},
	{http.MethodPut, "/machine-sign-in", `{"days":7}`},
	{http.MethodDelete, "", ""},
}

var v1SSOTools = []string{"dagweave_get_sso", "dagweave_set_sso", "dagweave_set_sso_enforced",
	"dagweave_set_sso_machine_sign_in", "dagweave_delete_sso",
	"dagweave_get_organisation_sso", "dagweave_set_organisation_sso", "dagweave_set_organisation_sso_enforced",
	"dagweave_set_organisation_sso_machine_sign_in", "dagweave_delete_organisation_sso"}

func ssoTestTeam(t *testing.T, f *v1Fixture, session string) string {
	t.Helper()
	w := f.sessionWrite(http.MethodPost, "/api/teams", session, `{"name":"Data"}`)
	var team struct{ ID string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &team) != nil || team.ID == "" {
		t.Fatalf("create team: status %d, body %s", w.Code, w.Body)
	}
	return team.ID
}

func TestV1SSORoutesMountWhereTheWebOnesDo(t *testing.T) {
	if (&Server{}).ssoRoutesOn() {
		t.Error("a server without sign-in mounts the SSO routes")
	}
	cases := []struct {
		name    string
		set     func(f *v1Fixture)
		mounted bool
	}{
		{"SAML only", func(f *v1Fixture) { f.srv.Auth.SAML = fakeOIDC{} }, true},
		{"SAML still being reached", func(f *v1Fixture) { f.srv.Auth.samlBoot.wanted = true }, true},
		{"GitHub organisation only", func(f *v1Fixture) { f.srv.Auth.GitHub = fakeGitHubOrg{} }, true},
		{"setup page OIDC only", func(f *v1Fixture) { f.srv.Auth.InstanceOIDC = f.auth }, true},
		{"environment OIDC still being reached", func(f *v1Fixture) { f.srv.Auth.envOIDC.wanted = true }, true},
		{"OIDC only", func(f *v1Fixture) { f.srv.Auth.OIDC = fakeOIDC{} }, true},
		{"Google only", func(f *v1Fixture) { f.srv.Auth.Google = fakeOAuth{} }, true},
		{"no provider", func(*v1Fixture) {}, false},
		{"GitHub that cannot read an organisation", func(f *v1Fixture) { f.srv.Auth.GitHub = fakeOAuth{} }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newV1Fixture(t)
			c.set(f)
			_, sess := f.user(t, "owner@acme.test")
			team := ssoTestTeam(t, f, sess)
			tok := f.mint(t, sess, scopeTeamRead, scopeTeamWrite).Token
			for i, r := range v1SSORoutes {
				for _, base := range []string{"/api/v1/teams/" + team, "/api/v1/organisation"} {
					w := f.send(r.method, base+"/sso"+r.suffix, tok, base+strconv.Itoa(i), r.body)
					// An unmounted route gets the mux's plain text, a mounted one answers in JSON or with no body.
					mounted := !strings.HasPrefix(w.Body.String(), "404 page not found") && w.Code != http.StatusMethodNotAllowed
					if mounted != c.mounted {
						t.Errorf("%s %s/sso%s: mounted %v, status %d, body %s", r.method, base, r.suffix, mounted, w.Code, w.Body)
					}
				}
			}
			tools := f.toolNames(t, tok)
			for _, name := range v1SSOTools {
				if got := slices.Contains(tools, name); got != c.mounted {
					t.Errorf("tool %s listed %v", name, got)
				}
			}
			w := f.session("/api/teams/"+team+"/sso", sess)
			if got := w.Code == http.StatusOK && strings.Contains(w.Header().Get("Content-Type"), "json"); got != c.mounted {
				t.Errorf("web route mounted %v, status %d, body %s", got, w.Code, w.Body)
			}
			for _, path := range []string{"/api/organisation/sso", "/api/organisation/sso/verify"} {
				w := f.session(path, sess)
				if got := strings.Contains(w.Header().Get("Content-Type"), "json"); got != c.mounted {
					t.Errorf("web route %s mounted %v, status %d, body %s", path, got, w.Code, w.Body)
				}
			}
		})
	}
}

func TestV1SSOKeepsItsChecksForSAMLAndGitHub(t *testing.T) {
	cases := []struct {
		provider, domain string
		set              func(f *v1Fixture)
		absent           []string
	}{
		{auth.ProviderSAML, "acme.test", func(f *v1Fixture) { f.srv.Auth.SAML = fakeOIDC{} }, []string{auth.ProviderOIDC, auth.ProviderGitHub}},
		{auth.ProviderGitHub, "acme", func(f *v1Fixture) { f.srv.Auth.GitHub = fakeGitHubOrg{} }, []string{auth.ProviderOIDC, auth.ProviderSAML}},
	}
	for _, c := range cases {
		t.Run(c.provider, func(t *testing.T) {
			f := newV1Fixture(t)
			c.set(f)
			ctx := context.Background()
			_, owner := f.user(t, "owner@acme.test")
			memberID, member := f.user(t, "member@acme.test")
			team := ssoTestTeam(t, f, owner)
			if err := f.auth.AddMember(ctx, auth.TeamMember{TeamID: team, UserID: memberID, Role: auth.RoleEditor}); err != nil {
				t.Fatal(err)
			}
			path := "/api/v1/teams/" + team + "/sso"
			reader := f.mint(t, owner, scopeTeamRead).Token
			writer := f.mint(t, owner, scopeTeamRead, scopeTeamWrite).Token
			plain := f.mint(t, member, scopeTeamRead, scopeTeamWrite).Token
			keys := 0
			send := func(method, suffix, token, body string) (int, string) {
				keys++
				w := f.send(method, path+suffix, token, "k"+strconv.Itoa(keys), body)
				return w.Code, w.Body.String()
			}
			save := `{"provider":"` + c.provider + `","domain":"` + c.domain + `"}`
			for _, r := range v1SSORoutes {
				if r.method != http.MethodGet {
					if code, body := send(r.method, r.suffix, reader, r.body); code != http.StatusForbidden {
						t.Errorf("team:read %s sso%s: %d %s", r.method, r.suffix, code, body)
					}
				}
				if code, body := send(r.method, r.suffix, plain, r.body); code != http.StatusForbidden {
					t.Errorf("plain member %s sso%s: %d %s", r.method, r.suffix, code, body)
				}
			}
			for _, p := range c.absent {
				if code, body := send(http.MethodPut, "", writer, `{"provider":"`+p+`","domain":"acme.test"}`); code != http.StatusBadRequest {
					t.Errorf("provider %s: %d %s", p, code, body)
				}
			}
			if code, body := send(http.MethodPut, "", writer, save); code != http.StatusOK {
				t.Fatalf("save: %d %s", code, body)
			}
			saved := func(body string) {
				t.Helper()
				for _, want := range []string{`"provider":"` + c.provider + `"`, `"domain":"` + c.domain + `"`} {
					if !strings.Contains(body, want) {
						t.Errorf("no %s in %s", want, body)
					}
				}
			}
			code, body := send(http.MethodGet, "", reader, "")
			if code != http.StatusOK {
				t.Fatalf("read: %d %s", code, body)
			}
			saved(body)
			res := f.rpc(t, reader, "tools/call", map[string]any{"name": "dagweave_get_sso", "arguments": map[string]any{"teamId": team}})
			// The tool's text is the response body, so it arrives escaped.
			saved(strings.ReplaceAll(res.Body.String(), `\"`, `"`))
			if code, body := send(http.MethodPut, "/enforced", writer, `{"enforced":true}`); code < 400 || code >= 500 {
				t.Errorf("enforce before verifying: %d %s", code, body)
			}
			if err := f.auth.VerifySSOConnection(ctx, team, time.Now()); err != nil {
				t.Fatal(err)
			}
			if code, body := send(http.MethodPut, "/enforced", writer, `{"enforced":true}`); code != http.StatusOK || !strings.Contains(body, `"enforced":true`) {
				t.Errorf("enforce: %d %s", code, body)
			}
			if code, body := send(http.MethodPut, "/machine-sign-in", writer, `{"days":7}`); code != http.StatusOK || !strings.Contains(body, `"machineSignInDays":7`) {
				t.Errorf("machine sign-in: %d %s", code, body)
			}
			if code, body := send(http.MethodDelete, "", writer, ""); code != http.StatusNoContent {
				t.Errorf("delete: %d %s", code, body)
			}
			if code, body := send(http.MethodGet, "", reader, ""); code != http.StatusOK || strings.Contains(body, `"domain":"`+c.domain+`"`) {
				t.Errorf("after delete: %d %s", code, body)
			}
		})
	}
}
