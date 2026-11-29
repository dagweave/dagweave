package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// mfaServer builds an auth-on, MFA-on Server backed by the in-memory stores.
func mfaServer() (*Server, *auth.MemoryStore) {
	as := auth.NewMemoryStore()
	s := &Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions: auth.NewSessions(as, 0),
			Store:    as,
			MFA:      true,
			MFAStore: as,
		},
	}
	return s, as
}

// jsonReq builds a POST with a raw JSON body.
func jsonReq(target, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, bytes.NewReader([]byte(body)))
	r.Header.Set("Content-Type", "application/json")
	return r
}

// totpCode returns the current valid code for a secret.
func totpCode(t *testing.T, secret string) string {
	t.Helper()
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	return code
}

// enrollAndConfirm runs the authed enroll+confirm handlers for u and returns the
// user's confirmed TOTP secret and the one-shot recovery codes.
func enrollAndConfirm(t *testing.T, s *Server, u auth.User) (secret string, recovery []string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.enrollTOTP(w, reqAsUser(http.MethodPost, "", u))
	if w.Code != http.StatusOK {
		t.Fatalf("enroll status %d, want 200 (%s)", w.Code, w.Body)
	}
	var er struct {
		Secret string `json:"secret"`
		QR     string `json:"qr"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &er); err != nil {
		t.Fatalf("decode enroll: %v", err)
	}
	if er.Secret == "" || !bytes.HasPrefix([]byte(er.QR), []byte("data:image/png;base64,")) {
		t.Fatalf("enroll missing secret/qr: %+v", er)
	}

	w2 := httptest.NewRecorder()
	body := fmt.Sprintf(`{"code":%q}`, totpCode(t, er.Secret))
	s.confirmTOTP(w2, reqAsUser(http.MethodPost, body, u))
	if w2.Code != http.StatusOK {
		t.Fatalf("confirm status %d, want 200 (%s)", w2.Code, w2.Body)
	}
	var cr struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &cr); err != nil {
		t.Fatalf("decode confirm: %v", err)
	}
	if len(cr.RecoveryCodes) != auth.RecoveryCodeCount {
		t.Fatalf("got %d recovery codes, want %d", len(cr.RecoveryCodes), auth.RecoveryCodeCount)
	}
	return er.Secret, cr.RecoveryCodes
}

// fromIP stamps a source address on a request. Login and step-up are throttled
// per IP, so a test aiming at the account counter has to rotate addresses the way
// an attacker with a proxy pool would, or it measures the IP bucket instead.
func fromIP(r *http.Request, ip string) *http.Request {
	r.RemoteAddr = ip + ":40000"
	return r
}

// ipPool hands out a distinct source address per call.
func ipPool() func() string {
	n := 0
	return func() string {
		n++
		return fmt.Sprintf("198.51.100.%d", n)
	}
}

// doLoginExpectingMFA logs in with the password and asserts the response is a
// step-up challenge (no session cookie), returning the pending token.
func doLoginExpectingMFA(t *testing.T, s *Server, email, password string) string {
	t.Helper()
	return doLoginExpectingMFAFrom(t, s, email, password, "")
}

// doLoginExpectingMFAFrom is doLoginExpectingMFA from a named source address; an
// empty ip leaves httptest's default in place.
func doLoginExpectingMFAFrom(t *testing.T, s *Server, email, password, ip string) string {
	t.Helper()
	req := credsReq("/api/auth/login", email, password)
	if ip != "" {
		req = fromIP(req, ip)
	}
	w := httptest.NewRecorder()
	s.login(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("login status %d, want 200 (%s)", w.Code, w.Body)
	}
	if hasSessionCookie(w) {
		t.Fatal("login set a session cookie before the second factor was proven")
	}
	var lr struct {
		MFARequired  bool   `json:"mfaRequired"`
		PendingToken string `json:"pendingToken"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &lr); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	if !lr.MFARequired || lr.PendingToken == "" {
		t.Fatalf("login did not require MFA: %+v", lr)
	}
	return lr.PendingToken
}

func hasSessionCookie(w *httptest.ResponseRecorder) bool {
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" && c.MaxAge >= 0 {
			return true
		}
	}
	return false
}

