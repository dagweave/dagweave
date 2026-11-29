package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// impServer builds an auth-on, MFA-on server with a superadmin allowlist and an
// audit trail, plus a confirmed-MFA admin, an ordinary target, and a workflow the
// target owns. It returns the admin's TOTP secret so tests can mint fresh step-up
// codes, and the shared auth/audit stores.
func impServer(t *testing.T) (s *Server, as *auth.MemoryStore, aud store.AuditStore, adminSecret string) {
	t.Helper()
	as = auth.NewMemoryStore()
	ws := store.NewMemory()
	aud = ws
	s = &Server{
		Store: ws,
		Audit: ws,
		Auth: &Auth{
			Sessions:    auth.NewSessions(as, 0),
			Store:       as,
			MFA:         true,
			MFAStore:    as,
			AdminEmails: map[string]bool{"admin@test": true},
		},
	}

	seedUser(t, as, "admin@test", "correct-horse")
	seedUser(t, as, "target@test", "correct-horse")
	admin, _ := as.UserByEmail(context.Background(), "admin@test")
	_ = as.SetEmailVerified(context.Background(), admin.ID)
	target, _ := as.UserByEmail(context.Background(), "target@test")
	_ = as.SetEmailVerified(context.Background(), target.ID)

	adminSecret, _ = enrollAndConfirm(t, s, admin)
	return s, as, aud, adminSecret
}

// issueCookie issues an ordinary session for email and returns the cookie to send.
func issueCookie(t *testing.T, s *Server, as *auth.MemoryStore, email string) *http.Cookie {
	t.Helper()
	u, err := as.UserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("lookup %s: %v", email, err)
	}
	token, err := s.Auth.Sessions.Issue(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("issue session: %v", err)
	}
	return &http.Cookie{Name: sessionCookie, Value: token}
}

// do runs a request through the full handler with the CSRF header and an optional
// cookie, returning the recorder.
func do(t *testing.T, s *Server, method, target, body string, c *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = jsonReq(target, body)
		r.Method = method
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	r.Header.Set(csrfHeader, "dagweave")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// sessionCookieFrom returns the session cookie a response set, or nil.
func sessionCookieFrom(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	return nil
}

// startImp performs a successful impersonation start and returns the impersonation
// session cookie.
func startImp(t *testing.T, s *Server, as *auth.MemoryStore, secret string) *http.Cookie {
	t.Helper()
	target, _ := as.UserByEmail(context.Background(), "target@test")
	admin := issueCookie(t, s, as, "admin@test")
	body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, totpCode(t, secret))
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("start impersonation status %d, want 200 (%s)", w.Code, w.Body)
	}
	c := sessionCookieFrom(w)
	if c == nil {
		t.Fatal("start did not reissue a session cookie")
	}
	return c
}

// TestImpersonateBadMFACodeRejected: an admin with MFA but a wrong step-up code is
// refused (403) and no impersonation session is minted.
func TestImpersonateBadMFACodeRejected(t *testing.T) {
	s, as, _, _ := impServer(t)
	target, _ := as.UserByEmail(context.Background(), "target@test")
	admin := issueCookie(t, s, as, "admin@test")
	body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":"000000"}`, target.ID)
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, admin)
	if w.Code != http.StatusForbidden {
		t.Fatalf("bad-code start status %d, want 403 (%s)", w.Code, w.Body)
	}
	if sessionCookieFrom(w) != nil {
		t.Fatal("a session cookie was reissued despite a bad MFA code")
	}
}

