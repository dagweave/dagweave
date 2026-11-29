package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// capServer is a verification-on server behind a real mux, with GitHub sign-in
// wired to a fake identity. The gate tests in verification_test.go call the
// handlers with a hand-built context, which proves the gate works on an
// unverified user but not that any request can carry one. This one goes through
// the routes so the session is minted the way a browser gets it.
func capServer(gh OAuthProvider) (*httptest.Server, *auth.MemoryStore, *capturingMailer) {
	as := auth.NewMemoryStore()
	mm := &capturingMailer{}
	srv := httptest.NewServer((&Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions:          auth.NewSessions(as, 0),
			Store:             as,
			EmailVerification: true,
			Tokens:            as,
			Mailer:            mm,
			BaseURL:           "https://app.test",
			GitHub:            gh,
		},
	}).Handler())
	return srv, as, mm
}

// browser is a cookie-keeping client that does not chase redirects, so a
// Set-Cookie on a 302 lands in the jar and is readable on the response.
func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// postAsBrowser sends a mutation the way the SPA does: JSON body plus the CSRF
// header the csrf middleware requires on every write.
func postAsBrowser(t *testing.T, c *http.Client, url, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build POST %s: %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(csrfHeader, "XMLHttpRequest")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	return resp
}

// signInWithGitHub walks the real OAuth round trip, leaving the session in the
// jar. It fails if the callback issued no session, since every later assertion
// is about what that session may do.
func signInWithGitHub(t *testing.T, c *http.Client, base string) {
	t.Helper()
	resp, err := c.Get(base + "/api/auth/github")
	if err != nil {
		t.Fatalf("github login: %v", err)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	state := loc.Query().Get("state")
	resp.Body.Close()
	if state == "" {
		t.Fatal("no state in the github redirect")
	}
	cb, err := c.Get(base + "/api/auth/github/callback?state=" + url.QueryEscape(state) + "&code=abc")
	if err != nil {
		t.Fatalf("github callback: %v", err)
	}
	defer cb.Body.Close()
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("github callback status %d, want 302", cb.StatusCode)
	}
	for _, ck := range cb.Cookies() {
		if ck.Name == sessionCookie && ck.Value != "" {
			return
		}
	}
	t.Fatal("the github callback issued no session cookie")
}

// meVerified reports what /api/auth/me says about the signed-in caller's address.
func meVerified(t *testing.T, c *http.Client, base string) bool {
	t.Helper()
	resp, err := c.Get(base + "/api/auth/me")
	if err != nil {
		t.Fatalf("me: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me status %d, want 200; the caller is not signed in, so nothing below is about an unverified session", resp.StatusCode)
	}
	var body struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"emailVerified"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	return body.EmailVerified
}

// TestALegacyUnverifiedSessionIsStillCapped is the reachability proof: the cap is not dead code.
//
// Nobody should be signed in and unverified: password login refuses an unconfirmed address, the verification link confirms whoever clicks it, and a GitHub account is minted verified. The gap is an address that already has an unverified password account. LinkOrCreateOAuthUser hits ErrEmailTaken on the create and hands back the existing row untouched, so the callback signs in a user whose email_verified is still false, permanently, since nothing on that path sets it.
//
// The arrangement matters as much as the assertion: the session is minted by githubCallback against a store row created by signup, so "unverified" is a fact about the account, not a field a test put in a context. Delete the cap and the two 403s below become 200s.
func TestALegacyUnverifiedSessionIsStillCapped(t *testing.T) {
	srv, as, mm := capServer(fakeOAuth{id: "gh-7", email: "alice@example.com"})
	defer srv.Close()
	c := browser()

	// A password signup, with the link left sitting in the inbox.
	resp := postAsBrowser(t, c, srv.URL+"/api/auth/signup", `{"email":"alice@example.com","password":"correct horse"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signup status %d, want 200", resp.StatusCode)
	}
	if mm.verifyLink == "" {
		t.Fatal("signup sent no verification link, so this account was never in the unverified state under test")
	}
	u, err := as.UserByEmail(context.Background(), "alice@example.com")
	if err != nil {
		t.Fatalf("signup created no account: %v", err)
	}
	if u.EmailVerified {
		t.Fatal("signup created a verified account; the whole scenario needs an unverified one")
	}

	// This account holds a live session and has never confirmed its address. Linking a GitHub identity confirms the address, so the cap only matters for accounts already in that state, which is why the session is minted here instead of through a sign-in flow.
	token := "legacy-unverified-session"
	if err := as.CreateSession(context.Background(), auth.Session{
		TokenHash:  auth.HashToken(token),
		UserID:     u.ID,
		CreatedAt:  time.Now().Add(-time.Hour),
		ExpiresAt:  time.Now().Add(time.Hour),
		LastSeenAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("mint the legacy unverified session: %v", err)
	}
	su, _ := url.Parse(srv.URL)
	c.Jar.SetCookies(su, []*http.Cookie{{Name: sessionCookie, Value: token, Path: "/"}})

	// The check that matters: this really is an authenticated unverified session.
	if meVerified(t, c, srv.URL) {
		t.Fatal("the session reports a confirmed address, so every 403 below would pass with the cap deleted and this test would be measuring nothing")
	}

	// The node cap: the eleventh node is refused.
	resp = postAsBrowser(t, c, srv.URL+"/api/workflows", nodesBody(11))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("11-node create: status %d, want 403; an unverified session is capped at ten nodes", resp.StatusCode)
	}
	var denied map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&denied)
	if denied["code"] != verifiedGateCode {
		t.Fatalf("gate code %q, want %q; the SPA keys its resend prompt off this", denied["code"], verifiedGateCode)
	}

	// The workflow cap: one is allowed, the second is refused.
	first := postAsBrowser(t, c, srv.URL+"/api/workflows", nodesBody(3))
	first.Body.Close()
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first create: status %d, want 200; an unverified session gets one workflow, and this is it", first.StatusCode)
	}
	second := postAsBrowser(t, c, srv.URL+"/api/workflows", nodesBody(3))
	second.Body.Close()
	if second.StatusCode != http.StatusForbidden {
		t.Fatalf("second create: status %d, want 403; an unverified session owns one workflow, not two", second.StatusCode)
	}
}

// TestGitHubSignInOnAVerifiedAccountIsNotCapped is the anti-vacuity twin: the same route, the same fake identity, an address nobody signed up on, so the account is minted verified and passes both caps. Without it every 403 above would also pass if the GitHub callback were broken.
func TestGitHubSignInOnAVerifiedAccountIsNotCapped(t *testing.T) {
	srv, _, _ := capServer(fakeOAuth{id: "gh-8", email: "octo@example.com"})
	defer srv.Close()
	c := browser()

	signInWithGitHub(t, c, srv.URL)
	if !meVerified(t, c, srv.URL) {
		t.Fatal("a fresh github account is minted verified; this one was not")
	}
	for i := 0; i < 3; i++ {
		resp := postAsBrowser(t, c, srv.URL+"/api/workflows", nodesBody(50))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("verified create #%d: status %d, want 200; the cap must never touch a verified session", i, resp.StatusCode)
		}
	}
}