// TestMFAHappyPath: enroll → confirm → password login is challenged → a TOTP code
// at the step-up completes sign-in with a session cookie.
func TestMFAHappyPath(t *testing.T) {
	s, as := mfaServer()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")

	secret, _ := enrollAndConfirm(t, s, u)

	// The confirm must have flipped the persisted flag.
	if u2, _ := as.UserByEmail(context.Background(), "user@test"); !u2.MFAEnabled {
		t.Fatal("MFAEnabled not persisted after confirm")
	}

	pending := doLoginExpectingMFA(t, s, "user@test", "correct-horse")

	w := httptest.NewRecorder()
	body := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret))
	s.loginMFA(w, jsonReq("/api/auth/login/mfa", body))
	if w.Code != http.StatusOK {
		t.Fatalf("loginMFA status %d, want 200 (%s)", w.Code, w.Body)
	}
	if !hasSessionCookie(w) {
		t.Fatal("loginMFA did not set a session cookie")
	}

	// The pending token is single-use: replaying it fails.
	w2 := httptest.NewRecorder()
	s.loginMFA(w2, jsonReq("/api/auth/login/mfa", body))
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("replayed pending token status %d, want 401", w2.Code)
	}
}

// TestMFAWrongCodeRejected: a bad TOTP code at the step-up is a 401 with no
// session, and the pending token survives (below the hard cap) so the user can
// retry with the right code.
func TestMFAWrongCodeRejected(t *testing.T) {
	s, as := mfaServer()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	secret, _ := enrollAndConfirm(t, s, u)

	pending := doLoginExpectingMFA(t, s, "user@test", "correct-horse")

	wrong := wrongCode(t, secret)
	w := httptest.NewRecorder()
	s.loginMFA(w, jsonReq("/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, wrong)))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-code status %d, want 401", w.Code)
	}
	if hasSessionCookie(w) {
		t.Fatal("wrong code still set a session cookie")
	}

	// The same pending token still works with the correct code.
	w2 := httptest.NewRecorder()
	s.loginMFA(w2, jsonReq("/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret))))
	if w2.Code != http.StatusOK || !hasSessionCookie(w2) {
		t.Fatalf("retry with correct code status %d cookie=%v, want 200+cookie", w2.Code, hasSessionCookie(w2))
	}
}

// TestMFARecoveryCodeLogin: a recovery code is accepted at the step-up as an
// alternative to TOTP, and is single-use (a second step-up cannot reuse it).
func TestMFARecoveryCodeLogin(t *testing.T) {
	s, as := mfaServer()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	_, recovery := enrollAndConfirm(t, s, u)

	pending := doLoginExpectingMFA(t, s, "user@test", "correct-horse")
	w := httptest.NewRecorder()
	s.loginMFA(w, jsonReq("/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, recovery[0])))
	if w.Code != http.StatusOK || !hasSessionCookie(w) {
		t.Fatalf("recovery-code login status %d cookie=%v, want 200+cookie", w.Code, hasSessionCookie(w))
	}

	// A fresh step-up cannot reuse the spent recovery code.
	pending2 := doLoginExpectingMFA(t, s, "user@test", "correct-horse")
	w2 := httptest.NewRecorder()
	s.loginMFA(w2, jsonReq("/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending2, recovery[0])))
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("reused recovery code status %d, want 401", w2.Code)
	}
}

// TestMFAHardCapKillsToken: after MFAMaxAttempts wrong codes the pending token is
// destroyed, so even a subsequently-correct code cannot complete that login.
func TestMFAHardCapKillsToken(t *testing.T) {
	s, as := mfaServer()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	secret, _ := enrollAndConfirm(t, s, u)

	pending := doLoginExpectingMFA(t, s, "user@test", "correct-horse")

	wrong := wrongCode(t, secret)
	for i := 0; i < auth.MFAMaxAttempts; i++ {
		w := httptest.NewRecorder()
		s.loginMFA(w, jsonReq("/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, wrong)))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status %d, want 401", i, w.Code)
		}
	}
	// Token is now gone; the correct code cannot revive it.
	w := httptest.NewRecorder()
	s.loginMFA(w, jsonReq("/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret))))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("correct code after hard cap status %d, want 401 (token destroyed)", w.Code)
	}
	if hasSessionCookie(w) {
		t.Fatal("session issued after the pending token was destroyed")
	}
}

// TestMFAAccountCapSurvivesANewToken is the regression test for the cap resetting
// with every pending token. Exhausting one token works, so a test that stops there
// cannot fail for this defect; the count only has to carry once a second password
// login mints a second token. The final step-up uses the correct code on a
// brand-new token: without the account counter that was a 200 with a session.
func TestMFAAccountCapSurvivesANewToken(t *testing.T) {
	s, as := mfaServer()
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	secret, _ := enrollAndConfirm(t, s, u)
	nextIP := ipPool()

	wrong := wrongCode(t, secret)

	// MFAMaxAttempts destroys each token, so the budget spans more than one login.
	tokens := 0
	for spent := 0; spent < auth.MFAAccountMaxAttempts; tokens++ {
		pending := doLoginExpectingMFAFrom(t, s, "user@test", "correct-horse", nextIP())
		for i := 0; i < auth.MFAMaxAttempts && spent < auth.MFAAccountMaxAttempts; i++ {
			w := httptest.NewRecorder()
			body := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, wrong)
			s.loginMFA(w, fromIP(jsonReq("/api/auth/login/mfa", body), nextIP()))
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("wrong code %d of %d: status %d, want 401 (%s)", spent+1, auth.MFAAccountMaxAttempts, w.Code, w.Body)
			}
			spent++
		}
	}
	if tokens < 2 {
		t.Fatalf("the budget was spent on %d token(s); this test proves nothing unless it crosses two", tokens)
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != auth.MFAAccountMaxAttempts {
		t.Fatalf("the account counted %d failures across %d tokens, want %d", n, tokens, auth.MFAAccountMaxAttempts)
	}

	pending := doLoginExpectingMFAFrom(t, s, "user@test", "correct-horse", nextIP())
	w := httptest.NewRecorder()
	body := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret))
	s.loginMFA(w, fromIP(jsonReq("/api/auth/login/mfa", body), nextIP()))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("correct code on a fresh token after the account cap: status %d, want 429 (%s)", w.Code, w.Body)
	}
	if hasSessionCookie(w) {
		t.Fatal("a session was issued after the account's step-up budget was spent")
	}

	// Clearing the count stands in for the hour running out.
	if err := as.ClearFailedStepUps(ctx, u.ID); err != nil {
		t.Fatalf("ClearFailedStepUps: %v", err)
	}
	pending2 := doLoginExpectingMFAFrom(t, s, "user@test", "correct-horse", nextIP())
	w2 := httptest.NewRecorder()
	body2 := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending2, totpCode(t, secret))
	s.loginMFA(w2, fromIP(jsonReq("/api/auth/login/mfa", body2), nextIP()))
	if w2.Code != http.StatusOK || !hasSessionCookie(w2) {
		t.Fatalf("login once the count is cleared: status %d cookie=%v, want 200+cookie", w2.Code, hasSessionCookie(w2))
	}
}

// TestMFASuccessfulStepUpRefundsOnlyItsOwnCharge: a right code after three wrong ones leaves the three counted.
func TestMFASuccessfulStepUpRefundsOnlyItsOwnCharge(t *testing.T) {
	s, as := mfaServer()
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	secret, _ := enrollAndConfirm(t, s, u)
	nextIP := ipPool()

	wrong := wrongCode(t, secret)
	pending := doLoginExpectingMFAFrom(t, s, "user@test", "correct-horse", nextIP())
	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, wrong)
		s.loginMFA(w, fromIP(jsonReq("/api/auth/login/mfa", body), nextIP()))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code %d: status %d, want 401", i, w.Code)
		}
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != 3 {
		t.Fatalf("account count %d after three wrong codes, want 3", n)
	}

	w := httptest.NewRecorder()
	body := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret))
	s.loginMFA(w, fromIP(jsonReq("/api/auth/login/mfa", body), nextIP()))
	if w.Code != http.StatusOK || !hasSessionCookie(w) {
		t.Fatalf("correct code after three wrong: status %d cookie=%v, want 200+cookie", w.Code, hasSessionCookie(w))
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != 3 {
		t.Fatalf("account count %d after a proven factor, want 3: the right code refunds its own charge and leaves the three wrong ones", n)
	}
}

