package api

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

type fakeOAuth struct {
	id, email string
	// redirect is where the provider would send the browser back, carried in the authorize URL the way a real one carries it.
	redirect string
	err      error
}

func (f fakeOAuth) AuthCodeURL(state string) string {
	return "https://github.test/login/oauth/authorize?redirect_uri=" + url.QueryEscape(f.redirect) + "&state=" + url.QueryEscape(state)
}

func (f fakeOAuth) Identity(context.Context, string) (string, string, error) {
	return f.id, f.email, f.err
}

// TestGitHubOAuthLogin covers the full flow: login redirects to GitHub
// with a state cookie, a callback with the matching state signs the user in
// (session cookie + account created), and a mismatched state is rejected.
func TestGitHubOAuthLogin(t *testing.T) {
	authStore := auth.NewMemoryStore()
	srv := httptest.NewServer((&Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions: auth.NewSessions(authStore, 0),
			Store:    authStore,
			GitHub:   fakeOAuth{id: "gh-1", email: "octo@example.com"},
		},
	}).Handler())
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// Login redirects to GitHub and sets a state cookie (kept by the jar).
	resp, err := client.Get(srv.URL + "/api/auth/github")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("login status %d, want 302", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	state := loc.Query().Get("state")
	resp.Body.Close()
	if state == "" {
		t.Fatal("no state in the redirect URL")
	}

	// Before the good callback, which clears the state cookie: with none left a 400 only says the cookie was gone.
	bad, err := client.Get(srv.URL + "/api/auth/github/callback?state=forged&code=abc")
	if err != nil {
		t.Fatalf("bad callback: %v", err)
	}
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("mismatched-state status %d, want 400; the compare against the cookie is all that stops a cross-site page trading its own code for a session in this browser", bad.StatusCode)
	}
	bad.Body.Close()

	// The callback with the matching state signs in.
	cb, err := client.Get(srv.URL + "/api/auth/github/callback?state=" + url.QueryEscape(state) + "&code=abc")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("callback status %d, want 302", cb.StatusCode)
	}
	hasSession := false
	for _, c := range cb.Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			hasSession = true
		}
	}
	cb.Body.Close()
	if !hasSession {
		t.Fatal("callback did not set a session cookie")
	}
	if u, err := authStore.UserByIdentity(context.Background(), auth.ProviderGitHub, "gh-1"); err != nil || u.Email != "octo@example.com" {
		t.Fatalf("github account not created: u=%+v err=%v", u, err)
	}
}

// TestGitHubCallbackBlamesTheCallerForAnUnverifiedAddress: the provider returns
// "" when GitHub has no primary-verified address, and the refusal that follows
// is the caller's to fix, so it answers 400 while the other link-step failures
// answer 500. The 302 in the test above is the twin: with the callback simply
// broken this 400 would pass on its own.
func TestGitHubCallbackBlamesTheCallerForAnUnverifiedAddress(t *testing.T) {
	authStore := auth.NewMemoryStore()
	srv := httptest.NewServer((&Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions: auth.NewSessions(authStore, 0),
			Store:    authStore,
			GitHub:   fakeOAuth{id: "gh-2"},
		},
	}).Handler())
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(srv.URL + "/api/auth/github")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	state := loc.Query().Get("state")
	resp.Body.Close()

	cb, err := client.Get(srv.URL + "/api/auth/github/callback?state=" + url.QueryEscape(state) + "&code=abc")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	defer cb.Body.Close()
	if cb.StatusCode != http.StatusBadRequest {
		t.Fatalf("callback with an unverified primary address: status %d, want 400", cb.StatusCode)
	}
}

