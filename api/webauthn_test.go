package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// webauthnServer builds an auth-on, MFA-on, passkey-on Server with a real Relying
// Party (localhost) backed by the in-memory stores.
func webauthnServer(t *testing.T) (*Server, *auth.MemoryStore) {
	t.Helper()
	wa, err := BuildWebAuthn("localhost", "dagweave", []string{"http://localhost"})
	if err != nil {
		t.Fatalf("BuildWebAuthn: %v", err)
	}
	as := auth.NewMemoryStore()
	s := &Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions: auth.NewSessions(as, 0),
			Store:    as,
			MFA:      true,
			MFAStore: as,
			WebAuthn: wa,
		},
	}
	return s, as
}

// insertPasskey stores a fake-but-well-formed credential so login-begin has an
// authenticator to challenge (the assertion itself still can't be forged).
func insertPasskey(t *testing.T, as *auth.MemoryStore, userID, rawID string) {
	t.Helper()
	cred := webauthn.Credential{ID: []byte(rawID), PublicKey: []byte("pk")}
	data, _ := json.Marshal(cred)
	ac, err := toAuthCredential(userID, "test key", &cred)
	if err != nil {
		t.Fatalf("toAuthCredential: %v", err)
	}
	ac.Data = data
	if err := as.AddWebAuthnCredential(context.Background(), ac); err != nil {
		t.Fatalf("AddWebAuthnCredential: %v", err)
	}
}

// TestWebAuthnAccountCapSurvivesANewToken: the passkey step-up shares the account's failed-attempt budget with TOTP, and that budget carries across pending tokens. A cap covering only the code entry would do nothing, since the attacker picks which endpoint to grind.
func TestWebAuthnAccountCapSurvivesANewToken(t *testing.T) {
	s, as := webauthnServer(t)
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	insertPasskey(t, as, u.ID, "cred-1")
	nextIP := ipPool()

	// Once per token, because a failed finish leaves the challenge in place.
	begin := func(pending string) {
		t.Helper()
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"pendingToken":%q}`, pending)
		s.webauthnLoginBegin(w, fromIP(jsonReq("/api/auth/login/mfa/webauthn/begin", body), nextIP()))
		if w.Code != http.StatusOK {
			t.Fatalf("login/begin = %d, want 200 (%s)", w.Code, w.Body)
		}
	}
	// A forged assertion never verifies, so each finish is one failed step-up.
	forge := func(pending string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"pendingToken":%q,"credential":{"id":"cred-1","response":{}}}`, pending)
		s.webauthnLoginFinish(w, fromIP(jsonReq("/api/auth/login/mfa/webauthn/finish", body), nextIP()))
		return w
	}

	tokens := 0
	for spent := 0; spent < auth.MFAAccountMaxAttempts; tokens++ {
		pending := doLoginExpectingMFAFrom(t, s, "user@test", "correct-horse", nextIP())
		begin(pending)
		for i := 0; i < auth.MFAMaxAttempts && spent < auth.MFAAccountMaxAttempts; i++ {
			if w := forge(pending); w.Code != http.StatusUnauthorized {
				t.Fatalf("forged assertion %d: status %d, want 401 (%s)", spent+1, w.Code, w.Body)
			}
			spent++
		}
	}
	if tokens < 2 {
		t.Fatalf("the budget was spent on %d token(s); it has to cross two to mean anything", tokens)
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != auth.MFAAccountMaxAttempts {
		t.Fatalf("the account counted %d passkey failures across %d tokens, want %d", n, tokens, auth.MFAAccountMaxAttempts)
	}

	pending := doLoginExpectingMFAFrom(t, s, "user@test", "correct-horse", nextIP())
	begin(pending)
	w := forge(pending)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("passkey finish on a fresh token after the account cap: status %d, want 429 (%s)", w.Code, w.Body)
	}
	if hasSessionCookie(w) {
		t.Fatal("a session was issued after the account's step-up budget was spent")
	}
}