// TestMFADisableRequiresCode: disabling MFA needs a current TOTP code; a wrong
// code leaves it enabled, the right code clears it.
func TestMFADisableRequiresCode(t *testing.T) {
	s, as := mfaServer()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	secret, _ := enrollAndConfirm(t, s, u)

	// Wrong code is rejected.
	wrong := wrongCode(t, secret)
	w := httptest.NewRecorder()
	s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), u))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("disable with wrong code status %d, want 400", w.Code)
	}
	if u2, _ := as.UserByEmail(context.Background(), "user@test"); !u2.MFAEnabled {
		t.Fatal("MFA disabled despite a wrong code")
	}

	// Correct code disables.
	w2 := httptest.NewRecorder()
	s.disableMFA(w2, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, totpCode(t, secret)), u))
	if w2.Code != http.StatusOK {
		t.Fatalf("disable with correct code status %d, want 200 (%s)", w2.Code, w2.Body)
	}
	if u2, _ := as.UserByEmail(context.Background(), "user@test"); u2.MFAEnabled {
		t.Fatal("MFA still enabled after a correct disable")
	}

	// A subsequent password login is no longer challenged.
	w3 := httptest.NewRecorder()
	s.login(w3, credsReq("/api/auth/login", "user@test", "correct-horse"))
	if !hasSessionCookie(w3) {
		t.Fatal("login not completed directly after MFA was disabled")
	}
}

