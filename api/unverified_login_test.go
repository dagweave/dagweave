// Password login refuses an unverified account, and the verification link is what lets one in instead. That pair closes the signup-then-login oracle.
package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

// postVerify builds the CSRF-carrying POST the SPA sends, which is the only
// shape verifyEmail will mint a session for.
func postVerify(token string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/auth/verify",
		strings.NewReader(`{"token":"`+token+`"}`))
	r.Header.Set("Content-Type", "application/json")
	return r
}

// signupThenLogin runs the two-request probe and hands back
// the login recorder, which is the response the attacker gets to compare.
func signupThenLogin(t *testing.T, s *Server, email, password string) *httptest.ResponseRecorder {
	t.Helper()
	wSignup := httptest.NewRecorder()
	s.signup(wSignup, credsReq("/api/auth/signup", email, password))
	if wSignup.Code != http.StatusOK {
		t.Fatalf("signup(%s): status %d, want 200", email, wSignup.Code)
	}
	wLogin := httptest.NewRecorder()
	s.login(wLogin, credsReq("/api/auth/login", email, password))
	return wLogin
}

// TestSignupThenLoginUniformForTakenAndFreeEmail closes the signup-then-login oracle. Signup already answers the same for both; this pins the second request too, so probing an address costs two requests and still tells the attacker nothing.
//
// The free address gets a real new account whose password is the one the caller just chose, and it must still refuse, because a brand new account is unverified and unverified accounts have no password login.
func TestSignupThenLoginUniformForTakenAndFreeEmail(t *testing.T) {
	s, as := verifyServerWithUser(t, "taken@test.com", "correct-horse")

	wTaken := signupThenLogin(t, s, "taken@test.com", "attacker-guess")
	wFree := signupThenLogin(t, s, "free@test.com", "attacker-guess")

	if wTaken.Code != wFree.Code {
		t.Errorf("login status differs, so signup+login still enumerates: taken=%d free=%d",
			wTaken.Code, wFree.Code)
	}
	if wTaken.Code != http.StatusUnauthorized {
		t.Errorf("login status = %d, want 401 for both", wTaken.Code)
	}
	if wTaken.Body.String() != wFree.Body.String() {
		t.Errorf("login body differs, so signup+login still enumerates:\ntaken=%q\nfree=%q",
			wTaken.Body.String(), wFree.Body.String())
	}
	if !reflect.DeepEqual(wTaken.Header(), wFree.Header()) {
		t.Errorf("login headers differ, so signup+login still enumerates:\ntaken=%v\nfree=%v",
			wTaken.Header(), wFree.Header())
	}
	if c := wFree.Header().Get("Set-Cookie"); c != "" {
		t.Errorf("login on the fresh account issued a session (%q); the taken case cannot, so neither may", c)
	}
	// Without an account behind it the matching 401s would prove nothing.
	if _, err := as.UserByEmail(context.Background(), "free@test.com"); err != nil {
		t.Fatalf("free@test.com has no account, so the uniform 401 proves nothing: %v", err)
	}
}

// TestUnverifiedPasswordLoginLooksLikeAWrongPassword is the no-new-oracle proof.
// Closing the old oracle is worthless if "right password, unverified" and "wrong
// password" answer differently, because that pair asks the same question. Both
// calls here name the same unverified account; only the password differs.
func TestUnverifiedPasswordLoginLooksLikeAWrongPassword(t *testing.T) {
	s, _ := verifyServerWithUser(t, "a@test.com", "correct-horse")

	wRight := httptest.NewRecorder()
	s.login(wRight, credsReq("/api/auth/login", "a@test.com", "correct-horse"))

	wWrong := httptest.NewRecorder()
	s.login(wWrong, credsReq("/api/auth/login", "a@test.com", "wrong-password"))

	if wRight.Code != wWrong.Code {
		t.Errorf("status tells the right password from the wrong one: right=%d wrong=%d",
			wRight.Code, wWrong.Code)
	}
	if wRight.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for both", wRight.Code)
	}
	if wRight.Body.String() != wWrong.Body.String() {
		t.Errorf("body tells the right password from the wrong one:\nright=%q\nwrong=%q",
			wRight.Body.String(), wWrong.Body.String())
	}
	if !reflect.DeepEqual(wRight.Header(), wWrong.Header()) {
		t.Errorf("headers tell the right password from the wrong one:\nright=%v\nwrong=%v",
			wRight.Header(), wWrong.Header())
	}
}

