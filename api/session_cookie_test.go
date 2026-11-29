package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// sessionCookieOf pulls the session cookie off a recorded response, whatever it
// is called, so a test can assert the name rather than assume it.
func sessionCookieOf(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range (&http.Response{Header: w.Header()}).Cookies() {
		if c.Name == sessionCookie || c.Name == hostPrefix+sessionCookie {
			return c
		}
	}
	t.Fatalf("no session cookie in %v", w.Header().Values("Set-Cookie"))
	return nil
}

// TestSessionCookieIsHostPrefixed: a document on a sibling subdomain can write a
// Domain=dagweave.com cookie called dagweave_session, and the server then receives two cookies of that
// name with nothing to tell them apart. __Host- makes the planted one impossible to create, and the
// browser only honours it on a Secure, path-/, Domain-less cookie, so assert all three.
func TestSessionCookieIsHostPrefixed(t *testing.T) {
	s, as := authServer()
	s.Auth.SecureCookie = true
	seedUser(t, as, "user@test", "correct-horse")

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "user@test", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("login: status %d, want 200", w.Code)
	}

	c := sessionCookieOf(t, w)
	if c.Name != hostPrefix+sessionCookie {
		t.Errorf("session cookie is %q, want %q: a sibling subdomain can forge that name", c.Name, hostPrefix+sessionCookie)
	}
	if !c.Secure || c.Path != "/" || c.Domain != "" {
		t.Errorf("cookie secure=%v path=%q domain=%q: a browser rejects a __Host- cookie unless all three hold", c.Secure, c.Path, c.Domain)
	}
}

// TestTossedSessionCookieDoesNotAuthenticate: the cookie a sibling subdomain is
// able to plant is necessarily the bare-named one, because Domain= and __Host-
// cannot both appear. So the bare name must buy nothing on a Secure deployment.
func TestTossedSessionCookieDoesNotAuthenticate(t *testing.T) {
	s, as := authServer()
	s.Auth.SecureCookie = true
	seedUser(t, as, "user@test", "correct-horse")

	wLogin := httptest.NewRecorder()
	s.login(wLogin, credsReq("/api/auth/login", "user@test", "correct-horse"))
	token := sessionCookieOf(t, wLogin).Value

	r := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	s.me(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("a cookie named %q authenticated (status %d): that is the name a sibling host can set", sessionCookie, w.Code)
	}
}

// TestSessionCookieBareOnPlainHTTP: __Host- requires Secure, so the local http
// dev path has to keep the unprefixed name or the browser drops the cookie and
// nobody can log in at all.
func TestSessionCookieBareOnPlainHTTP(t *testing.T) {
	s, as := authServer() // SecureCookie defaults false
	seedUser(t, as, "user@test", "correct-horse")

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "user@test", "correct-horse"))
	if got := sessionCookieOf(t, w).Name; got != sessionCookie {
		t.Errorf("insecure-cookie deployment named it %q, want %q: a browser would reject a non-Secure __Host- cookie", got, sessionCookie)
	}
}
