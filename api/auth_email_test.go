package api

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// TestSignupRejectsMalformedEmail: signup validates the address, so junk and
// display-name forms are 400s and never reach the store.
func TestSignupRejectsMalformedEmail(t *testing.T) {
	for _, bad := range []string{"not-an-email", "foo@", "@test.com", "Foo <foo@test.com>", "a b@test.com"} {
		s, _ := authServer()
		w := httptest.NewRecorder()
		s.signup(w, credsReq("/api/auth/signup", bad, "correct-horse"))
		if w.Code != http.StatusBadRequest {
			t.Errorf("signup(%q): status %d, want 400", bad, w.Code)
		}
	}
}

// TestSignupUniformForTakenAndFreeEmail: a signup on an address that already has an account
// and one on a fresh address must return the same response: status, body and headers,
// Set-Cookie included, since a session for one and not the other answers the enumeration
// question as plainly as a 409 would.
// Whole headers are compared instead of a list of known ones, so a future change nobody
// predicted, such as stamping the new user's id into a Location, is caught.
func TestSignupUniformForTakenAndFreeEmail(t *testing.T) {
	s, as := authServer()
	seedUser(t, as, "taken@test.com", "correct-horse")

	wTaken := httptest.NewRecorder()
	s.signup(wTaken, credsReq("/api/auth/signup", "taken@test.com", "attacker-guess"))

	wFree := httptest.NewRecorder()
	s.signup(wFree, credsReq("/api/auth/signup", "free@test.com", "attacker-guess"))

	if wTaken.Code != wFree.Code {
		t.Errorf("status differs, enabling enumeration: taken=%d free=%d", wTaken.Code, wFree.Code)
	}
	if wTaken.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 for both", wTaken.Code)
	}
	if wTaken.Body.String() != wFree.Body.String() {
		t.Errorf("body differs, enabling enumeration:\ntaken=%q\nfree=%q",
			wTaken.Body.String(), wFree.Body.String())
	}
	if !reflect.DeepEqual(wTaken.Header(), wFree.Header()) {
		t.Errorf("headers differ, enabling enumeration:\ntaken=%v\nfree=%v",
			wTaken.Header(), wFree.Header())
	}
	if c := wFree.Header().Get("Set-Cookie"); c != "" {
		t.Errorf("signup issued a session (%q); the taken case cannot, so neither may", c)
	}
	// A signup that did nothing would look just as uniform as this one.
	wLogin := httptest.NewRecorder()
	s.login(wLogin, credsReq("/api/auth/login", "free@test.com", "attacker-guess"))
	if wLogin.Code != http.StatusOK {
		t.Errorf("login as the new account: status %d, want 200; signup created nothing", wLogin.Code)
	}
}

// TestSignupLeavesTakenAccountAlone: the uniform 200 must not be a real signup in
// disguise. A signup on a taken address changes nothing, so the owner's password
// still logs them in and the caller's guess does not.
func TestSignupLeavesTakenAccountAlone(t *testing.T) {
	s, as := authServer()
	seedUser(t, as, "taken@test.com", "correct-horse")

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "taken@test.com", "attacker-guess"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup: status %d, want 200", w.Code)
	}

	wGuess := httptest.NewRecorder()
	s.login(wGuess, credsReq("/api/auth/login", "taken@test.com", "attacker-guess"))
	if wGuess.Code != http.StatusUnauthorized {
		t.Errorf("login with the signup password: status %d, want 401; signup overwrote the account", wGuess.Code)
	}

	wOwner := httptest.NewRecorder()
	s.login(wOwner, credsReq("/api/auth/login", "taken@test.com", "correct-horse"))
	if wOwner.Code != http.StatusOK {
		t.Errorf("login with the original password: status %d, want 200", wOwner.Code)
	}
}

// TestSignupNormalizesEmailCase: an email is stored canonicalised (trimmed +
// lowercased), so a login in a different case finds the same account. Guards the
// case-sensitive store keys + OAuth linking-by-email identity hazard.
func TestSignupNormalizesEmailCase(t *testing.T) {
	s, _ := authServer()

	wSignup := httptest.NewRecorder()
	s.signup(wSignup, credsReq("/api/auth/signup", "  MixedCase@Test.COM ", "correct-horse"))
	if wSignup.Code != http.StatusOK {
		t.Fatalf("signup: status %d, want 200", wSignup.Code)
	}

	wLogin := httptest.NewRecorder()
	s.login(wLogin, credsReq("/api/auth/login", "mixedcase@test.com", "correct-horse"))
	if wLogin.Code != http.StatusOK {
		t.Fatalf("login with normalized-case email: status %d, want 200", wLogin.Code)
	}
}