// TestImpersonateRequiresAdminMFA: a superadmin with no second factor cannot
// impersonate at all, since MFA is mandatory. Both arms of the gate answer 403, so the
// refusal is read by name and the same admin is shown succeeding once enrolled.
func TestImpersonateRequiresAdminMFA(t *testing.T) {
	s, as, _, _ := impServer(t)
	// A second superadmin who never enrolled MFA (lowercase, matching the
	// normalized-email admin lookup).
	s.Auth.AdminEmails["nomfa@test"] = true
	seedUser(t, as, "nomfa@test", "correct-horse")
	nm, _ := as.UserByEmail(context.Background(), "nomfa@test")
	_ = as.SetEmailVerified(context.Background(), nm.ID)
	target, _ := as.UserByEmail(context.Background(), "target@test")

	admin := issueCookie(t, s, as, "nomfa@test")
	body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":"000000"}`, target.ID)
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, admin)
	if w.Code != http.StatusForbidden {
		t.Fatalf("no-MFA admin start status %d, want 403 (%s)", w.Code, w.Body)
	}
	var refusal struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &refusal)
	if refusal.Error != errImpersonateMFARequired.Error() {
		t.Fatalf("no-MFA admin refused with %q, want %q; the wrong-code arm answers 403 as well, "+
			"and the enrolment half is the only thing standing between an admin who has never "+
			"proved a second factor and a session as somebody else", refusal.Error, errImpersonateMFARequired.Error())
	}

	// The premise: enrolment is all this admin was missing.
	secret, _ := enrollAndConfirm(t, s, nm)
	live := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, totpCode(t, secret))
	if ok := do(t, s, http.MethodPost, "/api/admin/impersonate", live, admin); ok.Code != http.StatusOK {
		t.Fatalf("same admin, same target, now with a confirmed factor and a live code: status %d, "+
			"want 200 (%s): the refusal above proves nothing unless this leg passes", ok.Code, ok.Body)
	}
}

// TestImpersonateSpendsTheAccountBudget: the step-up route has no IP throttle, so
// without a count a stolen admin session could grind the six digits until one landed
// and walk out as any user. It spends the same account budget as login and disable,
// and the cap is asked before the code is checked.
func TestImpersonateSpendsTheAccountBudget(t *testing.T) {
	s, as, _, secret := impServer(t)
	ctx := context.Background()
	mail := &lockoutMailer{}
	s.Auth.Mailer = mail
	admin, _ := as.UserByEmail(ctx, "admin@test")
	target, _ := as.UserByEmail(ctx, "target@test")
	wrong := wrongCode(t, secret)
	live := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, totpCode(t, secret))

	// A proven factor refunds only its own charge, and this admin succeeding is the premise.
	for i := 0; i < 3; i++ {
		body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, wrong)
		if w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, issueCookie(t, s, as, "admin@test")); w.Code != http.StatusForbidden {
			t.Fatalf("wrong code %d: status %d, want 403 (%s)", i+1, w.Code, w.Body)
		}
	}
	if n, _ := as.FailedStepUps(ctx, admin.ID, auth.MFAAccountWindow); n != 3 {
		t.Fatalf("account count %d after three wrong impersonation codes, want 3", n)
	}
	if w := do(t, s, http.MethodPost, "/api/admin/impersonate", live, issueCookie(t, s, as, "admin@test")); w.Code != http.StatusOK {
		t.Fatalf("this admin, this target, a live code: status %d, want 200 (%s): every refusal below "+
			"proves nothing unless the same request succeeds here", w.Code, w.Body)
	}
	if n, _ := as.FailedStepUps(ctx, admin.ID, auth.MFAAccountWindow); n != 3 {
		t.Fatalf("account count %d after a proven factor, want 3: the right code refunds its own charge and "+
			"leaves the three wrong ones counted", n)
	}

	for i := 3; i < auth.MFAAccountMaxAttempts; i++ {
		body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, wrong)
		w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, issueCookie(t, s, as, "admin@test"))
		if w.Code != http.StatusForbidden {
			t.Fatalf("wrong code %d of %d: status %d, want 403 (%s): the budget has to be spent by real "+
				"refusals here, not arranged in the store", i+1, auth.MFAAccountMaxAttempts, w.Code, w.Body)
		}
	}
	if n, _ := as.FailedStepUps(ctx, admin.ID, auth.MFAAccountWindow); n != auth.MFAAccountMaxAttempts {
		t.Fatalf("the account counted %d impersonation step-up failures, want %d: a wrong code here must be "+
			"charged to the budget login and disable share, or the grind on this route is free",
			n, auth.MFAAccountMaxAttempts)
	}

	// The cap is asked before the code is checked, so the live code loses too.
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", live, issueCookie(t, s, as, "admin@test"))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("live code after %d failures: status %d, want 429 (%s): unthrottled, this step-up is the "+
			"only thing between a stolen admin cookie and a session as any user in the deployment",
			auth.MFAAccountMaxAttempts, w.Code, w.Body)
	}
	if sessionCookieFrom(w) != nil {
		t.Fatal("an impersonation session was minted by the request the account cap had already refused")
	}
	if got := mail.notices(); len(got) != 1 || got[0].to != "admin@test" {
		t.Fatalf("lockout notices after the refusal = %+v, want one to admin@test: the mail is how an admin "+
			"whose factor is being ground at finds out while it is happening", got)
	}

	// Time is the other way out, and the count decays rather than latching.
	if err := as.ClearFailedStepUps(ctx, admin.ID); err != nil {
		t.Fatalf("ClearFailedStepUps: %v", err)
	}
	ok := do(t, s, http.MethodPost, "/api/admin/impersonate", live, issueCookie(t, s, as, "admin@test"))
	if ok.Code != http.StatusOK {
		t.Fatalf("the identical request once the count is cleared: status %d, want 200 (%s): the 429 above "+
			"has to be the budget and nothing else about the request", ok.Code, ok.Body)
	}
}

