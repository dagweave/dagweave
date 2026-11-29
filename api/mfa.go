package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/pquerna/otp/totp"
	"golang.org/x/time/rate"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// defaultMFAIssuer is the label an authenticator app shows for the account when
// no MFA_ISSUER is configured.
const defaultMFAIssuer = "dagweave"

// mfaLimit returns the process-wide step-up throttle, building it once. It is
// keyed by the pending step-up token, matching the login/signup throttle's
// rate/burst/bound so a brute-force against one token is capped well before the
// token's hard attempt cap.
func (s *Server) mfaLimit() *keyedLimiter {
	s.mfaThrottleOnce.Do(func() {
		s.mfaThrottle = newKeyedLimiter(authRatePerSec, authBurst, authLimiterMax)
	})
	return s.mfaThrottle
}

// mfaNoticeLimit returns the process-wide budget for the account-lockout mail,
// building it once. One token per account per MFAAccountWindow, which is the same
// window the failure count decays over: a second mail can only be earned by an
// attack that outlives the one that sent the first.
func (s *Server) mfaNoticeLimit() *keyedLimiter {
	s.mfaNoticeOnce.Do(func() {
		s.mfaNotice = newKeyedLimiter(rate.Every(auth.MFAAccountWindow), 1, authLimiterMax)
	})
	return s.mfaNotice
}

func (s *Server) mfaIssuer() string {
	if s.Auth != nil && s.Auth.Issuer != "" {
		return s.Auth.Issuer
	}
	return defaultMFAIssuer
}

// beginMFAStepUp is the MFA branch of a successful password login: instead of a
// session cookie it mints a short-lived, single-use pending token and returns it
// so the client can complete sign-in at POST /api/auth/login/mfa with a TOTP or
// recovery code. No session exists until that second factor is proven.
func (s *Server) beginMFAStepUp(w http.ResponseWriter, r *http.Request, u auth.User) {
	plaintext, hash, err := auth.GenerateMFAToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	now := time.Now()
	err = s.Auth.MFAStore.CreateMFAToken(r.Context(), auth.MFAToken{
		TokenHash: hash,
		UserID:    u.ID,
		CreatedAt: now,
		ExpiresAt: now.Add(auth.DefaultMFATokenTTL),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mfaRequired":  true,
		"pendingToken": plaintext,
	})
}

// enrollTOTP starts an authenticator-app enrollment for the signed-in user: it
// generates a fresh TOTP secret, stores it as pending (unconfirmed), and returns
// the secret plus a server-rendered QR PNG (base64) so the frontend needs no QR
// library. The factor is not active until confirmTOTP validates a code.
func (s *Server) enrollTOTP(w http.ResponseWriter, r *http.Request) {
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      s.mfaIssuer(),
		AccountName: u.Email,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.Auth.MFAStore.SetPendingTOTP(r.Context(), u.ID, key.Secret()); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	img, err := key.Image(240, 240)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionMFAEnroll, store.AuditOutcomeSuccess, "", "", nil)
	writeJSON(w, http.StatusOK, map[string]string{
		"secret":     key.Secret(),
		"otpauthUrl": key.URL(),
		"qr":         "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()),
	})
}

// confirmTOTP finishes enrollment: it validates a code against the user's pending
// secret, and only then promotes it to the confirmed factor, flips MFAEnabled on,
// and returns a fresh batch of single-use recovery codes once (they are never
// retrievable again). A wrong code leaves enrollment pending.
func (s *Server) confirmTOTP(w http.ResponseWriter, r *http.Request) {
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	code := codeFromBody(r)
	secret, err := s.Auth.MFAStore.PendingTOTP(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusBadRequest, errMFANotPending)
		return
	}
	if !totp.Validate(code, secret) {
		writeError(w, http.StatusBadRequest, errMFABadCode)
		return
	}
	plaintext, hashes, err := auth.GenerateRecoveryCodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.Auth.MFAStore.ConfirmTOTP(r.Context(), u.ID, hashes); err != nil {
		// A second confirm, or a disable, can spend the enrolment between the read and here.
		if errors.Is(err, auth.ErrMFAPendingNotFound) {
			writeError(w, http.StatusBadRequest, errMFANotPending)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionMFAConfirm, store.AuditOutcomeSuccess, "", "", nil)
	writeJSON(w, http.StatusOK, map[string][]string{"recoveryCodes": plaintext})
}

