// The round trip that unlocks enforcement. A Google account on the wrong domain
// must not verify a team: the step proves the typed domain is really theirs
// before anybody can be locked out by it.
package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

// doWith is do() with more than one cookie, which the callback needs: the session and the verification state.
func doWith(t *testing.T, s *Server, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.Header.Set(csrfHeader, "dagweave")
	for _, c := range cookies {
		if c != nil {
			r.AddCookie(c)
		}
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// fakeGoogle is fakeOAuth plus the two halves of the verification round trip, which only Google has.
type fakeGoogle struct {
	fakeOAuth
	hd string
	// verifyRedirect is the callback the domain check has to come back to, distinct from the login one on the embedded fake.
	verifyRedirect string
}

func (f fakeGoogle) signIn(context.Context, string) (string, string, string, error) {
	return f.id, f.email, f.hd, f.err
}

func (f fakeGoogle) HostedDomain(context.Context, string) (string, error) { return f.hd, nil }

func (f fakeGoogle) VerifyAuthCodeURL(state string) string {
	return fakeOAuth{redirect: f.verifyRedirect}.AuthCodeURL(state)
}

// The two callbacks the Google client is registered for, only one of which stamps anything.
const (
	googleLoginCallback  = "https://app.test/api/auth/google/callback"
	googleVerifyCallback = "https://app.test/api/auth/sso/verify/callback"
)

// googleOn is the provider wired the way main.go wires it, with both callbacks set and a hosted domain to report.
func googleOn(hd string) fakeGoogle {
	return fakeGoogle{
		fakeOAuth:      fakeOAuth{redirect: googleLoginCallback},
		hd:             hd,
		verifyRedirect: googleVerifyCallback,
	}
}

func TestSSOVerifyStampsOnlyTheDomainTheTeamClaimed(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	ctx := context.Background()

	alice, err := as.UserByEmail(ctx, "alice@test")
	if err != nil {
		t.Fatalf("look up alice: %v", err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: alice.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatalf("membership: %v", err)
	}
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "alice@test", HDDomain: "acme.co.uk"}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	cookie := issueCookie(t, s, as, "alice@test")

	// Start the round trip and keep the state the server minted.
	start := func() (string, *http.Cookie) {
		t.Helper()
		w := do(t, s, http.MethodGet, "/api/teams/alice@test/sso/verify", "", cookie)
		if w.Code != http.StatusFound {
			t.Fatalf("start verify: status %d, body %s", w.Code, w.Body)
		}
		loc, _ := url.Parse(w.Header().Get("Location"))
		var verify *http.Cookie
		for _, c := range w.Result().Cookies() {
			if strings.HasSuffix(c.Name, ssoVerifyCookie) {
				verify = c
			}
		}
		if verify == nil {
			t.Fatal("no verification cookie, so the callback has no team to act on")
		}
		// The login callback signs the admin in on a live login state cookie and never stamps verified_at, so enforcement stays blocked forever.
		if got := loc.Query().Get("redirect_uri"); got != googleVerifyCallback {
			t.Fatalf("the authorize URL sends Google to %q, want the verification callback %q", got, googleVerifyCallback)
		}
		return loc.Query().Get("state"), verify
	}

	// A Google account on somebody else's domain proves nothing.
	s.Auth.Google = googleOn("globex.example")
	state, verify := start()
	w := doWith(t, s, "/api/auth/sso/verify/callback?state="+url.QueryEscape(state)+"&code=abc", cookie, verify)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a Google account on the wrong domain verified the team: status %d, body %s", w.Code, w.Body)
	}
	conn, _ := as.SSOConnectionByTeam(ctx, "alice@test")
	if conn.VerifiedAt != nil {
		t.Fatal("the refused round trip stamped the connection anyway")
	}

	// A personal account has no hosted domain at all, which is the same refusal.
	s.Auth.Google = googleOn("")
	state, verify = start()
	if w := doWith(t, s, "/api/auth/sso/verify/callback?state="+url.QueryEscape(state)+"&code=abc", cookie, verify); w.Code != http.StatusBadRequest {
		t.Fatalf("a personal gmail account verified a Workspace domain: status %d", w.Code)
	}

	// The right domain stamps it, and only then can enforcement go on.
	s.Auth.Google = googleOn("ACME.co.uk")
	state, verify = start()
	if w := doWith(t, s, "/api/auth/sso/verify/callback?state="+url.QueryEscape(state)+"&code=abc", cookie, verify); w.Code != http.StatusOK {
		t.Fatalf("the matching domain was refused: status %d, body %s", w.Code, w.Body)
	}
	conn, _ = as.SSOConnectionByTeam(ctx, "alice@test")
	if conn.VerifiedAt == nil {
		t.Fatal("the matching round trip left the connection unverified, so enforcement can never be turned on")
	}
	if err := as.SetSSOEnforced(ctx, "alice@test", true); err != nil {
		t.Fatalf("enforcement still refused after a good verification: %v", err)
	}

	// A forged state cannot stand in for the round trip.
	_, verify = start()
	if w := doWith(t, s, "/api/auth/sso/verify/callback?state=forged&code=abc", cookie, verify); w.Code != http.StatusBadRequest {
		t.Fatalf("a forged state was accepted: status %d", w.Code)
	}
}

// TestGoogleProviderKeepsTheTwoCallbacksApart is the same claim about the real
// client rather than the fake: one registered redirect URL configures both, and
// the login flow keeps the one Google already knows.
func TestGoogleProviderKeepsTheTwoCallbacksApart(t *testing.T) {
	p, ok := NewGoogleOAuth("id", "secret", googleLoginCallback).(ssoVerifyProvider)
	if !ok {
		t.Fatal("the Google provider cannot run a verification round trip")
	}
	redirectOf := func(raw string) string {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		return u.Query().Get("redirect_uri")
	}
	if got := redirectOf(p.VerifyAuthCodeURL("st")); got != googleVerifyCallback {
		t.Errorf("verification redirect_uri is %q, want %q", got, googleVerifyCallback)
	}
	if got := redirectOf(p.(OAuthProvider).AuthCodeURL("st")); got != googleLoginCallback {
		t.Errorf("login redirect_uri is %q, want %q: the login flow moved", got, googleLoginCallback)
	}
}
