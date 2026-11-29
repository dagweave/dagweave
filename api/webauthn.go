package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// Passkey (WebAuthn) MFA. Passkeys are a second factor that
// sits alongside TOTP and reuse the same login step-up: registration is authed
// (a signed-in user adds an authenticator), and authentication is keyed off the
// existing pending-MFA token. Passwordless-primary (usernameless) login is
// not supported: every ceremony here identifies the user first (a session for
// registration, the pending token for step-up).

// webauthnSessionTTL bounds an in-flight ceremony: the client must finish the
// navigator.credentials call and post the result back within this window. It
// matches the TOTP step-up window so a passkey login is no longer-lived.
const webauthnSessionTTL = auth.DefaultMFATokenTTL

// webauthnRegKey / webauthnLoginKey namespace the stored ceremony challenge so a
// registration session (keyed by user id) and a step-up session (keyed by the
// pending-token hash) never collide.
func webauthnRegKey(userID string) string      { return "reg:" + userID }
func webauthnLoginKey(tokenHash string) string { return "login:" + tokenHash }

// BuildWebAuthn constructs the Relying Party from the resolved RP id + origins.
// It returns an error (so the caller disables passkeys and logs a warning) when
// neither an RP id nor any origin can be determined (the "RP config absent"
// case). displayName labels the RP in the authenticator UI.
func BuildWebAuthn(rpID, displayName string, origins []string) (*webauthn.WebAuthn, error) {
	rpID = strings.TrimSpace(rpID)
	cleaned := make([]string, 0, len(origins))
	for _, o := range origins {
		if o = strings.TrimSpace(o); o != "" {
			cleaned = append(cleaned, o)
		}
	}
	if rpID == "" {
		return nil, errors.New("no WEBAUTHN_RP_ID configured and none could be derived")
	}
	if len(cleaned) == 0 {
		return nil, errors.New("no WEBAUTHN_RP_ORIGINS configured and none could be derived")
	}
	if displayName == "" {
		displayName = defaultMFAIssuer
	}
	return webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: displayName,
		RPOrigins:     cleaned,
		// Client extension outputs aren't signed and dagweave requests none, so one a client volunteers must not fail sign-in.
		ExtensionsUnsolicitedOutputPolicy: protocol.UnsolicitedOutputPolicyIgnore,
	})
}

// webauthnUser adapts an auth.User plus their stored passkeys to the library's
// webauthn.User interface. The WebAuthnID is the user's stable id (the user
// handle), never a display value.
type webauthnUser struct {
	user  auth.User
	creds []webauthn.Credential
}

func (u webauthnUser) WebAuthnID() []byte                         { return []byte(u.user.ID) }
func (u webauthnUser) WebAuthnName() string                       { return u.user.Email }
func (u webauthnUser) WebAuthnDisplayName() string                { return u.user.Email }
func (u webauthnUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// webauthnUserFor loads a user's stored passkeys and rehydrates each into a full
// webauthn.Credential (from the authoritative serialized record) so the library
// has the flags/transports it needs to verify an assertion.
func (s *Server) webauthnUserFor(r *http.Request, u auth.User) (webauthnUser, error) {
	stored, err := s.Auth.MFAStore.WebAuthnCredentialsByUser(r.Context(), u.ID)
	if err != nil {
		return webauthnUser{}, err
	}
	creds := make([]webauthn.Credential, 0, len(stored))
	for _, sc := range stored {
		var c webauthn.Credential
		if err := json.Unmarshal(sc.Data, &c); err != nil {
			return webauthnUser{}, err
		}
		creds = append(creds, c)
	}
	return webauthnUser{user: u, creds: creds}, nil
}

// toAuthCredential projects a validated webauthn.Credential into the storage row,
// serializing the whole record as the authoritative Data blob and lifting the
// scalar lookup/display columns out of it.
func toAuthCredential(userID, name string, c *webauthn.Credential) (auth.WebAuthnCredential, error) {
	data, err := json.Marshal(c)
	if err != nil {
		return auth.WebAuthnCredential{}, err
	}
	return auth.WebAuthnCredential{
		CredentialID:    base64.RawURLEncoding.EncodeToString(c.ID),
		UserID:          userID,
		PublicKey:       c.PublicKey,
		AttestationType: c.AttestationType,
		AAGUID:          c.Authenticator.AAGUID,
		SignCount:       c.Authenticator.SignCount,
		Name:            name,
		CreatedAt:       time.Now(),
		Data:            data,
	}, nil
}

// errWebAuthnNoSession is the uniform rejection when a Finish arrives with no
// live Begin challenge (never started, already used, or expired).
var errWebAuthnNoSession = errors.New("Start the passkey step first, then try again.")

// webauthnRegisterBegin starts a registration ceremony for the signed-in user:
// it mints a challenge (excluding already-registered authenticators), stashes the
// SessionData server-side keyed by the user id, and returns the creation options
// for navigator.credentials.create(). The ceremony demands user verification, so
// the finish refuses an authenticator that only got a tap and the stored credential
// carries a claim the server made and not one it overheard.
func (s *Server) webauthnRegisterBegin(w http.ResponseWriter, r *http.Request) {
	if !s.webauthnOn() {
		http.NotFound(w, r)
		return
	}
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	wu, err := s.webauthnUserFor(r, u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Exclude the user's existing passkeys so an authenticator can't be
	// double-registered.
	exclusions := make([]protocol.CredentialDescriptor, 0, len(wu.creds))
	for _, c := range wu.creds {
		exclusions = append(exclusions, c.Descriptor())
	}
	// Required and not preferred, because preferred is the authenticator's choice.
	options, session, err := s.Auth.WebAuthn.BeginRegistration(wu,
		webauthn.WithExclusions(exclusions),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			UserVerification: protocol.VerificationRequired,
		}))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.storeWebAuthnSession(r, webauthnRegKey(u.ID), session); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, options)
}