// TestPasskeySignInRefundsOnlyItsOwnCharge: a passkey that verifies after a forged one leaves the forged one counted.
func TestPasskeySignInRefundsOnlyItsOwnCharge(t *testing.T) {
	ctx := context.Background()
	s, as := webauthnServer(t)
	seedUser(t, as, "passkey@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "passkey@test")
	enrollAndConfirm(t, s, u)
	key := newSoftKey(t, "login-cred")
	key.register(t, as, u.ID, auth.UVEvidenceRequired)
	pending := pendingTokenFor(t, s, "passkey@test")

	w := postOn(s, "/api/auth/login/mfa/webauthn/begin", fmt.Sprintf(`{"pendingToken":%q}`, pending))
	var opts struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &opts); err != nil || w.Code != http.StatusOK || opts.PublicKey.Challenge == "" {
		t.Fatalf("passkey begin: %d %s, want a challenge", w.Code, w.Body)
	}
	if w := postOn(s, "/api/auth/login/mfa/webauthn/finish", fmt.Sprintf(`{"pendingToken":%q,"credential":{}}`, pending)); w.Code != http.StatusUnauthorized {
		t.Fatalf("a forged assertion: %d %s, want 401", w.Code, w.Body)
	}
	finish := fmt.Sprintf(`{"pendingToken":%q,"credential":%s}`, pending, key.assert(t, opts.PublicKey.Challenge, u.ID, true))
	if w := postOn(s, "/api/auth/login/mfa/webauthn/finish", finish); w.Code != http.StatusOK {
		t.Fatalf("the real assertion after a forged one: %d %s, want 200", w.Code, w.Body)
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != 1 {
		t.Fatalf("the account counts %d after one forged assertion and one that verified, want 1: the passkey refunds its own charge and nothing else", n)
	}
}

// TestBuildWebAuthnAbsentConfig: no RP id or no origins is an error (the caller
// then disables passkeys and warns), while a complete config builds.
func TestBuildWebAuthnAbsentConfig(t *testing.T) {
	if _, err := BuildWebAuthn("", "dw", []string{"http://localhost"}); err == nil {
		t.Fatal("empty RP id should error")
	}
	if _, err := BuildWebAuthn("localhost", "dw", nil); err == nil {
		t.Fatal("no origins should error")
	}
	if _, err := BuildWebAuthn("localhost", "dw", []string{"   "}); err == nil {
		t.Fatal("only-blank origins should error")
	}
	if _, err := BuildWebAuthn("localhost", "dw", []string{"http://localhost"}); err != nil {
		t.Fatalf("valid config errored: %v", err)
	}
}

// TestWebAuthnDisabledWhenNoRP: with MFA on but no Relying Party configured, the
// passkey handlers no-op with a 404 even for an authed user.
func TestWebAuthnDisabledWhenNoRP(t *testing.T) {
	s, as := mfaServer() // MFA on, but Auth.WebAuthn is nil
	seedUser(t, as, "user@test", "pw")
	u, _ := as.UserByEmail(context.Background(), "user@test")

	w := httptest.NewRecorder()
	s.webauthnRegisterBegin(w, reqAsUser(http.MethodPost, "", u))
	if w.Code != http.StatusNotFound {
		t.Fatalf("register/begin with no RP = %d, want 404", w.Code)
	}
}

// TestWebAuthnRegisterBegin: an authed user gets valid creation options and a
// server-side challenge is stashed under the registration key.
func TestWebAuthnRegisterBegin(t *testing.T) {
	s, as := webauthnServer(t)
	seedUser(t, as, "user@test", "pw")
	u, _ := as.UserByEmail(context.Background(), "user@test")

	w := httptest.NewRecorder()
	s.webauthnRegisterBegin(w, reqAsUser(http.MethodPost, "", u))
	if w.Code != http.StatusOK {
		t.Fatalf("register/begin = %d, want 200 (%s)", w.Code, w.Body)
	}
	var opts struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			User      struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &opts); err != nil {
		t.Fatalf("decode options: %v", err)
	}
	if opts.PublicKey.Challenge == "" || opts.PublicKey.User.ID == "" {
		t.Fatalf("options missing challenge/user: %s", w.Body)
	}
	// The ceremony challenge must be stored server-side for the finish step.
	if _, err := as.WebAuthnSession(context.Background(), "reg:"+u.ID); err != nil {
		t.Fatalf("registration session not stored: %v", err)
	}
}

