// Required Google sign-in admits only accounts in the team's own Workspace domain.
package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// googleTeam is a server whose alice@test team has a proved acme.co.uk connection, with email as a member of it.
func googleTeam(t *testing.T, email string, required bool) (*Server, *store.Memory, string) {
	t.Helper()
	s, as, ms := auditedAdminServer(t)
	ctx := context.Background()
	mkAdminUser(t, as, email)
	u, err := as.UserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("look up %s: %v", email, err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: u.ID, Role: auth.RoleViewer}); err != nil {
		t.Fatalf("membership: %v", err)
	}
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "alice@test", HDDomain: "acme.co.uk"}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, "alice@test", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := as.SetSSOEnforced(ctx, "alice@test", required); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	return s, ms, u.ID
}

// googleSignInAs runs the real start and callback handlers, carrying the state cookie between them.
func googleSignInAs(s *Server, email, hd string) *httptest.ResponseRecorder {
	g := googleOn(hd)
	g.id, g.email = "g-1", email
	s.Auth.Google = g

	w := httptest.NewRecorder()
	s.oauthLogin(auth.ProviderGoogle)(w, httptest.NewRequest(http.MethodGet, "/api/auth/google", nil))
	r := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback", nil)
	for _, c := range w.Result().Cookies() {
		r.AddCookie(c)
		if c.Name == s.oauthStateCookieName(auth.ProviderGoogle) {
			r.URL.RawQuery = "code=c&state=" + c.Value
		}
	}
	w = httptest.NewRecorder()
	s.oauthCallback(auth.ProviderGoogle)(w, r)
	return w
}

func TestRequiredGoogleRefusesOtherWorkspaces(t *testing.T) {
	for name, hd := range map[string]string{"no_workspace_domain": "", "different_domain": "other.co.uk"} {
		t.Run(name, func(t *testing.T) {
			s, ms, owner := googleTeam(t, "carol@acme.co.uk", true)
			w := googleSignInAs(s, "carol@acme.co.uk", hd)
			if w.Code != http.StatusForbidden || sessionCookieFrom(w) != nil {
				t.Fatalf("status %d, session %v, body %s", w.Code, sessionCookieFrom(w), w.Body)
			}
			if !strings.Contains(w.Body.String(), "Google Workspace account on acme.co.uk") &&
				!strings.Contains(w.Body.String(), "Google Workspace accounts on acme.co.uk") {
				t.Fatalf("the refusal does not name the domain: %s", w.Body)
			}
			// A sign-in is audited under the person signing in.
			events, err := ms.ListAudit(store.AuditFilter{OwnerID: owner})
			if err != nil {
				t.Fatalf("list audit: %v", err)
			}
			var failed, succeeded int
			for _, e := range events {
				if e.Action != auditActionOAuthGoogle {
					continue
				}
				if e.Outcome == store.AuditOutcomeSuccess {
					succeeded++
				} else if strings.Contains(string(e.Details), `"wrong_workspace_domain"`) {
					failed++
				}
			}
			if failed != 1 || succeeded != 0 {
				t.Fatalf("audit: %d failed, %d successful: %+v", failed, succeeded, events)
			}
		})
	}
}

func TestRequiredGoogleAdmitsTheTeamsWorkspace(t *testing.T) {
	for _, hd := range []string{"acme.co.uk", "ACME.co.uk"} {
		s, _, _ := googleTeam(t, "carol@acme.co.uk", true)
		if w := googleSignInAs(s, "carol@acme.co.uk", hd); w.Code != http.StatusFound || sessionCookieFrom(w) == nil {
			t.Fatalf("hd %q: status %d, body %s", hd, w.Code, w.Body)
		}
	}
}

func TestPersonalGoogleStillSignsIn(t *testing.T) {
	for name, c := range map[string]struct {
		email    string
		required bool
	}{
		"not_required":   {"carol@acme.co.uk", false},
		"outside_domain": {"carol@elsewhere.test", true},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, _ := googleTeam(t, c.email, c.required)
			if w := googleSignInAs(s, c.email, ""); w.Code != http.StatusFound || sessionCookieFrom(w) == nil {
				t.Fatalf("status %d, body %s", w.Code, w.Body)
			}
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGoogleSignInReadsTheWorkspaceDomain(t *testing.T) {
	for name, verified := range map[string]bool{"verified": true, "unverified": false} {
		t.Run(name, func(t *testing.T) {
			var redirects []string
			client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				body := `{"access_token":"t","token_type":"Bearer"}`
				if r.URL.Host == "oauth2.googleapis.com" {
					raw, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					form, err := url.ParseQuery(string(raw))
					if err != nil {
						return nil, err
					}
					redirects = append(redirects, form.Get("redirect_uri"))
				} else {
					body = `{"sub":"g-1","email":"carol@acme.co.uk","hd":"acme.co.uk","email_verified":false}`
					if verified {
						body = strings.Replace(body, "false", "true", 1)
					}
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)
			p := NewGoogleOAuth("id", "secret", googleLoginCallback)
			want := ""
			if verified {
				want = "carol@acme.co.uk"
			}

			g, ok := p.(googleSignIner)
			if !ok {
				t.Fatal("the Google provider does not report the Workspace domain at sign-in")
			}
			sub, email, hd, err := g.signIn(ctx, "c")
			if err != nil || sub != "g-1" || email != want || hd != "acme.co.uk" {
				t.Fatalf("signIn: %q %q %q %v", sub, email, hd, err)
			}
			if len(redirects) != 1 || redirects[0] != googleLoginCallback {
				t.Fatalf("code exchanges: %q", redirects)
			}
			if _, email, err := p.Identity(ctx, "c"); err != nil || email != want {
				t.Fatalf("Identity: %q %v", email, err)
			}
		})
	}
}
