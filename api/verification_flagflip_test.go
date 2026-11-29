// Accounts created while EMAIL_VERIFICATION_ENABLED is off must still work on a server with it on. Each one is made through signup with the flag off, then read by a server with the flag on.
package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// flipServer returns two servers over one auth store: one with the flag off and no token store or mailer wired, and one with EMAIL_VERIFICATION_ENABLED on. A flip is a restart, so the rows carry over and the wiring does not.
func flipServer() (before, after *Server, as *auth.MemoryStore) {
	as = auth.NewMemoryStore()
	ws := store.NewMemory()
	before = &Server{Store: ws, Auth: &Auth{Sessions: auth.NewSessions(as, 0), Store: as}}
	after = &Server{Store: ws, Auth: &Auth{
		Sessions:          auth.NewSessions(as, 0),
		Store:             as,
		EmailVerification: true,
		Tokens:            as,
		Mailer:            &capturingMailer{},
		BaseURL:           "https://app.test",
	}}
	return before, after, as
}

// signupThrough runs a signup against s and insists it was accepted, since every
// assertion afterwards is about the account it was supposed to create.
func signupThrough(t *testing.T, s *Server, email, password string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", email, password))
	if w.Code != http.StatusOK {
		t.Fatalf("signup(%s) on that server: status %d, want 200", email, w.Code)
	}
}

// TestTheFlagFlipDoesNotLockOutTheAccountsThatPredateIt checks that turning the flag on does not lock out existing accounts.
//
// Signup never set EmailVerified and the column defaults to false, so accounts made while the flag was off are unverified. Password login is shut for unverified accounts and the resend route needs a session, so the flip would remove both login and the way back. The account is built by the real signup handler; the flag moves, not the row. The twin at the bottom shows the unverified-login rule still exists.
func TestTheFlagFlipDoesNotLockOutTheAccountsThatPredateIt(t *testing.T) {
	before, after, as := flipServer()
	signupThrough(t, before, "alan@example.test", "correct horse")

	// Before the flip.
	w := httptest.NewRecorder()
	before.login(w, credsReq("/api/auth/login", "alan@example.test", "correct horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("login before the flip: status %d, want 200; the password is wrong, so nothing below is about the flag", w.Code)
	}

	// After the deploy that turns the flag on. Same row, same password.
	w = httptest.NewRecorder()
	after.login(w, credsReq("/api/auth/login", "alan@example.test", "correct horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("login after the flip: status %d, want 200; turning EMAIL_VERIFICATION_ENABLED on has locked out an account that predates it, and resend is behind the session it just lost", w.Code)
	}
	if id := sessionUserID(t, after, w.Header().Get("Set-Cookie")); id == "" {
		t.Fatal("the post-flip login set no usable session cookie")
	}
	u, err := as.UserByEmail(t.Context(), "alan@example.test")
	if err != nil {
		t.Fatalf("read the account back: %v", err)
	}
	if !u.EmailVerified {
		t.Fatal("the account is still unverified in the store, so the login above passed for some other reason than the one under test")
	}

	// An account created after the flip was asked to confirm, and did not.
	signupThrough(t, after, "newcomer@example.test", "correct horse")
	w = httptest.NewRecorder()
	after.login(w, credsReq("/api/auth/login", "newcomer@example.test", "correct horse"))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("login by an account created after the flip: status %d, want 401; it was mailed a link and never clicked it, and unverified accounts cannot log in by password", w.Code)
	}
}