// TestUnverifiedLoginSpendsTheAccountBudget is the other half of that claim. refuseLogin charges the per-account bucket, so an unverified branch that skipped it would hit the 429 after a different number of attempts, and the throttle would answer the question the 401 refuses to.
func TestUnverifiedLoginSpendsTheAccountBudget(t *testing.T) {
	s, as := verifyServerWithUser(t, "unverified@test.com", "correct-horse")
	seedUser(t, as, "verified@test.com", "correct-horse")
	markVerified(t, s, "verified@test.com")

	rightButUnverified := attemptsBeforeThrottledWith(t, s, 113, "unverified@test.com", "correct-horse")
	plainWrongPassword := attemptsBeforeThrottledWith(t, s, 114, "verified@test.com", "not-the-password")

	if rightButUnverified != plainWrongPassword {
		t.Errorf("the unverified account throttles after %d attempts and a wrong password after %d; "+
			"the 429 now says which accounts are unverified", rightButUnverified, plainWrongPassword)
	}
}

// TestVerificationLinkLogsInOnce: the link is the only way into a new account, so it has to mint a session, and exactly one. The second use is refused even though the address is verified by then.
func TestVerificationLinkLogsInOnce(t *testing.T) {
	s, mm, as := verifyServer()

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "a@test.com", "password123"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup: status %d, want 200", w.Code)
	}
	tok := tokenIn(t, mm.verifyLink)

	wFirst := httptest.NewRecorder()
	s.verifyEmail(wFirst, postVerify(tok))
	if wFirst.Code != http.StatusOK {
		t.Fatalf("first click: status %d, want 200", wFirst.Code)
	}
	cookie := wFirst.Header().Get("Set-Cookie")
	if cookie == "" {
		t.Fatal("the link did not sign the user in; with password login closed to them, nothing else will")
	}
	if !strings.Contains(wFirst.Body.String(), `"signedIn":true`) {
		t.Errorf("first click body = %q, want signedIn true so the page knows to go to the app", wFirst.Body.String())
	}
	u, err := as.UserByEmail(context.Background(), "a@test.com")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if !u.EmailVerified {
		t.Error("the link did not confirm the address")
	}
	// A header is not a session: this proves the cookie resolves to the account.
	if got := sessionUserID(t, s, cookie); got != u.ID {
		t.Errorf("the link's session resolves to %q, want %q", got, u.ID)
	}

	wSecond := httptest.NewRecorder()
	s.verifyEmail(wSecond, postVerify(tok))
	if wSecond.Code != http.StatusBadRequest {
		t.Errorf("second click: status %d, want 400; the link is single use", wSecond.Code)
	}
	if c := wSecond.Header().Get("Set-Cookie"); c != "" {
		t.Errorf("second click issued a session (%q); a spent link must not be a standing way in", c)
	}
}

// TestVerificationLinkSupersededByAResend: asking for a second link kills the
// first. Otherwise every resend leaves another live key in the mailbox and the
// oldest mail keeps working for the rest of its hour.
func TestVerificationLinkSupersededByAResend(t *testing.T) {
	s, mm, as := verifyServer()

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "a@test.com", "password123"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup: status %d, want 200", w.Code)
	}
	first := tokenIn(t, mm.verifyLink)

	u, err := as.UserByEmail(context.Background(), "a@test.com")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	wResend := httptest.NewRecorder()
	s.resendVerification(wResend, reqAsUser(http.MethodPost, "", u))
	if wResend.Code != http.StatusOK {
		t.Fatalf("resend: status %d, want 200", wResend.Code)
	}
	second := tokenIn(t, mm.verifyLink)
	if second == first {
		t.Fatal("the resend reused the token, so there is nothing to supersede")
	}

	wOld := httptest.NewRecorder()
	s.verifyEmail(wOld, postVerify(first))
	if wOld.Code != http.StatusBadRequest {
		t.Errorf("the superseded link: status %d, want 400; a resend must retire the mail before it", wOld.Code)
	}
	if c := wOld.Header().Get("Set-Cookie"); c != "" {
		t.Errorf("the superseded link issued a session (%q)", c)
	}

	wNew := httptest.NewRecorder()
	s.verifyEmail(wNew, postVerify(second))
	if wNew.Code != http.StatusOK || wNew.Header().Get("Set-Cookie") == "" {
		t.Errorf("the newest link: status %d cookie=%q, want 200 with a session",
			wNew.Code, wNew.Header().Get("Set-Cookie"))
	}
}