// refusalText returns the "error" field of a JSON refusal body.
func refusalText(w *httptest.ResponseRecorder) string {
	var body struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Error
}

// TestImpersonatePasskeyOnlyAdminRefusedByName: a superadmin whose only factor is a
// passkey has MFAEnabled true and no confirmed TOTP secret, so verifyStepUpCode can
// never say yes. They are told that, and the attempts are refused before the account
// budget is charged, since that budget also gates webauthnLoginFinish and charging it
// here would spend the only logins this admin has.
func TestImpersonatePasskeyOnlyAdminRefusedByName(t *testing.T) {
	s, as, aud, secret := impServer(t)
	ctx := context.Background()
	mail := &lockoutMailer{}
	s.Auth.Mailer = mail
	wa, err := BuildWebAuthn("localhost", "dagweave", []string{"http://localhost"})
	if err != nil {
		t.Fatalf("BuildWebAuthn: %v", err)
	}
	s.Auth.WebAuthn = wa
	target, _ := as.UserByEmail(ctx, "target@test")

	// A second superadmin holding a passkey and nothing else.
	s.Auth.AdminEmails["passkey@test"] = true
	seedUser(t, as, "passkey@test", "correct-horse")
	pk, _ := as.UserByEmail(ctx, "passkey@test")
	_ = as.SetEmailVerified(ctx, pk.ID)
	insertPasskey(t, as, pk.ID, "imp-cred")
	pk, _ = as.UserByEmail(ctx, "passkey@test")
	if !pk.MFAEnabled {
		t.Fatal("the passkey admin's mfa_enabled is false, so this fixture stops at the enrolment gate " +
			"above the refusal and never reaches the arm under test")
	}
	if _, err := as.TOTPSecret(ctx, pk.ID); !errors.Is(err, auth.ErrMFANotEnrolled) {
		t.Fatalf("the passkey admin's confirmed TOTP secret read back %v, want ErrMFANotEnrolled: an admin "+
			"who has an authenticator app is not the account this test is about", err)
	}

	// Two past the cap, so a route that charged them would have locked the account.
	body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":"000000"}`, target.ID)
	for i := 0; i < auth.MFAAccountMaxAttempts+2; i++ {
		w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, issueCookie(t, s, as, "passkey@test"))
		if w.Code != http.StatusForbidden {
			t.Fatalf("attempt %d by an admin with no authenticator app: status %d, want 403 (%s)", i+1, w.Code, w.Body)
		}
		if got := refusalText(w); got != errImpersonateNeedsTOTP.Error() {
			t.Fatalf("attempt %d refused with %q, want %q: every arm of this gate answers 403, and telling an "+
				"admin their code is wrong when no code could ever be right sends them back to an "+
				"authenticator app they never enrolled", i+1, got, errImpersonateNeedsTOTP.Error())
		}
	}
	if n, _ := as.FailedStepUps(ctx, pk.ID, auth.MFAAccountWindow); n != 0 {
		t.Fatalf("the account counted %d failures over %d impersonation attempts by an admin with no "+
			"authenticator app, want 0: not one of them could have succeeded, and the counter they spend "+
			"is the same one gating this admin's passkey login", n, auth.MFAAccountMaxAttempts+2)
	}
	if got := mail.notices(); len(got) != 0 {
		t.Fatalf("lockout notices = %+v, want none: nothing was being guessed at, so a mail telling this "+
			"admin their second factor is under attack names an incident that did not happen", got)
	}

	// Costing nothing must not mean leaving no trace: the grind was legible before.
	ev, err := aud.ListAudit(store.AuditFilter{OwnerID: pk.ID})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(ev) != auth.MFAAccountMaxAttempts+2 {
		t.Fatalf("the audit trail holds %d events for %d refused impersonation attempts, want one each: a "+
			"stolen cookie on this admin can still hammer the route, and the rows are the only thing that "+
			"says so afterwards", len(ev), auth.MFAAccountMaxAttempts+2)
	}
	var details map[string]any
	_ = json.Unmarshal(ev[0].Details, &details)
	if ev[0].Action != auditActionImpersonateStart || ev[0].Outcome != store.AuditOutcomeFailure ||
		details["reason"] != "no_totp_enrolled" {
		t.Fatalf("the newest event is %s/%s reason %v, want %s/%s reason no_totp_enrolled: bad_mfa in this row "+
			"tells whoever reads the trail the same lie the message told the admin",
			ev[0].Action, ev[0].Outcome, details["reason"], auditActionImpersonateStart, store.AuditOutcomeFailure)
	}

	// 401 is the forged assertion failing; 429 would be the budget impersonation spent.
	pending := doLoginExpectingMFAFrom(t, s, "passkey@test", "correct-horse", "203.0.113.9")
	beginW := httptest.NewRecorder()
	beginBody := fmt.Sprintf(`{"pendingToken":%q}`, pending)
	s.webauthnLoginBegin(beginW, fromIP(jsonReq("/api/auth/login/mfa/webauthn/begin", beginBody), "203.0.113.10"))
	if beginW.Code != http.StatusOK {
		t.Fatalf("passkey login/begin = %d, want 200 (%s)", beginW.Code, beginW.Body)
	}
	finishW := httptest.NewRecorder()
	finishBody := fmt.Sprintf(`{"pendingToken":%q,"credential":{"id":"imp-cred","response":{}}}`, pending)
	s.webauthnLoginFinish(finishW, fromIP(jsonReq("/api/auth/login/mfa/webauthn/finish", finishBody), "203.0.113.11"))
	if finishW.Code != http.StatusUnauthorized {
		t.Fatalf("this admin's passkey login after %d refused impersonations: status %d, want 401 (%s): 429 "+
			"is the account cap, and an hour locked out of the one factor they hold is what those attempts "+
			"cost when the route charged them", auth.MFAAccountMaxAttempts+2, finishW.Code, finishW.Body)
	}

	// The carve-out is one account state wide: an enrolled admin still pays for a wrong code.
	enrolled, _ := as.UserByEmail(ctx, "admin@test")
	wrong := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, wrongCode(t, secret))
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", wrong, issueCookie(t, s, as, "admin@test"))
	if w.Code != http.StatusForbidden || refusalText(w) != errMFABadCode.Error() {
		t.Fatalf("an enrolled admin's wrong code: status %d, %q (%s), want 403 and %q",
			w.Code, refusalText(w), w.Body, errMFABadCode.Error())
	}
	if n, _ := as.FailedStepUps(ctx, enrolled.ID, auth.MFAAccountWindow); n != 1 {
		t.Fatalf("an enrolled admin's wrong code counted %d against the account, want 1: the enrolment read "+
			"has to refuse the caller who could never pass, not switch the budget off for everyone", n)
	}

	// Sitting at the cap on real passkey failures, the answer is still the enrolment.
	for i := 0; i < auth.MFAAccountMaxAttempts; i++ {
		if _, err := as.RecordFailedStepUp(ctx, pk.ID, auth.MFAAccountWindow); err != nil {
			t.Fatalf("RecordFailedStepUp: %v", err)
		}
	}
	capped := do(t, s, http.MethodPost, "/api/admin/impersonate", body, issueCookie(t, s, as, "passkey@test"))
	if got := refusalText(capped); capped.Code != http.StatusForbidden || got != errImpersonateNeedsTOTP.Error() {
		t.Fatalf("a passkey-only admin whose passkey logins have already met the cap: status %d, %q, want 403 "+
			"and %q: a 429 here sends them off to wait out a window that will not help, which is the same "+
			"lie about a fixable problem the wrong-code message told", capped.Code, got, errImpersonateNeedsTOTP.Error())
	}
	if got := mail.notices(); len(got) != 0 {
		t.Fatalf("lockout notices = %+v, want none: the cap must not be asked by a caller it cannot answer for, "+
			"or a route this admin could never pass mails them a second warning about an attack", got)
	}
	if err := as.ClearFailedStepUps(ctx, pk.ID); err != nil {
		t.Fatalf("ClearFailedStepUps: %v", err)
	}

	// The premise: an authenticator app is the only thing that was missing.
	pkSecret, _ := enrollAndConfirm(t, s, pk)
	live := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, totpCode(t, pkSecret))
	if ok := do(t, s, http.MethodPost, "/api/admin/impersonate", live, issueCookie(t, s, as, "passkey@test")); ok.Code != http.StatusOK {
		t.Fatalf("the same admin and the same target once an authenticator app is enrolled: status %d, want "+
			"200 (%s): the refusals above prove nothing unless this leg passes", ok.Code, ok.Body)
	}
}