// TestTwoProvidersDoNotShareAStateCookie checks that the cookie name carries the
// provider. On one shared name, a Google login opened in a second tab would
// overwrite the GitHub state the first tab was still holding, and that tab's
// callback would fail a CSRF check nothing had attacked. A GitHub callback would
// also accept a state minted for Google.
func TestTwoProvidersDoNotShareAStateCookie(t *testing.T) {
	authStore := auth.NewMemoryStore()
	srv := httptest.NewServer((&Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions: auth.NewSessions(authStore, 0),
			Store:    authStore,
			GitHub:   fakeOAuth{id: "gh-7", email: "octo@example.com"},
			Google:   fakeOAuth{id: "goog-7", email: "person@acme.co.uk"},
		},
	}).Handler())
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	start := func(provider string) string {
		t.Helper()
		resp, err := client.Get(srv.URL + "/api/auth/" + provider)
		if err != nil {
			t.Fatalf("%s login: %v", provider, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("%s login status %d, want 302", provider, resp.StatusCode)
		}
		loc, _ := url.Parse(resp.Header.Get("Location"))
		state := loc.Query().Get("state")
		if state == "" {
			t.Fatalf("%s login put no state in the redirect", provider)
		}
		return state
	}

	ghState := start("github")
	// The second flow must not clobber the first.
	googleState := start("google")
	if ghState == googleState {
		t.Fatal("both flows minted the same state, so this test proves nothing about separate cookies")
	}

	cb, err := client.Get(srv.URL + "/api/auth/github/callback?state=" + url.QueryEscape(ghState) + "&code=abc")
	if err != nil {
		t.Fatalf("github callback: %v", err)
	}
	defer cb.Body.Close()
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("github callback status %d after a google login in the same browser, want 302: the google flow took the github state cookie with it", cb.StatusCode)
	}
	if _, err := authStore.UserByIdentity(context.Background(), auth.ProviderGitHub, "gh-7"); err != nil {
		t.Fatalf("the github identity was not linked: %v", err)
	}

	gcb, err := client.Get(srv.URL + "/api/auth/google/callback?state=" + url.QueryEscape(googleState) + "&code=abc")
	if err != nil {
		t.Fatalf("google callback: %v", err)
	}
	defer gcb.Body.Close()
	if gcb.StatusCode != http.StatusFound {
		t.Fatalf("google callback status %d, want 302", gcb.StatusCode)
	}
	if _, err := authStore.UserByIdentity(context.Background(), auth.ProviderGoogle, "goog-7"); err != nil {
		t.Fatalf("the google identity was not linked: %v", err)
	}
}

// An install with "request user authorization" comes back to the one redirect URI, and goes on to the claim page untouched.
// A deployment with the App and no Sign in with GitHub needs that URI too, or the install ends on a 404.
func TestGitHubInstallCallbackGoesToTheClaimPage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		github OAuthProvider
		claims installationClaimSource
	}{
		{"with GitHub sign-in", fakeOAuth{id: "gh-1", email: "octo@example.com"}, nil},
		{"with the App alone", nil, fakeClaimSource{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authStore := auth.NewMemoryStore()
			srv := httptest.NewServer((&Server{
				Store: store.NewMemory(),
				Auth: &Auth{
					Sessions: auth.NewSessions(authStore, 0),
					Store:    authStore,
					GitHub:   tc.github,
				},
				githubClaims: tc.claims,
			}).Handler())
			defer srv.Close()
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

			resp, err := client.Get(srv.URL + "/api/auth/github/callback?code=abc&installation_id=42&setup_action=install")
			if err != nil {
				t.Fatalf("callback: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusFound {
				t.Fatalf("status %d, want 302 to the claim page", resp.StatusCode)
			}
			if got, want := resp.Header.Get("Location"), "/github/setup?code=abc&installation_id=42&setup_action=install"; got != want {
				t.Fatalf("Location %q, want %q", got, want)
			}
			if len(resp.Cookies()) != 0 {
				t.Fatalf("an install hand-off set cookies %v; it must not touch the sign-in state", resp.Cookies())
			}
		})
	}
}

// TestOAuthCallbackReturnsToThePageSignInStartedFrom: a signed-out /admin?team=<id>
// returns there after Google instead of landing on /. An address that leaves this
// site must not be followed, which is the other half of the guard.
func TestOAuthCallbackReturnsToThePageSignInStartedFrom(t *testing.T) {
	for _, tc := range []struct{ name, next, want string }{
		{"a page with a query", "/admin?team=t_1&x=y", "/admin?team=t_1&x=y"},
		{"nothing asked", "", "/"},
		{"another site", "https://evil.test/", "/"},
		{"a protocol-relative address", "//evil.test/", "/"},
		{"a backslash", `/\evil.test`, "/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authStore := auth.NewMemoryStore()
			srv := httptest.NewServer((&Server{
				Store: store.NewMemory(),
				Auth: &Auth{
					Sessions: auth.NewSessions(authStore, 0),
					Store:    authStore,
					GitHub:   fakeOAuth{id: "gh-n", email: "next@example.com"},
				},
			}).Handler())
			defer srv.Close()
			jar, _ := cookiejar.New(nil)
			client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

			q := ""
			if tc.next != "" {
				q = "?next=" + url.QueryEscape(tc.next)
			}
			resp, err := client.Get(srv.URL + "/api/auth/github" + q)
			if err != nil {
				t.Fatal(err)
			}
			loc, _ := url.Parse(resp.Header.Get("Location"))
			resp.Body.Close()
			cb, err := client.Get(srv.URL + "/api/auth/github/callback?code=abc&state=" + url.QueryEscape(loc.Query().Get("state")))
			if err != nil {
				t.Fatal(err)
			}
			cb.Body.Close()
			if got := cb.Header.Get("Location"); got != tc.want {
				t.Fatalf("sent to %q, want %q", got, tc.want)
			}
		})
	}
}