// TestVerificationLinkOnAVerifiedAccountIsNotALogin: someone clicking a stale
// link out of an old mail is told the address is already confirmed, not signed
// in. The token still burns, so the click cannot be repeated either.
func TestVerificationLinkOnAVerifiedAccountIsNotALogin(t *testing.T) {
	s, mm, as := verifyServer()

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "a@test.com", "password123"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup: status %d, want 200", w.Code)
	}
	tok := tokenIn(t, mm.verifyLink)

	// GitHub sign-in and a finished reset both confirm an address this way.
	u, err := as.UserByEmail(context.Background(), "a@test.com")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if err := as.SetEmailVerified(context.Background(), u.ID); err != nil {
		t.Fatalf("set verified: %v", err)
	}

	wStale := httptest.NewRecorder()
	s.verifyEmail(wStale, postVerify(tok))
	if wStale.Code != http.StatusOK {
		t.Fatalf("stale link: status %d, want 200", wStale.Code)
	}
	if c := wStale.Header().Get("Set-Cookie"); c != "" {
		t.Errorf("a link to an already-verified account signed someone in (%q); an old mail is not a login", c)
	}
	if !strings.Contains(wStale.Body.String(), `"alreadyVerified":true`) {
		t.Errorf("stale link body = %q, want alreadyVerified true so the page can say so", wStale.Body.String())
	}
}

// TestVerificationLinkOnGETDoesNotSignIn: GET does not pass under the CSRF
// header, so an <img src=the-link> on a hostile page would otherwise drop
// somebody else's session into a victim's browser. GET still confirms the address.
func TestVerificationLinkOnGETDoesNotSignIn(t *testing.T) {
	s, mm, as := verifyServer()

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "a@test.com", "password123"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup: status %d, want 200", w.Code)
	}
	tok := tokenIn(t, mm.verifyLink)

	wGet := httptest.NewRecorder()
	s.verifyEmail(wGet, httptest.NewRequest(http.MethodGet, "/api/auth/verify?token="+url.QueryEscape(tok), nil))
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET verify: status %d, want 200", wGet.Code)
	}
	if c := wGet.Header().Get("Set-Cookie"); c != "" {
		t.Errorf("GET minted a session (%q); only the CSRF-guarded POST may", c)
	}
	u, err := as.UserByEmail(context.Background(), "a@test.com")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if !u.EmailVerified {
		t.Error("GET did not confirm the address")
	}
}

// TestVerifiedAccountStillLogsInWithItsPassword is the anti-vacuity test for the whole file: every 401 above would also pass if login were broken.
func TestVerifiedAccountStillLogsInWithItsPassword(t *testing.T) {
	s, _ := verifyServerWithUser(t, "a@test.com", "correct-horse")
	markVerified(t, s, "a@test.com")

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "a@test.com", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("verified login: status %d, want 200", w.Code)
	}
	if w.Header().Get("Set-Cookie") == "" {
		t.Error("verified login issued no session")
	}
}