// TestImpersonateNonAdmin404: an ordinary user cannot see the endpoint (bare 404).
func TestImpersonateNonAdmin404(t *testing.T) {
	s, as, _, _ := impServer(t)
	target, _ := as.UserByEmail(context.Background(), "target@test")
	body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":"000000"}`, target.ID)
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, issueCookie(t, s, as, "target@test"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("non-admin start status %d, want 404 (%s)", w.Code, w.Body)
	}
}

// TestImpersonateCannotTargetSuperadmin: a superadmin may not impersonate another
// superadmin.
func TestImpersonateCannotTargetSuperadmin(t *testing.T) {
	s, as, _, secret := impServer(t)
	// A second superadmin, verified, as the target.
	s.Auth.AdminEmails["admin2@test"] = true
	seedUser(t, as, "admin2@test", "correct-horse")
	a2, _ := as.UserByEmail(context.Background(), "admin2@test")
	_ = as.SetEmailVerified(context.Background(), a2.ID)

	admin := issueCookie(t, s, as, "admin@test")
	body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, a2.ID, totpCode(t, secret))
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, admin)
	if w.Code != http.StatusForbidden {
		t.Fatalf("impersonate-admin status %d, want 403 (%s)", w.Code, w.Body)
	}
}

// TestImpersonateStartAudited: a successful start is attributed to the real admin
// with the target as the object.
func TestImpersonateStartAudited(t *testing.T) {
	s, as, _, secret := impServer(t)
	target, _ := as.UserByEmail(context.Background(), "target@test")
	admin, _ := as.UserByEmail(context.Background(), "admin@test")
	_ = startImp(t, s, as, secret)

	// Scoped to the target's team; actor is the admin.
	e := onlyEvent(t, s.Audit, target.ID)
	if e.Action != auditActionImpersonateStart || e.Outcome != store.AuditOutcomeSuccess {
		t.Fatalf("event = %s/%s, want impersonate.start/success", e.Action, e.Outcome)
	}
	if e.ActorUserID != admin.ID || e.ActorEmail != "admin@test" {
		t.Errorf("actor = %s/%s, want the real admin", e.ActorUserID, e.ActorEmail)
	}
	if e.ObjectID != target.ID {
		t.Errorf("object = %s, want the target %s", e.ObjectID, target.ID)
	}
}