// TestMFADisableSpendsTheAccountBudget: disableMFA grinds a 6-digit code behind
// requireAuth, so a stolen session with no second factor could brute-force its
// way out of MFA on an endpoint the login cap never saw. It charges the same
// account budget, and once that is spent even a correct code is refused.
func TestMFADisableSpendsTheAccountBudget(t *testing.T) {
	s, as := mfaServer()
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	secret, _ := enrollAndConfirm(t, s, u)

	wrong := wrongCode(t, secret)
	for i := 0; i < auth.MFAAccountMaxAttempts; i++ {
		w := httptest.NewRecorder()
		s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), u))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("wrong code %d of %d: status %d, want 400 (%s)", i+1, auth.MFAAccountMaxAttempts, w.Code, w.Body)
		}
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != auth.MFAAccountMaxAttempts {
		t.Fatalf("the account counted %d disable failures, want %d", n, auth.MFAAccountMaxAttempts)
	}

	w := httptest.NewRecorder()
	s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, totpCode(t, secret)), u))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("correct code after the account cap: status %d, want 429 (%s)", w.Code, w.Body)
	}
	if u2, _ := as.UserByEmail(ctx, "user@test"); !u2.MFAEnabled {
		t.Fatal("MFA was turned off by a request the cap should have refused")
	}
}

// lockoutMailer records the account-lockout notices and can be made to fail, so a
// test can count them, read who they named, and prove a dead provider changes
// nothing about the refusal that triggered them.
type lockoutMailer struct {
	mu   sync.Mutex
	sent []lockoutNotice
	err  error
}

type lockoutNotice struct {
	to       string
	attempts int
}

func (m *lockoutMailer) SendVerification(context.Context, string, string) error           { return nil }
func (m *lockoutMailer) SendPasswordReset(context.Context, string, string) error          { return nil }
func (m *lockoutMailer) SendInvite(context.Context, string, string, string, string) error { return nil }
func (m *lockoutMailer) SendDuplicateSignup(context.Context, string, string) error        { return nil }
func (m *lockoutMailer) SendRunFailed(context.Context, string, string, string) error      { return nil }
func (m *lockoutMailer) SendOperatorNotice(context.Context, string, string, string, string) error {
	return nil
}
func (m *lockoutMailer) SendSignInLink(context.Context, string, string) error { return nil }

func (m *lockoutMailer) SendMFALockout(_ context.Context, to string, attempts int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, lockoutNotice{to: to, attempts: attempts})
	return m.err
}

func (m *lockoutMailer) notices() []lockoutNotice {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]lockoutNotice(nil), m.sent...)
}

// notifiedMFAServer is mfaServer with a mailer wired: the cap runs whether or not
// EMAIL_VERIFICATION_ENABLED is set, and with it set the lockout notice is sent.
func notifiedMFAServer() (*Server, *auth.MemoryStore, *lockoutMailer) {
	s, as := mfaServer()
	m := &lockoutMailer{}
	s.Auth.Mailer = m
	return s, as, m
}