// TestWebAuthnRegisterFinishValidation: finish with no in-flight challenge, or a malformed credential, is a clean 400, never a panic or a stored credential.
func TestWebAuthnRegisterFinishValidation(t *testing.T) {
	s, as := webauthnServer(t)
	seedUser(t, as, "user@test", "pw")
	u, _ := as.UserByEmail(context.Background(), "user@test")

	// No begin ran → no session → 400.
	w := httptest.NewRecorder()
	s.webauthnRegisterFinish(w, reqAsUser(http.MethodPost, `{"name":"k","credential":{"id":"x"}}`, u))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("finish with no session = %d, want 400 (%s)", w.Code, w.Body)
	}

	// Missing credential field → 400.
	w2 := httptest.NewRecorder()
	s.webauthnRegisterFinish(w2, reqAsUser(http.MethodPost, `{"name":"k"}`, u))
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("finish with no credential = %d, want 400", w2.Code)
	}

	// A stored challenge but a garbage credential body → 400, and still no factor.
	beginW := httptest.NewRecorder()
	s.webauthnRegisterBegin(beginW, reqAsUser(http.MethodPost, "", u))
	w3 := httptest.NewRecorder()
	s.webauthnRegisterFinish(w3, reqAsUser(http.MethodPost, `{"name":"k","credential":{"id":"not-real"}}`, u))
	if w3.Code != http.StatusBadRequest {
		t.Fatalf("finish with garbage credential = %d, want 400 (%s)", w3.Code, w3.Body)
	}
	if got, _ := as.WebAuthnCredentialsByUser(context.Background(), u.ID); len(got) != 0 {
		t.Fatalf("a credential was stored despite a failed finish: %v", got)
	}
}

// TestWebAuthnLoginBegin: the step-up begin resolves the pending token to the
// user and challenges their passkeys; a user with none gets a 400.
func TestWebAuthnLoginBegin(t *testing.T) {
	s, as := webauthnServer(t)
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	// Register a passkey directly so the account has a factor and login is gated.
	insertPasskey(t, as, u.ID, "cred-1")

	pending := doLoginExpectingMFA(t, s, "user@test", "correct-horse")

	// With a passkey present, begin returns assertion options + stores a challenge.
	w := httptest.NewRecorder()
	s.webauthnLoginBegin(w, jsonReq("/api/auth/login/mfa/webauthn/begin", fmt.Sprintf(`{"pendingToken":%q}`, pending)))
	if w.Code != http.StatusOK {
		t.Fatalf("login/begin = %d, want 200 (%s)", w.Code, w.Body)
	}
	hash := auth.HashToken(pending)
	if _, err := as.WebAuthnSession(context.Background(), "login:"+hash); err != nil {
		t.Fatalf("login challenge not stored: %v", err)
	}

	// An unknown pending token is a 401.
	wBad := httptest.NewRecorder()
	s.webauthnLoginBegin(wBad, jsonReq("/api/auth/login/mfa/webauthn/begin", `{"pendingToken":"nope"}`))
	if wBad.Code != http.StatusUnauthorized {
		t.Fatalf("login/begin with bad token = %d, want 401", wBad.Code)
	}
}

// TestWebAuthnLoginBeginNoPasskey: a step-up begin for an account with only TOTP (no passkey) is a 400; the client should fall back to the code entry.
func TestWebAuthnLoginBeginNoPasskey(t *testing.T) {
	s, as := webauthnServer(t)
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	enrollAndConfirm(t, s, u) // TOTP only

	pending := doLoginExpectingMFA(t, s, "user@test", "correct-horse")
	w := httptest.NewRecorder()
	s.webauthnLoginBegin(w, jsonReq("/api/auth/login/mfa/webauthn/begin", fmt.Sprintf(`{"pendingToken":%q}`, pending)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("login/begin with no passkey = %d, want 400 (%s)", w.Code, w.Body)
	}
}

// TestWebAuthnLoginFinishBadAssertion: a malformed/forged assertion never issues
// a session, charges the pending token's attempt counter, and is a 401.
func TestWebAuthnLoginFinishBadAssertion(t *testing.T) {
	s, as := webauthnServer(t)
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	insertPasskey(t, as, u.ID, "cred-1")

	pending := doLoginExpectingMFA(t, s, "user@test", "correct-horse")
	// Establish the challenge.
	beginW := httptest.NewRecorder()
	s.webauthnLoginBegin(beginW, jsonReq("/api/auth/login/mfa/webauthn/begin", fmt.Sprintf(`{"pendingToken":%q}`, pending)))
	if beginW.Code != http.StatusOK {
		t.Fatalf("login/begin = %d, want 200 (%s)", beginW.Code, beginW.Body)
	}

	// A garbage assertion cannot be verified → 401, no session.
	w := httptest.NewRecorder()
	body := fmt.Sprintf(`{"pendingToken":%q,"credential":{"id":"cred-1","response":{}}}`, pending)
	s.webauthnLoginFinish(w, jsonReq("/api/auth/login/mfa/webauthn/finish", body))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("login/finish with bad assertion = %d, want 401 (%s)", w.Code, w.Body)
	}
	if hasSessionCookie(w) {
		t.Fatal("a session was issued for an unverified passkey assertion")
	}
	// The failed attempt was charged against the pending token.
	if n, _ := as.IncMFATokenAttempts(context.Background(), auth.HashToken(pending)); n < 2 {
		t.Fatalf("attempt counter = %d, want ≥2 (finish charged one, this charged one)", n)
	}
}