// webauthnRegisterFinish verifies the attestation against the stored challenge,
// persists the new passkey (which flips mfa_enabled on), and returns the stored
// summary. The body is { name, credential }; name is the user's label for the
// authenticator, credential is the PublicKeyCredential from the browser.
func (s *Server) webauthnRegisterFinish(w http.ResponseWriter, r *http.Request) {
	if !s.webauthnOn() {
		http.NotFound(w, r)
		return
	}
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	var body struct {
		Name       string          `json:"name"`
		Credential json.RawMessage `json:"credential"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil || len(body.Credential) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	session, err := s.loadWebAuthnSession(r, webauthnRegKey(u.ID))
	if err != nil {
		writeError(w, http.StatusBadRequest, errWebAuthnNoSession)
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBody(bytes.NewReader(body.Credential))
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("Couldn't read that passkey. Try again."))
		return
	}
	wu, err := s.webauthnUserFor(r, u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cred, err := s.Auth.WebAuthn.CreateCredential(wu, *session, parsed)
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("Couldn't verify that passkey. Try again."))
		return
	}
	ac, err := toAuthCredential(u.ID, strings.TrimSpace(body.Name), cred)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Read off the ceremony and not assumed, so a begin that stopped asking cannot claim it did.
	if session.UserVerification == protocol.VerificationRequired {
		ac.UVEvidence = auth.UVEvidenceRequired
	}
	if err := s.Auth.MFAStore.AddWebAuthnCredential(r.Context(), ac); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	_ = s.Auth.MFAStore.DeleteWebAuthnSession(r.Context(), webauthnRegKey(u.ID))
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionWebAuthnRegister, store.AuditOutcomeSuccess, "", "", nil)
	writeJSON(w, http.StatusOK, passkeyView(ac))
}

// passkeyResponse is the public shape of a registered passkey (never the key
// material). id is the base64url credential id used to address it for removal.
type passkeyResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
}

func passkeyView(c auth.WebAuthnCredential) passkeyResponse {
	return passkeyResponse{ID: c.CredentialID, Name: c.Name, CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339)}
}

// webauthnListCredentials returns the signed-in user's registered passkeys for
// the security settings panel.
func (s *Server) webauthnListCredentials(w http.ResponseWriter, r *http.Request) {
	if !s.webauthnOn() {
		http.NotFound(w, r)
		return
	}
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	stored, err := s.Auth.MFAStore.WebAuthnCredentialsByUser(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]passkeyResponse, 0, len(stored))
	for _, c := range stored {
		out = append(out, passkeyView(c))
	}
	writeJSON(w, http.StatusOK, out)
}

// webauthnDeleteCredential removes one of the signed-in user's passkeys. Removing
// the last factor turns MFA off (the store recomputes mfa_enabled); a passkey or
// TOTP that remains keeps it on. A credential the user does not own is a 404.
func (s *Server) webauthnDeleteCredential(w http.ResponseWriter, r *http.Request) {
	if !s.webauthnOn() {
		http.NotFound(w, r)
		return
	}
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	credID := r.PathValue("credId")
	if credID == "" {
		writeError(w, http.StatusBadRequest, errors.New("a credential id is required"))
		return
	}
	removed, err := s.Auth.MFAStore.DeleteWebAuthnCredential(r.Context(), u.ID, credID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !removed {
		http.NotFound(w, r)
		return
	}
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionWebAuthnRemove, store.AuditOutcomeSuccess, "", "", nil)
	w.WriteHeader(http.StatusOK)
}

// webauthnLoginBegin starts a step-up authentication ceremony for a user who has
// passed the password check: it resolves the pending-MFA token to the user, mints
// an assertion challenge over their registered passkeys, and stashes the
// SessionData keyed by the pending-token hash. Throttled exactly like loginMFA.
func (s *Server) webauthnLoginBegin(w http.ResponseWriter, r *http.Request) {
	if !s.webauthnOn() {
		http.NotFound(w, r)
		return
	}
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		PendingToken string `json:"pendingToken"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil || body.PendingToken == "" {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	hash := auth.HashToken(body.PendingToken)
	if !s.mfaLimit().allow(hash) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	tok, err := s.Auth.MFAStore.MFATokenByHash(r.Context(), hash)
	if failedToAsk(err, auth.ErrMFATokenNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("passkey login: reading the pending token", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	u, err := s.Auth.Store.UserByID(r.Context(), tok.UserID)
	if failedToAsk(err, auth.ErrUserNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("passkey login: reading the account", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	wu, err := s.webauthnUserFor(r, u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if len(wu.creds) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("This account has no passkey."))
		return
	}
	options, session, err := s.Auth.WebAuthn.BeginLogin(wu)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.storeWebAuthnSession(r, webauthnLoginKey(hash), session); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, options)
}

// webauthnLoginFinish completes a passkey step-up: it verifies the assertion
// against the stored challenge, writes back the refreshed signature counter,
// consumes the pending token, and issues the session, the passkey twin of
// loginMFA. A failed assertion charges the token's attempt counter and the
// account's, and destroys the token at its cap, exactly like a wrong TOTP code.
func (s *Server) webauthnLoginFinish(w http.ResponseWriter, r *http.Request) {
	if !s.webauthnOn() {
		http.NotFound(w, r)
		return
	}
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		PendingToken string          `json:"pendingToken"`
		Credential   json.RawMessage `json:"credential"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil || body.PendingToken == "" {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	hash := auth.HashToken(body.PendingToken)
	if !s.mfaLimit().allow(hash) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	tok, err := s.Auth.MFAStore.MFATokenByHash(r.Context(), hash)
	if failedToAsk(err, auth.ErrMFATokenNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("passkey login: reading the pending token", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	u, err := s.Auth.Store.UserByID(r.Context(), tok.UserID)
	if failedToAsk(err, auth.ErrUserNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("passkey login: reading the account", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	session, err := s.loadWebAuthnSession(r, webauthnLoginKey(hash))
	if failedToAsk(err, auth.ErrWebAuthnSessionNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("passkey login: reading the challenge", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	// Charge before verifying, as in loginMFA, so an assertion the store cannot count never reaches the verifier.
	if !s.spendStepUp(w, r, u) {
		return
	}
	tokenN, err := s.chargePendingToken(r, hash)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("passkey login: charging the pending token", err))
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
	verified, err := s.verifyStepUpPasskey(r, u, *session, body.Credential)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("passkey login: reading the passkeys", err))
		return
	}
	if verified {
		_ = s.Auth.MFAStore.DeleteMFAToken(r.Context(), hash)
		_ = s.Auth.MFAStore.DeleteWebAuthnSession(r.Context(), webauthnLoginKey(hash))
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
		map[string]string{"reason": orDefault(killed, "bad_passkey")})
	writeError(w, http.StatusUnauthorized, errUnauthorized)
}

// verifyStepUpPasskey validates the assertion body against the session and, on
// success, persists the refreshed credential (signature counter + flags). It
// returns false for a malformed body or a failed verification, and an error when
// the passkeys couldn't be read.
func (s *Server) verifyStepUpPasskey(r *http.Request, u auth.User, session webauthn.SessionData, raw json.RawMessage) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	parsed, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(raw))
	if err != nil {
		return false, nil
	}
	wu, err := s.webauthnUserFor(r, u)
	if err != nil {
		return false, err
	}
	cred, err := s.Auth.WebAuthn.ValidateLogin(wu, session, parsed)
	if err != nil {
		return false, nil
	}
	data, err := json.Marshal(cred)
	if err != nil {
		return false, nil
	}
	_ = s.Auth.MFAStore.UpdateWebAuthnCredential(r.Context(), auth.WebAuthnCredential{
		CredentialID: base64.RawURLEncoding.EncodeToString(cred.ID),
		UserID:       u.ID,
		SignCount:    cred.Authenticator.SignCount,
		Data:         data,
	})
	return true, nil
}

// storeWebAuthnSession serializes and persists an in-flight ceremony's SessionData.
func (s *Server) storeWebAuthnSession(r *http.Request, key string, session *webauthn.SessionData) error {
	data, err := json.Marshal(session)
	if err != nil {
		return err
	}
	return s.Auth.MFAStore.SetWebAuthnSession(r.Context(), key, data, time.Now().Add(webauthnSessionTTL))
}

// loadWebAuthnSession fetches and deserializes a stored ceremony SessionData.
func (s *Server) loadWebAuthnSession(r *http.Request, key string) (*webauthn.SessionData, error) {
	data, err := s.Auth.MFAStore.WebAuthnSession(r.Context(), key)
	if err != nil {
		return nil, err
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(data, &session); err != nil {
		return nil, err
	}
	return &session, nil
}
