package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/mailer"
	"github.com/dagweave/dagweave/store"
)

// capturingMailer records the last verification and reset links so a test can
// extract the token the console mailer would otherwise only log.
type capturingMailer struct {
	verifyLink string
	resetLink  string
	inviteLink string
	// dupSignupLink is the reset link mailed when a signup names an address that
	// already has an account. It is the only outward sign of that case, so a test
	// asserting the HTTP replies match reads this to prove the mail still differs.
	dupSignupLink string
	notices       []mailCall
	noticeReplyTo []string
	// signInLink is the let-in mail: the first way in for an address that never signed up.
	signInLink string
}

func (m *capturingMailer) SendVerification(_ context.Context, _, link string) error {
	m.verifyLink = link
	return nil
}

func (m *capturingMailer) SendPasswordReset(_ context.Context, _, link string) error {
	m.resetLink = link
	return nil
}

func (m *capturingMailer) SendInvite(_ context.Context, _, _, _, link string) error {
	m.inviteLink = link
	return nil
}

func (m *capturingMailer) SendDuplicateSignup(_ context.Context, _, link string) error {
	m.dupSignupLink = link
	return nil
}

func (m *capturingMailer) SendRunFailed(_ context.Context, _, _, _ string) error {
	return nil
}

func (m *capturingMailer) SendMFALockout(_ context.Context, _ string, _ int) error {
	return nil
}

func (m *capturingMailer) SendOperatorNotice(_ context.Context, to, replyTo, subject, body string) error {
	m.notices = append(m.notices, mailCall{to, subject, body})
	m.noticeReplyTo = append(m.noticeReplyTo, replyTo)
	return nil
}

func (m *capturingMailer) SendSignInLink(_ context.Context, _, link string) error {
	m.signInLink = link
	return nil
}

// tokenIn pulls the ?token= value out of a captured link.
func tokenIn(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatalf("parse link %q: %v", link, err)
	}
	tok := u.Query().Get("token")
	if tok == "" {
		t.Fatalf("no token in link %q", link)
	}
	return tok
}

// verifyServer builds an auth-on, verification-on Server backed by the in-memory
// stores, returning it plus the capturing mailer and the store.
func verifyServer() (*Server, *capturingMailer, *auth.MemoryStore) {
	as := auth.NewMemoryStore()
	mm := &capturingMailer{}
	s := &Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions:          auth.NewSessions(as, 0),
			Store:             as,
			EmailVerification: true,
			Tokens:            as,
			Mailer:            mm,
			BaseURL:           "https://app.test",
		},
	}
	return s, mm, as
}

// reqAsUser builds a request whose context carries u, so the handler sees u as
// the authenticated caller (including its EmailVerified flag).
func reqAsUser(method, body string, u auth.User) *http.Request {
	r := httptest.NewRequest(method, "/", bytes.NewReader([]byte(body)))
	return r.WithContext(contextWithUser(r.Context(), u))
}

func nodesBody(n int) string {
	nodes := make([]map[string]any, n)
	for i := range nodes {
		nodes[i] = map[string]any{"id": "n", "typeId": "run-container", "config": map[string]any{}}
	}
	b, _ := json.Marshal(map[string]any{"name": "w", "nodes": nodes, "edges": []any{}})
	return string(b)
}

// TestVerificationGateOff is the flag-off no-op proof: with verification off (Auth nil), an unverified-style caller can create many workflows and save far more than ten nodes; every request is 200 and no 403 gate is ever produced.
func TestVerificationGateOff(t *testing.T) {
	s := &Server{Store: store.NewMemory()} // no Auth == verification off

	// Many creates, each well past the 1-workflow cap.
	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(20), auth.User{ID: "u1"}))
		if w.Code != http.StatusOK {
			t.Fatalf("create #%d: status %d, want 200 (flag off must not gate)", i, w.Code)
		}
	}
}

// TestVerificationGateOnCreate: an unverified user may create exactly one
// workflow; the second is a 403 carrying the email_unverified code.
func TestVerificationGateOnCreate(t *testing.T) {
	s, _, _ := verifyServer()
	unverified := auth.User{ID: "u1", Email: "u@test", EmailVerified: false}

	w := httptest.NewRecorder()
	s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(3), unverified))
	if w.Code != http.StatusOK {
		t.Fatalf("first create: status %d, want 200", w.Code)
	}

	w = httptest.NewRecorder()
	s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(3), unverified))
	if w.Code != http.StatusForbidden {
		t.Fatalf("second create: status %d, want 403", w.Code)
	}
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body["code"] != verifiedGateCode {
		t.Fatalf("gate code = %q, want %q", body["code"], verifiedGateCode)
	}
}