// TestRecordAuditImpersonationAttribution unit-tests the attribution: an audited
// action taken while impersonating is recorded against the real admin, never the
// victim, and notes the impersonated target in the details.
func TestRecordAuditImpersonationAttribution(t *testing.T) {
	s, _, _, _ := impServer(t)
	ws := s.Audit

	r := httptest.NewRequest(http.MethodPost, "/", nil)
	ctx := contextWithUser(r.Context(), auth.User{ID: "target-id", Email: "target@test"})
	ctx = contextWithImpersonation(ctx, impersonation{realAdminID: "admin-id", realAdminEmail: "admin@test"})
	r = r.WithContext(ctx)

	s.recordAudit(r, "owner-team", auditActionWorkflowUpdate, store.AuditOutcomeSuccess, "workflow", "wf1", nil)

	e := onlyEvent(t, ws, "owner-team")
	if e.ActorUserID != "admin-id" || e.ActorEmail != "admin@test" {
		t.Fatalf("actor = %s/%s, want the real admin (never the victim)", e.ActorUserID, e.ActorEmail)
	}
	var d map[string]any
	if err := json.Unmarshal(e.Details, &d); err != nil {
		t.Fatalf("details: %v", err)
	}
	if d["impersonatedUserId"] != "target-id" {
		t.Errorf("details.impersonatedUserId = %v, want target-id", d["impersonatedUserId"])
	}
}