// ceremonyOptions is the part of a begin response these tests read.
type ceremonyOptions struct {
	PublicKey struct {
		Challenge  string         `json:"challenge"`
		Extensions map[string]any `json:"extensions"`
	} `json:"publicKey"`
}

// unrequestedOptions decodes a begin response and fails if it asked the client for any extension.
func unrequestedOptions(t *testing.T, w *httptest.ResponseRecorder) ceremonyOptions {
	t.Helper()
	var opts ceremonyOptions
	if err := json.Unmarshal(w.Body.Bytes(), &opts); err != nil {
		t.Fatalf("decode options: %v (%s)", err, w.Body)
	}
	if len(opts.PublicKey.Extensions) != 0 {
		t.Fatalf("begin requested extensions %v, so the output this test sends is not unrequested", opts.PublicKey.Extensions)
	}
	return opts
}

// withClientExtensionResults sets the clientExtensionResults member of a credential the browser would post.
func withClientExtensionResults(t *testing.T, credential, outputs string) string {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(credential), &fields); err != nil {
		t.Fatalf("decode credential: %v", err)
	}
	fields["clientExtensionResults"] = json.RawMessage(outputs)
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("encode credential: %v", err)
	}
	return string(out)
}

// TestPasskeyRegistrationIgnoresAnUnrequestedExtensionOutput: a client that volunteers credProps still registers.
func TestPasskeyRegistrationIgnoresAnUnrequestedExtensionOutput(t *testing.T) {
	s, as := webauthnServer(t)
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	_ = as.SetEmailVerified(ctx, u.ID)
	c := issueCookie(t, s, as, "user@test")

	w := do(t, s, http.MethodPost, "/api/auth/mfa/webauthn/register/begin", `{}`, c)
	if w.Code != http.StatusOK {
		t.Fatalf("register/begin: status %d, want 200 (%s)", w.Code, w.Body)
	}
	opts := unrequestedOptions(t, w)
	key := newSoftKey(t, "unrequested-reg-cred")
	credential := withClientExtensionResults(t, key.attest(t, opts.PublicKey.Challenge, true), `{"credProps":{"rk":true}}`)
	finish := do(t, s, http.MethodPost, "/api/auth/mfa/webauthn/register/finish",
		fmt.Sprintf(`{"name":"soft key","credential":%s}`, credential), c)
	if finish.Code != http.StatusOK {
		t.Fatalf("register/finish carrying an unrequested credProps output: status %d, want 200 (%s)", finish.Code, finish.Body)
	}
	if got, _ := as.WebAuthnCredentialsByUser(ctx, u.ID); len(got) != 1 {
		t.Fatalf("the account holds %d passkeys after the registration, want 1", len(got))
	}
}

// TestPasskeyLoginIgnoresAnUnrequestedExtensionOutput: an assertion that volunteers appid still signs in.
func TestPasskeyLoginIgnoresAnUnrequestedExtensionOutput(t *testing.T) {
	s, as := webauthnServer(t)
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	key := newSoftKey(t, "unrequested-login-cred")
	key.register(t, as, u.ID, auth.UVEvidenceRequired)

	pending := doLoginExpectingMFA(t, s, "user@test", "correct-horse")
	w := do(t, s, http.MethodPost, "/api/auth/login/mfa/webauthn/begin", fmt.Sprintf(`{"pendingToken":%q}`, pending), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("login/begin: status %d, want 200 (%s)", w.Code, w.Body)
	}
	opts := unrequestedOptions(t, w)
	credential := withClientExtensionResults(t, key.assert(t, opts.PublicKey.Challenge, u.ID, true), `{"appid":false}`)
	finish := do(t, s, http.MethodPost, "/api/auth/login/mfa/webauthn/finish",
		fmt.Sprintf(`{"pendingToken":%q,"credential":%s}`, pending, credential), nil)
	if finish.Code != http.StatusOK {
		t.Fatalf("login/finish carrying an unrequested appid output: status %d, want 200 (%s)", finish.Code, finish.Body)
	}
	if sessionCookieFrom(finish) == nil {
		t.Fatal("the verified assertion minted no session cookie")
	}
}
