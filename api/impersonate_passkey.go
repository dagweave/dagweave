// A passkey step-up for impersonation. The login ceremony in
// webauthn.go is keyed on the pending-MFA token hash and this caller holds a full
// session instead, so this is a second begin/finish pair keyed on that session.
// User verification is required: a platform passkey lives on the same machine as
// the cookie, so without a PIN or a biometric this step-up is a click by whoever
// is sitting at the unlocked browser.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

var (
	errImpersonateNeedsUVPasskey = errors.New("impersonation needs a passkey that verifies you with a PIN or a biometric, and this account has none registered")
	errImpersonateBadPasskey     = errors.New("that passkey could not be verified. Start the passkey step again and retry")
)

// impersonateStepUpKey namespaces the challenge by the caller's own session, so an
// assertion begun in one session cannot be finished from another.
func impersonateStepUpKey(sessionHash string) string { return "impersonate:" + sessionHash }

// stepUpEvidence is the evidence this route will act on, and dropping a value from
// it changes which passkeys count. Observed is every passkey registered before
// user verification was recorded: user verification an authenticator volunteered
// under a ceremony that demanded nothing, which is weaker than required and is still
// the best the record holds for them.
var stepUpEvidence = []string{auth.UVEvidenceRequired, auth.UVEvidenceObserved}

// uvPasskeys loads the caller's credentials and keeps the ones the record says can
// verify their holder. The rest cannot satisfy a UV-required assertion, so challenging
// them would charge the account for a factor that was never going to pass. Filtering
// here also binds the finish: the allow-list goes into the stored session, and
// ValidateLogin refuses a credential id that is not in it.
func (s *Server) uvPasskeys(r *http.Request, u auth.User) (webauthnUser, error) {
	stored, err := s.Auth.MFAStore.WebAuthnCredentialsByUser(r.Context(), u.ID)
	if err != nil {
		return webauthnUser{}, err
	}
	creds := make([]webauthn.Credential, 0, len(stored))
	for _, sc := range stored {
		if !slices.Contains(stepUpEvidence, sc.UVEvidence) {
			continue
		}
		var c webauthn.Credential
		if err := json.Unmarshal(sc.Data, &c); err != nil {
			return webauthnUser{}, err
		}
		creds = append(creds, c)
	}
	return webauthnUser{user: u, creds: creds}, nil
}

// impersonateStepUpCaller resolves the superadmin and the session hash both halves of
// the ceremony key on, writing its own refusal. Nesting is refused here as well as in
// startImpersonation: requireSuperadmin already 404s an impersonated caller, and this
// says so by name if that ever stops being true.
func (s *Server) impersonateStepUpCaller(w http.ResponseWriter, r *http.Request) (auth.User, string, bool) {
	if !s.webauthnOn() {
		http.NotFound(w, r)
		return auth.User{}, "", false
	}
	admin, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return auth.User{}, "", false
	}
	_, nested, err := s.impersonationContext(r)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("impersonation: reading the session", err))
		//failopen:allow impersonateStepUpCaller open=false 0326-the-error-that-became-an-answer.md -- the 503 is already written, so false stops the ceremony instead of letting the caller through
		return auth.User{}, "", false
	}
	if nested {
		writeError(w, http.StatusForbidden, errNoNestedImpersonation)
		return auth.User{}, "", false
	}
	c, err := r.Cookie(s.sessionCookieName())
	if err != nil || c.Value == "" {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return auth.User{}, "", false
	}
	return admin, auth.HashToken(c.Value), true
}

// impersonatePasskeyBegin mints an assertion challenge over the caller's own
// UV-capable passkeys and stashes it under their session. It never asks the account
// cap and charges nothing: nothing has been guessed yet, and the one refusal it does
// write is the one no amount of waiting fixes, which belongs above the budget and
// not below it.
func (s *Server) impersonatePasskeyBegin(w http.ResponseWriter, r *http.Request) {
	admin, hash, ok := s.impersonateStepUpCaller(w, r)
	if !ok {
		return
	}
	wu, err := s.uvPasskeys(r, admin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if len(wu.creds) == 0 {
		s.auditEvent(r, admin.ID, admin.ID, admin.Email, auditActionImpersonateStart,
			store.AuditOutcomeFailure, "", "", map[string]string{"reason": "no_uv_passkey"})
		writeError(w, http.StatusForbidden, errImpersonateNeedsUVPasskey)
		return
	}
	options, session, err := s.Auth.WebAuthn.BeginLogin(wu, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.storeWebAuthnSession(r, impersonateStepUpKey(hash), session); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, options)
}

// impersonatePasskeyFinish verifies the assertion against the challenge this session
// began and, on success, hands over the impersonation. The stored challenge is
// deleted before the session is minted, so the same assertion cannot be posted a
// second time for a second one. A failed assertion charges the account budget that
// webauthnLoginFinish and the TOTP path already share.
func (s *Server) impersonatePasskeyFinish(w http.ResponseWriter, r *http.Request) {
	admin, hash, ok := s.impersonateStepUpCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		TargetUserID string          `json:"targetUserId"`
		Credential   json.RawMessage `json:"credential"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	session, err := s.loadWebAuthnSession(r, impersonateStepUpKey(hash))
	if err != nil {
		writeError(w, http.StatusBadRequest, errWebAuthnNoSession)
		return
	}
	// Charge before verifying, so an assertion the store cannot count never reaches the verifier.
	if !s.spendStepUp(w, r, admin) {
		return
	}
	verified, err := s.verifyStepUpPasskey(r, admin, *session, body.Credential)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("impersonation: reading the passkeys", err))
		return
	}
	if !verified {
		s.auditEvent(r, admin.ID, admin.ID, admin.Email, auditActionImpersonateStart,
			store.AuditOutcomeFailure, "user", body.TargetUserID, map[string]string{"reason": "bad_passkey"})
		writeError(w, http.StatusForbidden, errImpersonateBadPasskey)
		return
	}
	_ = s.Auth.MFAStore.DeleteWebAuthnSession(r.Context(), impersonateStepUpKey(hash))
	s.impersonateTarget(w, r, admin, body.TargetUserID)
}