// TestImpersonateReadAllowedWriteDenied proves the read-mostly guarantee end to end:
// while impersonating, a GET on the target's workflow succeeds but a PUT (a write
// through authorize) is denied 403.
func TestImpersonateReadAllowedWriteDenied(t *testing.T) {
	s, as, _, secret := impServer(t)
	target, _ := as.UserByEmail(context.Background(), "target@test")
	// A workflow the target owns, so an impersonating read/write hits it.
	wfID, err := s.Store.Create(json.RawMessage(`{}`), "wf1", "", target.ID)
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	imp := startImp(t, s, as, secret)

	// Read: allowed.
	if w := do(t, s, http.MethodGet, "/api/workflows/"+wfID, "", imp); w.Code != http.StatusOK {
		t.Fatalf("impersonated GET status %d, want 200 (%s)", w.Code, w.Body)
	}
	// Write (workflow:write through authorize): denied.
	if w := do(t, s, http.MethodPut, "/api/workflows/"+wfID, `{}`, imp); w.Code != http.StatusForbidden {
		t.Fatalf("impersonated PUT status %d, want 403 (%s)", w.Code, w.Body)
	}
}

// TestImpersonateMFADisableBlocked proves the requireNotImpersonating layer: a route
// that bypasses authorize (MFA disable) is refused 403 while impersonating, so the
// admin can never strip the victim's second factor.
func TestImpersonateMFADisableBlocked(t *testing.T) {
	s, as, _, secret := impServer(t)
	imp := startImp(t, s, as, secret)
	w := do(t, s, http.MethodPost, "/api/auth/mfa/disable", `{"code":"000000"}`, imp)
	if w.Code != http.StatusForbidden {
		t.Fatalf("impersonated MFA-disable status %d, want 403 (%s)", w.Code, w.Body)
	}
}

// TestImpersonateGitImportBlocked proves the git/import route, which creates
// workflows but only authorizes repo:read and so slips past the authorize() gate, is
// blocked by requireNotImpersonating (403) rather than importing as the victim.
func TestImpersonateGitImportBlocked(t *testing.T) {
	s, as, _, secret := impServer(t)
	imp := startImp(t, s, as, secret)
	w := do(t, s, http.MethodPost, "/api/git/import", `{"repo":"o/r"}`, imp)
	if w.Code != http.StatusForbidden {
		t.Fatalf("impersonated git/import status %d, want 403 (%s)", w.Code, w.Body)
	}
}

// TestImpersonateNoNesting proves an impersonation session cannot start another: the
// effective user is the non-admin target, so requireSuperadmin returns a bare 404.
func TestImpersonateNoNesting(t *testing.T) {
	s, as, _, secret := impServer(t)
	imp := startImp(t, s, as, secret)
	target, _ := as.UserByEmail(context.Background(), "target@test")
	body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, totpCode(t, secret))
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, imp)
	if w.Code != http.StatusNotFound {
		t.Fatalf("nested start status %d, want 404 (%s)", w.Code, w.Body)
	}
}