// TestPasswordResetConfirmsTheAddress: an unverified user who forgot their
// password would otherwise reset it and still be shut out of password login,
// with nothing on screen explaining why. Clicking the reset link proves the same
// mailbox control the verification link does, so it counts.
func TestPasswordResetConfirmsTheAddress(t *testing.T) {
	s, mm, as := verifyServerWithMailer(t, "a@test.com", "old-password")

	wReq := httptest.NewRecorder()
	s.passwordResetRequest(wReq, jsonPost("/api/auth/password/reset-request", `{"email":"a@test.com"}`, "203.0.113.7:1111"))
	if wReq.Code != http.StatusOK {
		t.Fatalf("reset-request: status %d, want 200", wReq.Code)
	}
	tok := tokenIn(t, mm.resetLink)

	wConfirm := httptest.NewRecorder()
	s.passwordResetConfirm(wConfirm, jsonPost("/api/auth/password/reset",
		`{"token":"`+tok+`","password":"new-password"}`, "203.0.113.7:1111"))
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("reset: status %d, want 200", wConfirm.Code)
	}

	u, err := as.UserByEmail(context.Background(), "a@test.com")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if !u.EmailVerified {
		t.Fatal("the reset left the address unconfirmed, so the new password still cannot log in")
	}
	wLogin := httptest.NewRecorder()
	s.login(wLogin, credsReq("/api/auth/login", "a@test.com", "new-password"))
	if wLogin.Code != http.StatusOK {
		t.Errorf("login after reset: status %d, want 200; the reset was a dead end", wLogin.Code)
	}
}

// TestVerificationOffLeavesPasswordLoginAlone: with the flag off there is no
// link to let anyone in, so refusing unverified accounts would shut out every
// self-hosted deployment that never wired a mailer.
func TestVerificationOffLeavesPasswordLoginAlone(t *testing.T) {
	s, as := authServer()
	seedUser(t, as, "a@test.com", "correct-horse")

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "a@test.com", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("login with verification off: status %d, want 200", w.Code)
	}
	if w.Header().Get("Set-Cookie") == "" {
		t.Error("login with verification off issued no session")
	}
}

// --- helpers -------------------------------------------------------------

// verifyServerWithUser is verifyServer plus one seeded, still-unverified account.
func verifyServerWithUser(t *testing.T, email, password string) (*Server, *auth.MemoryStore) {
	t.Helper()
	s, _, as := verifyServer()
	seedUser(t, as, email, password)
	return s, as
}

// verifyServerWithMailer is verifyServerWithUser when the test also has to read
// the mail that went out.
func verifyServerWithMailer(t *testing.T, email, password string) (*Server, *capturingMailer, *auth.MemoryStore) {
	t.Helper()
	s, mm, as := verifyServer()
	seedUser(t, as, email, password)
	return s, mm, as
}

func markVerified(t *testing.T, s *Server, email string) {
	t.Helper()
	ctx := context.Background()
	u, err := s.Auth.Store.UserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("lookup %s: %v", email, err)
	}
	if err := s.Auth.Tokens.SetEmailVerified(ctx, u.ID); err != nil {
		t.Fatalf("verify %s: %v", email, err)
	}
}

// attemptsBeforeThrottledWith is attemptsBeforeThrottled with the password left
// to the caller, so the same count can be taken for a right one and a wrong one.
func attemptsBeforeThrottledWith(t *testing.T, s *Server, subnet int, email, password string) int {
	t.Helper()
	for i := 0; i < authBurst+5; i++ {
		if loginFromFreshIP(s, subnet, i+1, email, password) == http.StatusTooManyRequests {
			return i
		}
	}
	t.Fatalf("%s was never throttled in %d attempts", email, authBurst+5)
	return 0
}

// sessionUserID resolves the token in a Set-Cookie header back to a user id, so
// a test can prove the cookie is a working session and not just a header.
func sessionUserID(t *testing.T, s *Server, setCookie string) string {
	t.Helper()
	header := http.Header{}
	header.Add("Cookie", strings.SplitN(setCookie, ";", 2)[0])
	c, err := (&http.Request{Header: header}).Cookie(s.sessionCookieName())
	if err != nil {
		t.Fatalf("no %s cookie in %q: %v", s.sessionCookieName(), setCookie, err)
	}
	id, err := s.Auth.Sessions.Verify(context.Background(), c.Value)
	if err != nil {
		t.Fatalf("the cookie is not a live session: %v", err)
	}
	return id
}