// TestVerificationGateOnNodeCap: an unverified user's save is blocked at the
// 11th node, on both create and update.
func TestVerificationGateOnNodeCap(t *testing.T) {
	s, _, _ := verifyServer()
	unverified := auth.User{ID: "u1", Email: "u@test"}

	// 11-node create -> 403.
	w := httptest.NewRecorder()
	s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(11), unverified))
	if w.Code != http.StatusForbidden {
		t.Fatalf("11-node create: status %d, want 403", w.Code)
	}

	// A 10-node create is their (first, at-cap) workflow -> 200.
	w = httptest.NewRecorder()
	s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(10), unverified))
	if w.Code != http.StatusOK {
		t.Fatalf("10-node create: status %d, want 200", w.Code)
	}
	var created map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	id := created["id"]

	// Growing that workflow to 11 nodes on update -> 403.
	r := reqAsUser(http.MethodPut, nodesBody(11), unverified)
	r.SetPathValue("id", id)
	w = httptest.NewRecorder()
	s.updateWorkflow(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("11-node update: status %d, want 403", w.Code)
	}
}

// TestVerificationGateVerifiedUnaffected: a verified user sails past both caps.
func TestVerificationGateVerifiedUnaffected(t *testing.T) {
	s, _, _ := verifyServer()
	verified := auth.User{ID: "u1", Email: "u@test", EmailVerified: true}

	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(50), verified))
		if w.Code != http.StatusOK {
			t.Fatalf("verified create #%d: status %d, want 200 (never gated)", i, w.Code)
		}
	}
}