// wrongCode returns a code the validator will refuse. It has to avoid all three
// codes totp.Validate accepts, not just the one for right now: auth/mfa.go says it
// "accepts 3 of 10^6 codes at any instant", so checking only the current step is a
// 2-in-a-million flake.
func wrongCode(t *testing.T, secret string) string {
	t.Helper()
	now := time.Now()
	live := map[string]bool{}
	for _, at := range []time.Time{now.Add(-30 * time.Second), now, now.Add(30 * time.Second)} {
		code, err := totp.GenerateCode(secret, at)
		if err != nil {
			t.Fatalf("GenerateCode: %v", err)
		}
		live[code] = true
	}
	for _, candidate := range []string{"000000", "111111", "222222", "333333"} {
		if !live[candidate] {
			return candidate
		}
	}
	t.Fatal("every candidate collided with a live code, which cannot happen for three codes and four candidates")
	return ""
}

// spendStepUpBudget burns the account's whole failed-step-up budget on wrong
// disable codes. Nothing has been refused when it returns: the cap is met, and the
// first 429 lands on the next request.
func spendStepUpBudget(t *testing.T, s *Server, u auth.User, wrong string) {
	t.Helper()
	for i := 0; i < auth.MFAAccountMaxAttempts; i++ {
		w := httptest.NewRecorder()
		s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), u))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("wrong code %d of %d: status %d, want 400 (%s)", i+1, auth.MFAAccountMaxAttempts, w.Code, w.Body)
		}
	}
}

// TestMFALockoutMailsOncePerAttack: once the budget is spent every later request
// is refused, and the notice must not repeat with them. Ten refusals split across
// the two endpoints that charge the same budget are one email, and the mail waits
// for a refusal rather than firing on the failure that met the cap.
func TestMFALockoutMailsOncePerAttack(t *testing.T) {
	s, as, mail := notifiedMFAServer()
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	secret, _ := enrollAndConfirm(t, s, u)
	wrong := wrongCode(t, secret)
	nextIP := ipPool()

	spendStepUpBudget(t, s, u, wrong)
	if n := len(mail.notices()); n != 0 {
		t.Fatalf("%d notice(s) went out while the budget was being spent, want 0: nothing has been refused yet", n)
	}

	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), u))
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("disable refusal %d: status %d, want 429 (%s)", i+1, w.Code, w.Body)
		}
	}
	for i := 0; i < 5; i++ {
		pending := doLoginExpectingMFAFrom(t, s, "user@test", "correct-horse", nextIP())
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, wrong)
		s.loginMFA(w, fromIP(jsonReq("/api/auth/login/mfa", body), nextIP()))
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("login refusal %d: status %d, want 429 (%s)", i+1, w.Code, w.Body)
		}
	}

	if got := mail.notices(); len(got) != 1 {
		t.Fatalf("ten refusals across disable and login produced %d lockout notices, want exactly 1", len(got))
	}
}

// TestMFALockoutMailNamesTheAttackedAccount: the notice goes to the account whose
// factor was guessed at. The run-failure notifier it sits beside would have
// addressed a team owner, who is a different person on every team but one.
func TestMFALockoutMailNamesTheAttackedAccount(t *testing.T) {
	s, as, mail := notifiedMFAServer()
	ctx := context.Background()
	seedUser(t, as, "owner@test", "correct-horse")
	seedUser(t, as, "victim@test", "correct-horse")
	victim, _ := as.UserByEmail(ctx, "victim@test")
	secret, _ := enrollAndConfirm(t, s, victim)
	wrong := wrongCode(t, secret)

	spendStepUpBudget(t, s, victim, wrong)
	w := httptest.NewRecorder()
	s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), victim))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("refusal status %d, want 429 (%s)", w.Code, w.Body)
	}

	got := mail.notices()
	if len(got) != 1 {
		t.Fatalf("%d lockout notices after one refusal, want 1", len(got))
	}
	if got[0].to != "victim@test" {
		t.Fatalf("the lockout notice went to %q, want victim@test: the account whose second factor was attacked", got[0].to)
	}
	if got[0].attempts != auth.MFAAccountMaxAttempts {
		t.Fatalf("the notice reported %d failed attempts, want %d", got[0].attempts, auth.MFAAccountMaxAttempts)
	}
}