// TestImpersonateStopRestoresAdmin proves stop ends the impersonation and returns
// the admin to their own session (a fresh cookie whose /api/auth/me is the admin,
// not the target), and that the impersonation session is revoked.
func TestImpersonateStopRestoresAdmin(t *testing.T) {
	s, as, _, secret := impServer(t)
	imp := startImp(t, s, as, secret)

	w := do(t, s, http.MethodPost, "/api/admin/impersonate/stop", `{}`, imp)
	if w.Code != http.StatusOK {
		t.Fatalf("stop status %d, want 200 (%s)", w.Code, w.Body)
	}
	restored := sessionCookieFrom(w)
	if restored == nil {
		t.Fatal("stop did not reissue a session cookie")
	}
	// The old impersonation cookie is now dead.
	if _, err := s.Auth.Sessions.Verify(context.Background(), imp.Value); err == nil {
		t.Error("impersonation session still valid after stop")
	}
	// The restored cookie is the admin's own, non-impersonated identity.
	me := do(t, s, http.MethodGet, "/api/auth/me", "", restored)
	if me.Code != http.StatusOK {
		t.Fatalf("me after stop status %d, want 200 (%s)", me.Code, me.Body)
	}
	var u map[string]any
	_ = json.Unmarshal(me.Body.Bytes(), &u)
	if u["email"] != "admin@test" {
		t.Errorf("restored identity = %v, want admin@test", u["email"])
	}
	if u["impersonating"] == true {
		t.Error("restored session still marked as impersonating")
	}
}

// TestImpersonateTTLExpiryStops proves a past-expiry impersonation session no longer
// acts as the target: the whole session has expired, so a request is 401.
func TestImpersonateTTLExpiryStops(t *testing.T) {
	s, as, _, _ := impServer(t)
	admin, _ := as.UserByEmail(context.Background(), "admin@test")
	target, _ := as.UserByEmail(context.Background(), "target@test")

	token := "expired-imp-token"
	past := time.Now().Add(-time.Minute)
	adminID := admin.ID
	if err := as.CreateSession(context.Background(), auth.Session{
		TokenHash:              auth.HashToken(token),
		UserID:                 target.ID,
		CreatedAt:              time.Now().Add(-time.Hour),
		ExpiresAt:              past,
		LastSeenAt:             time.Now().Add(-time.Hour),
		ImpersonatorUserID:     &adminID,
		ImpersonationExpiresAt: &past,
	}); err != nil {
		t.Fatalf("create expired session: %v", err)
	}
	w := do(t, s, http.MethodGet, "/api/auth/me", "", &http.Cookie{Name: sessionCookie, Value: token})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expired impersonation me status %d, want 401 (%s)", w.Code, w.Body)
	}
}

// TestImpersonateArtifactTokenBlocked: the mint authorizes run:read, so the
// read-mostly gate in authorize() waves it through, but what it hands back is a
// bearer URL on an origin that never sees a session and that stays live after the
// impersonation is stopped. The fixture is an impersonation session, so it lives
// here rather than beside the other artifact-token tests.
func TestImpersonateArtifactTokenBlocked(t *testing.T) {
	s, as, _, secret := impServer(t)
	target, _ := as.UserByEmail(context.Background(), "target@test")
	mem, ok := s.Store.(*store.Memory)
	if !ok {
		t.Fatalf("the fixture's store is %T, which cannot hold a run to mint against", s.Store)
	}
	s.Runs = mem
	s.Dispatcher = NewDispatcher()
	tokens := &mintCounter{ArtifactTokenStore: mem}
	s.ArtifactTokens = tokens
	s.ArtifactOrigin = artifactOrigin
	runID := twoArtifactRun(t, mem, target.ID)

	body := `{"bucket":"artifacts","key":"` + reportKey + `"}`
	own := do(t, s, http.MethodPost, "/api/runs/"+runID+"/artifacts/token", body, issueCookie(t, s, as, "target@test"))
	if own.Code != http.StatusOK {
		t.Fatalf("the target minting on their own run: status %d, want 200 (%s); the fixture stops short of "+
			"the arm under test", own.Code, own.Body)
	}
	minted := tokens.minted

	imp := startImp(t, s, as, secret)
	w := do(t, s, http.MethodPost, "/api/runs/"+runID+"/artifacts/token", body, imp)
	if w.Code != http.StatusForbidden {
		t.Fatalf("impersonated artifact-token mint status %d, want 403 (%s)", w.Code, w.Body)
	}
	if tokens.minted != minted {
		t.Fatalf("the refused mint still recorded a capability (%d then %d): a URL that outlives the "+
			"impersonation session and needs no cookie to redeem", minted, tokens.minted)
	}
}