// TestSignupSendsVerification: with the feature on, signup creates an unverified
// user and emails a verification link; the returned user reports emailVerified
// false.
func TestSignupAndVerifyFlow(t *testing.T) {
	s, mm, as := verifyServer()

	// Signup.
	w := httptest.NewRecorder()
	s.signup(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"email":"a@test","password":"password123"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("signup: status %d, want 200", w.Code)
	}
	// The stored flag, not the reply: signup's body is empty, so that asserted nothing.
	if u, err := as.UserByEmail(context.Background(), "a@test"); err != nil {
		t.Fatalf("UserByEmail after signup: %v", err)
	} else if u.EmailVerified {
		t.Fatal("new signup should be unverified")
	}
	if mm.verifyLink == "" {
		t.Fatal("signup did not send a verification link")
	}

	// Consume the token.
	tok := tokenIn(t, mm.verifyLink)
	w = httptest.NewRecorder()
	s.verifyEmail(w, httptest.NewRequest(http.MethodGet, "/api/auth/verify?token="+url.QueryEscape(tok), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("verify: status %d, want 200", w.Code)
	}
	u, err := as.UserByEmail(context.Background(), "a@test")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if !u.EmailVerified {
		t.Fatal("email_verified was not set after consuming the token")
	}

	// The token is single-use: a replay is rejected.
	w = httptest.NewRecorder()
	s.verifyEmail(w, httptest.NewRequest(http.MethodGet, "/api/auth/verify?token="+url.QueryEscape(tok), nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("token replay: status %d, want 400", w.Code)
	}
}

// TestResendVerification: the signed-in unverified user can request a fresh
// link, and a verified user's resend is a harmless no-op.
func TestResendVerification(t *testing.T) {
	s, mm, _ := verifyServer()

	unverified := auth.User{ID: "u1", Email: "u@test"}
	w := httptest.NewRecorder()
	s.resendVerification(w, reqAsUser(http.MethodPost, "", unverified))
	if w.Code != http.StatusOK || mm.verifyLink == "" {
		t.Fatalf("resend (unverified): status %d, link=%q", w.Code, mm.verifyLink)
	}

	mm.verifyLink = ""
	verified := auth.User{ID: "u2", Email: "v@test", EmailVerified: true}
	w = httptest.NewRecorder()
	s.resendVerification(w, reqAsUser(http.MethodPost, "", verified))
	if w.Code != http.StatusOK {
		t.Fatalf("resend (verified): status %d, want 200", w.Code)
	}
	if mm.verifyLink != "" {
		t.Fatal("resend for a verified user should not send a link")
	}
}

// TestPasswordResetFlow: reset-request emails a link (and never enumerates),
// reset consumes it, sets the new password, and invalidates sessions.
func TestPasswordResetFlow(t *testing.T) {
	s, mm, as := verifyServer()
	ctx := context.Background()

	// Seed a user with a known password and an active session.
	hash, _ := auth.Hash("oldpassword")
	_ = as.CreateUser(ctx, auth.User{ID: "u1", Email: "a@test", PasswordHash: hash})
	sessTok, _ := s.Auth.Sessions.Issue(ctx, "u1")

	// Reset-request for an unknown email still returns 200 (no enumeration) and
	// sends nothing.
	w := httptest.NewRecorder()
	s.passwordResetRequest(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"email":"nobody@test"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("reset-request unknown: status %d, want 200", w.Code)
	}
	if mm.resetLink != "" {
		t.Fatal("reset-request for an unknown email must not send a link")
	}

	// Reset-request for the real user emails a link.
	w = httptest.NewRecorder()
	s.passwordResetRequest(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"email":"a@test"}`)))
	if w.Code != http.StatusOK || mm.resetLink == "" {
		t.Fatalf("reset-request: status %d, link=%q", w.Code, mm.resetLink)
	}

	// A too-short password is rejected.
	tok := tokenIn(t, mm.resetLink)
	w = httptest.NewRecorder()
	s.passwordResetConfirm(w, httptest.NewRequest(http.MethodPost, "/",
		strings.NewReader(`{"token":"`+tok+`","password":"short"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("short password: status %d, want 400", w.Code)
	}

	// The real reset succeeds.
	w = httptest.NewRecorder()
	s.passwordResetConfirm(w, httptest.NewRequest(http.MethodPost, "/",
		strings.NewReader(`{"token":"`+tok+`","password":"newpassword1"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("reset: status %d, want 200", w.Code)
	}

	// New password verifies; the pre-reset session is gone.
	u, _ := as.UserByID(ctx, "u1")
	if ok, _ := auth.Verify(u.PasswordHash, "newpassword1"); !ok {
		t.Fatal("new password does not verify")
	}
	if _, err := s.Auth.Sessions.Verify(ctx, sessTok); err == nil {
		t.Fatal("pre-reset session should have been invalidated")
	}
}

// TestVerificationConfigFlag: /api/config advertises emailVerification only when
// the feature is fully wired.
func TestVerificationConfigFlag(t *testing.T) {
	s, _, _ := verifyServer()
	w := httptest.NewRecorder()
	s.config(w, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var cfg map[string]bool
	_ = json.Unmarshal(w.Body.Bytes(), &cfg)
	if !cfg["emailVerification"] {
		t.Fatalf("config emailVerification = false, want true; got %v", cfg)
	}

	off := &Server{Store: store.NewMemory()}
	w = httptest.NewRecorder()
	off.config(w, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	_ = json.Unmarshal(w.Body.Bytes(), &cfg)
	if cfg["emailVerification"] {
		t.Fatal("config emailVerification should be false with the feature off")
	}
}

// TestSignupTellsTheOwnerByMail is the other half of the enumeration fix. The two signups answer identically over HTTP, so the only place the difference may surface is the mailbox: a fresh address gets a verification link, a taken one gets a reset link and no second account. The reset token has to be usable, since the owner who forgot they had an account is who this mail is for.
func TestSignupTellsTheOwnerByMail(t *testing.T) {
	s, mm, as := verifyServer()
	seedUser(t, as, "taken@test.com", "correct-horse")

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "taken@test.com", "attacker-guess"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup on a taken address: status %d, want 200", w.Code)
	}
	if mm.dupSignupLink == "" {
		t.Fatal("no duplicate-signup mail; the owner is never told and the caller is never told either")
	}
	if mm.verifyLink != "" {
		t.Errorf("a taken address got a verification link (%q), so an account was made", mm.verifyLink)
	}

	// The emailed link is the way back in, so it has to redeem.
	wReset := httptest.NewRecorder()
	s.passwordResetConfirm(wReset, httptest.NewRequest(http.MethodPost, "/",
		strings.NewReader(`{"token":"`+tokenIn(t, mm.dupSignupLink)+`","password":"remembered-now"}`)))
	if wReset.Code != http.StatusOK {
		t.Fatalf("reset from the duplicate-signup link: status %d, want 200", wReset.Code)
	}

	mm.dupSignupLink = ""
	wFree := httptest.NewRecorder()
	s.signup(wFree, credsReq("/api/auth/signup", "free@test.com", "attacker-guess"))
	if mm.verifyLink == "" {
		t.Error("a fresh address got no verification link")
	}
	if mm.dupSignupLink != "" {
		t.Errorf("a fresh address got the duplicate-signup notice (%q)", mm.dupSignupLink)
	}
}

// With verification on and APP_BASE_URL unset, the reset link must not be built from the request's Host, which the caller picks: one POST with a Host of their choosing would give the victim a real token pointed at the caller.
func TestResetLinkIgnoresAHostWeNeverClaimed(t *testing.T) {
	s, mm, as := verifyServer()
	s.Auth.BaseURL = "" // APP_BASE_URL unset
	s.AllowedOrigins = []string{"https://app.self-host.test"}
	hash, _ := auth.Hash("oldpassword")
	if err := as.CreateUser(context.Background(), auth.User{ID: "u1", Email: "a@test", PasswordHash: hash}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"email":"a@test"}`))
	r.Host = "evil.example"
	w := httptest.NewRecorder()
	s.passwordResetRequest(w, r)
	if w.Code != http.StatusOK || mm.resetLink == "" {
		t.Fatalf("reset-request: status %d, link=%q", w.Code, mm.resetLink)
	}
	if strings.Contains(mm.resetLink, "evil.example") {
		t.Fatalf("the reset link is %q: the caller named the host their victim's token is redeemed at, which "+
			"is account takeover in one request and one click", mm.resetLink)
	}
	if !strings.HasPrefix(mm.resetLink, "https://app.self-host.test/reset?") {
		t.Fatalf("the reset link is %q, want it on the origin the deployment declared", mm.resetLink)
	}

	// A Host the deployment did claim still gets used.
	mm.resetLink = ""
	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"email":"a@test"}`))
	r.Host = "app.self-host.test"
	r.Header.Set("X-Forwarded-Proto", "https")
	w = httptest.NewRecorder()
	s.passwordResetRequest(w, r)
	if !strings.HasPrefix(mm.resetLink, "https://app.self-host.test/reset?") {
		t.Fatalf("a request arriving on the declared origin got %q", mm.resetLink)
	}
}

var _ mailer.Mailer = (*capturingMailer)(nil)

// TestVerificationResendRequest: the unauthenticated resend answers every address the same way and only ever mails an unverified account that exists.
//
// The uniform 200 is the security property. An unknown address, a known and already-verified one, and a known unverified one have to be indistinguishable, or the endpoint becomes an oracle for which addresses have accounts.
func TestVerificationResendRequest(t *testing.T) {
	s, mm, as := verifyServer()
	ctx := context.Background()

	hash, _ := auth.Hash("apassword")
	_ = as.CreateUser(ctx, auth.User{ID: "u1", Email: "unverified@test", PasswordHash: hash})
	_ = as.CreateUser(ctx, auth.User{ID: "u2", Email: "done@test", PasswordHash: hash, EmailVerified: true})

	post := func(email string) *httptest.ResponseRecorder {
		mm.verifyLink = ""
		w := httptest.NewRecorder()
		s.verificationResendRequest(w, httptest.NewRequest(http.MethodPost, "/",
			strings.NewReader(`{"email":"`+email+`"}`)))
		return w
	}

	// An address with no account: 200, nothing sent.
	if w := post("nobody@test"); w.Code != http.StatusOK || mm.verifyLink != "" {
		t.Fatalf("unknown address: status %d, link=%q, want 200 and no link", w.Code, mm.verifyLink)
	}
	// An address that is already verified: 200, nothing sent. Same bytes as above.
	if w := post("done@test"); w.Code != http.StatusOK || mm.verifyLink != "" {
		t.Fatalf("verified address: status %d, link=%q, want 200 and no link", w.Code, mm.verifyLink)
	}
	// The one case that mails: still a 200, so the caller cannot tell it apart.
	w := post("unverified@test")
	if w.Code != http.StatusOK {
		t.Fatalf("unverified address: status %d, want 200", w.Code)
	}
	if mm.verifyLink == "" {
		t.Fatal("an unverified account should have been sent a fresh link")
	}
	if w.Body.Len() != 0 {
		t.Fatalf("body %q: every answer is an empty 200, or the shape itself enumerates", w.Body.String())
	}
}