// TestMFALockoutMailFailureStillRefuses: the cap is the security control and the
// mail is a courtesy. A provider that is down must not turn the 429 into some
// other status, and must not let the request the cap refused through.
func TestMFALockoutMailFailureStillRefuses(t *testing.T) {
	s, as, mail := notifiedMFAServer()
	mail.err = errors.New("resend: unexpected status 503")
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	secret, _ := enrollAndConfirm(t, s, u)

	spendStepUpBudget(t, s, u, wrongCode(t, secret))

	// The correct code, so only the cap can be refusing it.
	w := httptest.NewRecorder()
	s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, totpCode(t, secret)), u))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("the mailer returned an error and the refusal came back as status %d, want 429 (%s)", w.Code, w.Body)
	}
	if u2, _ := as.UserByEmail(ctx, "user@test"); !u2.MFAEnabled {
		t.Fatal("MFA was turned off by a request the cap should have refused")
	}
	if n := len(mail.notices()); n != 1 {
		t.Fatalf("%d notices attempted, want 1", n)
	}
}

// A passkey turns two-factor on without an authenticator app, so the Security
// panel must not ask that account for an app code it never had. /me says which
// factor is there; the app can be added beside a passkey and brings recovery
// codes; and removing the app with its code leaves the passkey's two-factor on.
func TestMeTellsAPasskeyFromAnAuthenticatorApp(t *testing.T) {
	s, as := mfaServer()
	seedUser(t, as, "user@test", "correct-horse")
	ctx := context.Background()
	u, _ := as.UserByEmail(ctx, "user@test")
	token, err := s.Auth.Sessions.Issue(ctx, u.ID)
	if err != nil {
		t.Fatalf("issue session: %v", err)
	}
	me := func() userResponse {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		w := httptest.NewRecorder()
		s.me(w, r)
		var v userResponse
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != http.StatusOK {
			t.Fatalf("me: %d %s", w.Code, w.Body)
		}
		return v
	}

	if err := as.AddWebAuthnCredential(ctx, auth.WebAuthnCredential{CredentialID: "cred-1", UserID: u.ID}); err != nil {
		t.Fatalf("add passkey: %v", err)
	}
	if v := me(); !v.MFAEnabled || v.TOTPEnabled {
		t.Fatalf("passkey only: mfaEnabled=%v totpEnabled=%v, want true and false", v.MFAEnabled, v.TOTPEnabled)
	}

	// There is no app code to turn off with, and the refusal says so rather than calling a code wrong.
	u, _ = as.UserByEmail(ctx, "user@test")
	w := httptest.NewRecorder()
	s.disableMFA(w, reqAsUser(http.MethodPost, `{"code":"123456"}`, u))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not enabled") {
		t.Fatalf("disable with no app: %d %s", w.Code, w.Body)
	}

	secret, codes := enrollAndConfirm(t, s, u)
	if len(codes) == 0 {
		t.Fatal("adding an app beside a passkey gave no recovery codes")
	}
	if v := me(); !v.MFAEnabled || !v.TOTPEnabled {
		t.Fatalf("passkey and app: mfaEnabled=%v totpEnabled=%v, want both", v.MFAEnabled, v.TOTPEnabled)
	}

	w = httptest.NewRecorder()
	s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, totpCode(t, secret)), u))
	if w.Code != http.StatusOK {
		t.Fatalf("remove the app: %d %s", w.Code, w.Body)
	}
	if v := me(); !v.MFAEnabled || v.TOTPEnabled {
		t.Fatalf("app removed, passkey kept: mfaEnabled=%v totpEnabled=%v, want true and false", v.MFAEnabled, v.TOTPEnabled)
	}

	// The passkey-only way off is removing the passkey, and that has to take two-factor with it.
	if _, err := as.DeleteWebAuthnCredential(ctx, u.ID, "cred-1"); err != nil {
		t.Fatalf("delete passkey: %v", err)
	}
	if v := me(); v.MFAEnabled {
		t.Fatal("two-factor stayed on after the last passkey went")
	}
}