// disableMFA turns two-factor off for the signed-in user. It requires a current
// TOTP code so a walk-up attacker at an unlocked session cannot strip the factor,
// then clears the secret + recovery codes and flips MFAEnabled off.
func (s *Server) disableMFA(w http.ResponseWriter, r *http.Request) {
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	code := codeFromBody(r)
	secret, err := s.Auth.MFAStore.TOTPSecret(r.Context(), u.ID)
	if failedToAsk(err, auth.ErrMFANotEnrolled) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("disabling two-factor: reading the secret", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("two-factor is not enabled"))
		return
	}
	// Turning the factor off is guessing it, so it charges the login step-up budget before the check.
	if !s.spendStepUp(w, r, u) {
		return
	}
	if !totp.Validate(code, secret) {
		writeError(w, http.StatusBadRequest, errMFABadCode)
		return
	}
	_ = s.Auth.MFAStore.RefundFailedStepUp(r.Context(), u.ID)
	if err := s.Auth.MFAStore.DisableMFA(r.Context(), u.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionMFADisable, store.AuditOutcomeSuccess, "", "", nil)
	w.WriteHeader(http.StatusOK)
}

// spendStepUp charges one failed-guess point against the account budget before the
// guess is verified, and reports whether to go on. It fails closed: a charge the
// store cannot record answers 503 and returns false, so a guess the budget could not
// count never reaches the verifier, and a right code cannot slip in ahead of the
// count. Once the budget is spent it answers 429. The increment is atomic and returns
// the new count, so concurrent guesses cannot all pass the cap, and it runs on a
// context the client cannot cancel by hanging up. A proven factor refunds its own charge.
func (s *Server) spendStepUp(w http.ResponseWriter, r *http.Request, u auth.User) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), stepUpChargeTimeout)
	defer cancel()
	_, charged, err := s.Auth.MFAStore.ChargeFailedStepUp(ctx, u.ID, auth.MFAAccountWindow, auth.MFAAccountMaxAttempts)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("step-up: charging the failed attempt", err))
		//failopen:allow spendStepUp open=false 0326-the-error-that-became-an-answer.md -- the 503 is already written, so false stops the guess instead of letting an uncounted one reach the verifier
		return false
	}
	if !charged {
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionMFAStepUp, store.AuditOutcomeFailure, "", "",
			map[string]string{"reason": "account_attempts_exhausted"})
		s.notifyMFALockout(r, u, auth.MFAAccountMaxAttempts)
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		//failopen:allow spendStepUp open=false 0326-the-error-that-became-an-answer.md -- the 429 is already written, so false stops a guess the budget has no room for
		return false
	}
	return true
}

// notifyMFALockout tells the account holder that their second factor is being
// guessed at. It sits beside the audit row rather than at the failure that spent
// the last of the budget, so all three endpoints that charge it are covered by the
// one call and an attack that stops short of a refusal has inconvenienced nobody
// yet. Best-effort: a send error is logged, so the refusal never depends on the
// mail going out, and nothing happens at all without a mailer wired.
func (s *Server) notifyMFALockout(r *http.Request, u auth.User, attempts int) {
	if s.Auth.Mailer == nil || !s.mfaNoticeLimit().allow(u.ID) {
		return
	}
	if err := s.Auth.Mailer.SendMFALockout(r.Context(), u.Email, attempts); err != nil {
		log.Printf("send mfa lockout notice for %s: %v", u.Email, err)
	}
}

// stepUpChargeTimeout bounds the detached charge below, so a write that outlives the
// request cannot outlive it for long.
const stepUpChargeTimeout = 5 * time.Second

// chargePendingToken charges the pending step-up token before the guess is verified
// and reports the new attempt count, so a token the store cannot charge never reaches
// the verifier. Like spendStepUp it runs on a context the client cannot cancel.
func (s *Server) chargePendingToken(r *http.Request, hash string) (int, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), stepUpChargeTimeout)
	defer cancel()
	return s.Auth.MFAStore.IncMFATokenAttempts(ctx, hash)
}

// killPendingToken destroys a token that has spent its own cap and the challenge
// bound to it, so its window cannot be ground down past the cap.
func (s *Server) killPendingToken(r *http.Request, hash string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), stepUpChargeTimeout)
	defer cancel()
	_ = s.Auth.MFAStore.DeleteMFAToken(ctx, hash)
	_ = s.Auth.MFAStore.DeleteWebAuthnSession(ctx, webauthnLoginKey(hash))
}

// loginMFA completes a password login that required a second factor. It verifies
// the pending step-up token, then a TOTP code or a single-use recovery code, and
// only then issues the session. Every failed code increments the token's attempt
// counter; once the hard cap is hit the token is destroyed so a 6-digit code
// cannot be ground down. A second counter on the account outlives the token, so
// another password login does not buy another five guesses. Throttled per
// source IP and per pending token.
func (s *Server) loginMFA(w http.ResponseWriter, r *http.Request) {
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		PendingToken string `json:"pendingToken"`
		Code         string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	if body.PendingToken == "" {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	hash := auth.HashToken(body.PendingToken)
	// Throttle per pending token before any store work, so the token is the
	// rate-limit key an attacker cannot rotate without a fresh password login.
	if !s.mfaLimit().allow(hash) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	tok, err := s.Auth.MFAStore.MFATokenByHash(r.Context(), hash)
	if failedToAsk(err, auth.ErrMFATokenNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("mfa login: reading the pending token", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	u, err := s.Auth.Store.UserByID(r.Context(), tok.UserID)
	if failedToAsk(err, auth.ErrUserNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("mfa login: reading the account", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	// Charge the account and the token before verifying, so a guess the store cannot count never reaches the verifier.
	if !s.spendStepUp(w, r, u) {
		return
	}
	tokenN, err := s.chargePendingToken(r, hash)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("mfa login: charging the pending token", err))
		return
	}
	if tokenN > auth.MFAMaxAttempts {
		// The token has spent its cap, so destroy it and refuse before verifying, which also stops concurrent guesses past the cap.
		s.killPendingToken(r, hash)
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionMFAStepUp, store.AuditOutcomeFailure, "", "",
			map[string]string{"reason": "attempts_exhausted"})
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	verified, err := s.verifyStepUpCode(r, u.ID, body.Code)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("mfa login: reading the second factor", err))
		return
	}
	if verified {
		_ = s.Auth.MFAStore.DeleteMFAToken(r.Context(), hash)
		_ = s.Auth.MFAStore.RefundFailedStepUp(r.Context(), u.ID)
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionMFAStepUp, store.AuditOutcomeSuccess, "", "", nil)
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogin, store.AuditOutcomeSuccess, "", "", nil)
		s.issueSession(w, r, u)
		return
	}
	killed := ""
	if tokenN >= auth.MFAMaxAttempts {
		s.killPendingToken(r, hash)
		killed = "attempts_exhausted"
	}
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionMFAStepUp, store.AuditOutcomeFailure, "", "",
		map[string]string{"reason": orDefault(killed, "bad_code")})
	writeError(w, http.StatusUnauthorized, errUnauthorized)
}

// verifyStepUpCode accepts either a valid TOTP code for the user's confirmed
// secret or one of their unused recovery codes (which it consumes). It returns
// false when the user has no confirmed factor or neither check passes, and an
// error when the store couldn't say.
func (s *Server) verifyStepUpCode(r *http.Request, userID, code string) (bool, error) {
	secret, err := s.Auth.MFAStore.TOTPSecret(r.Context(), userID)
	if failedToAsk(err, auth.ErrMFANotEnrolled) {
		return false, err
	}
	if err == nil && totp.Validate(strings.TrimSpace(code), secret) {
		return true, nil
	}
	return s.Auth.MFAStore.UseRecoveryCode(r.Context(), userID, auth.HashRecoveryCode(normalizeRecoveryCode(code)))
}

// errMFABadCode is the uniform rejection for a wrong TOTP code at confirm/disable.
var errMFABadCode = errors.New("that code is incorrect. Check your authenticator app and try again")

// errMFANotPending is what confirm answers when there is no enrolment to finish,
// whether the read or the write is the one that finds that out.
var errMFANotPending = errors.New("start two-factor setup first")

// codeFromBody reads the "code" field from a JSON body, trimmed.
func codeFromBody(r *http.Request) string {
	var body struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body)
	return strings.TrimSpace(body.Code)
}

// normalizeRecoveryCode canonicalises a typed recovery code to the stored form:
// uppercased, with spaces and dashes stripped, so formatting a user added by hand
// does not defeat the lookup.
func normalizeRecoveryCode(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	code = strings.ReplaceAll(code, " ", "")
	code = strings.ReplaceAll(code, "-", "")
	return code
}

// orDefault returns v when non-empty, else def.
func orDefault(v, def string) string {
	if v != "" {
		return v
	}
	return def
}
