// Registration is where user verification stops being the authenticator's choice, and the impersonation step-up is the route that has to know which it got. Both halves are here: the ceremony refuses a key that only got a tap, and the record it writes outlives an ordinary login that verified nobody. The software authenticator from impersonate_passkey_test.go grows an attestation, because a fixture that stored the credential itself would be asserting the very thing under test.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/dagweave/dagweave/auth"
)

// attest returns what a browser posts back from navigator.credentials.create(): a
// "none" attestation over authenticator data that carries this key as the new
// credential. uv sets the user-verified bit.
func (k *softKey) attest(t *testing.T, challenge string, uv bool) string {
	t.Helper()
	rpHash := sha256.Sum256([]byte(testRPID))
	flags := byte(0x41) // user present, attested credential data
	if uv {
		flags |= 0x04
	}
	authData := append([]byte{}, rpHash[:]...)
	authData = append(authData, flags)
	authData = binary.BigEndian.AppendUint32(authData, 0)
	authData = append(authData, make([]byte, 16)...) // an AAGUID of zeroes
	authData = binary.BigEndian.AppendUint16(authData, uint16(len(k.id)))
	authData = append(authData, k.id...)
	authData = append(authData, coseEC2(&k.priv.PublicKey)...)

	object, err := webauthncbor.Marshal(map[string]any{
		"fmt":      "none",
		"attStmt":  map[string]any{},
		"authData": authData,
	})
	if err != nil {
		t.Fatalf("encode attestation object: %v", err)
	}
	clientData := fmt.Sprintf(`{"type":"webauthn.create","challenge":%q,"origin":%q,"crossOrigin":false}`,
		challenge, testOrigin)

	b64 := base64.RawURLEncoding.EncodeToString
	return fmt.Sprintf(`{"id":%q,"rawId":%q,"type":"public-key","response":{"clientDataJSON":%q,`+
		`"attestationObject":%q}}`,
		b64(k.id), b64(k.id), b64([]byte(clientData)), b64(object))
}

// registerCeremony runs the real begin/finish pair on cookie c and returns the finish.
// The options are checked on the way past, since a finish that stores a credential
// says nothing about what the browser was asked for.
func registerCeremony(t *testing.T, s *Server, c *http.Cookie, k *softKey, uv bool) *httptest.ResponseRecorder {
	t.Helper()
	w := do(t, s, http.MethodPost, "/api/auth/mfa/webauthn/register/begin", `{}`, c)
	if w.Code != http.StatusOK {
		t.Fatalf("register/begin: status %d, want 200 (%s)", w.Code, w.Body)
	}
	var opts struct {
		PublicKey struct {
			Challenge              string `json:"challenge"`
			AuthenticatorSelection struct {
				UserVerification string `json:"userVerification"`
			} `json:"authenticatorSelection"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &opts); err != nil {
		t.Fatalf("decode creation options: %v (%s)", err, w.Body)
	}
	if got := opts.PublicKey.AuthenticatorSelection.UserVerification; got != "required" {
		t.Fatalf("register/begin asked the authenticator for userVerification %q, want \"required\": with the "+
			"member absent the browser reads it as preferred, and what the stored credential then records is "+
			"whatever the authenticator felt like doing", got)
	}
	body := fmt.Sprintf(`{"name":"soft key","credential":%s}`, k.attest(t, opts.PublicKey.Challenge, uv))
	return do(t, s, http.MethodPost, "/api/auth/mfa/webauthn/register/finish", body, c)
}

// TestPasskeyRegistrationRequiresUserVerification: the ceremony asks for a PIN or a
// biometric and refuses the credential without one, so the record shows
// the server required it.
func TestPasskeyRegistrationRequiresUserVerification(t *testing.T) {
	s, as := webauthnServer(t)
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	_ = as.SetEmailVerified(ctx, u.ID)
	c := issueCookie(t, s, as, "user@test")

	tapOnly := newSoftKey(t, "reg-tap-cred")
	w := registerCeremony(t, s, c, tapOnly, false)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("registering an authenticator that only got a tap: status %d, want 400 (%s): the account would "+
			"otherwise hold a passkey nobody can tell apart from one that verifies its holder", w.Code, w.Body)
	}
	if got, _ := as.WebAuthnCredentialsByUser(ctx, u.ID); len(got) != 0 {
		t.Fatalf("the refused registration stored %d credential(s), want none", len(got))
	}

	// One bit's difference: the same ceremony, the same key, the holder verified.
	verified := newSoftKey(t, "reg-uv-cred")
	ok := registerCeremony(t, s, c, verified, true)
	if ok.Code != http.StatusOK {
		t.Fatalf("registering a passkey that verified its holder: status %d, want 200 (%s): the refusal above "+
			"proves nothing unless this leg passes", ok.Code, ok.Body)
	}
	stored, _ := as.WebAuthnCredentialsByUser(ctx, u.ID)
	if len(stored) != 1 {
		t.Fatalf("the account holds %d passkeys after one good registration, want 1", len(stored))
	}
	if stored[0].UVEvidence != auth.UVEvidenceRequired {
		t.Fatalf("the stored passkey carries evidence %q, want %q: the step-up next door has to read a claim the "+
			"server enforced, and %q is the value that says it did",
			stored[0].UVEvidence, auth.UVEvidenceRequired, auth.UVEvidenceRequired)
	}
}

// TestStepUpTakesAPasskeyThatPredatesTheRequirement: an older record says user verification happened under a ceremony that never asked for it, a weaker claim than registration makes now, and the step-up takes it anyway. Dropping observed from stepUpEvidence turns this 200 into a 403 that tells an admin holding a working authenticator they have none, and buys nothing: the gate is the UV-required assertion below, not the filter above it.
func TestStepUpTakesAPasskeyThatPredatesTheRequirement(t *testing.T) {
	s, as, _, _, _ := passkeyImpServer(t)
	ctx := context.Background()
	target, _ := as.UserByEmail(ctx, "target@test")

	s.Auth.AdminEmails["legacy@test"] = true
	seedUser(t, as, "legacy@test", "correct-horse")
	legacy, _ := as.UserByEmail(ctx, "legacy@test")
	_ = as.SetEmailVerified(ctx, legacy.ID)
	old := newSoftKey(t, "legacy-cred")
	old.register(t, as, legacy.ID, auth.UVEvidenceObserved)

	c := issueCookie(t, s, as, "legacy@test")
	ok := finishWith(t, s, c, target.ID, old.assert(t, beginChallenge(t, s, c), legacy.ID, true))
	if ok.Code != http.StatusOK {
		t.Fatalf("a passkey registered before the requirement: status %d, want 200 (%s): every superadmin using "+
			"this route today holds one, and re-registering is the only way back in", ok.Code, ok.Body)
	}
	if sessionCookieFrom(ok) == nil {
		t.Fatal("the verified assertion minted no impersonation session cookie")
	}
}

// TestImpersonationStepUpOutlivesAnOrdinaryPasskeyLogin: the step-up reads what the registration required, not what the last ceremony did. A successful assertion rewrites the serialized credential, flags and all, and the login ceremony asks for no verification, so an admin who logs in with a tap must not lose a route their authenticator can still pass.
func TestImpersonationStepUpOutlivesAnOrdinaryPasskeyLogin(t *testing.T) {
	s, as, _, _, _ := passkeyImpServer(t)
	ctx := context.Background()
	target, _ := as.UserByEmail(ctx, "target@test")

	s.Auth.AdminEmails["uvadmin@test"] = true
	seedUser(t, as, "uvadmin@test", "correct-horse")
	admin, _ := as.UserByEmail(ctx, "uvadmin@test")
	_ = as.SetEmailVerified(ctx, admin.ID)
	key := newSoftKey(t, "login-drift-cred")
	if w := registerCeremony(t, s, issueCookie(t, s, as, "uvadmin@test"), key, true); w.Code != http.StatusOK {
		t.Fatalf("registering the admin's passkey: status %d, want 200 (%s)", w.Code, w.Body)
	}

	// The premise: the step-up takes this passkey before anything else touches it.
	_ = beginChallenge(t, s, issueCookie(t, s, as, "uvadmin@test"))

	// An ordinary login, where the ceremony demands nothing and the key verifies nobody.
	pending := doLoginExpectingMFA(t, s, "uvadmin@test", "correct-horse")
	lw := do(t, s, http.MethodPost, "/api/auth/login/mfa/webauthn/begin",
		fmt.Sprintf(`{"pendingToken":%q}`, pending), nil)
	if lw.Code != http.StatusOK {
		t.Fatalf("login/begin: status %d, want 200 (%s)", lw.Code, lw.Body)
	}
	var opts struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(lw.Body.Bytes(), &opts); err != nil {
		t.Fatalf("decode assertion options: %v (%s)", err, lw.Body)
	}
	finish := fmt.Sprintf(`{"pendingToken":%q,"credential":%s}`,
		pending, key.assert(t, opts.PublicKey.Challenge, admin.ID, false))
	if lf := do(t, s, http.MethodPost, "/api/auth/login/mfa/webauthn/finish", finish, nil); lf.Code != http.StatusOK {
		t.Fatalf("login/finish with the user-verified bit clear: status %d, want 200 (%s): the login ceremony "+
			"asks for no verification, and this test is about what that login costs the admin afterwards",
			lf.Code, lf.Body)
	}

	stored, _ := as.WebAuthnCredentialsByUser(ctx, admin.ID)
	if len(stored) != 1 {
		t.Fatalf("the admin holds %d passkeys, want 1", len(stored))
	}
	if stored[0].UVEvidence != auth.UVEvidenceRequired {
		t.Fatalf("the login rewrote the registration's evidence to %q: an assertion is allowed to move the "+
			"signature counter and nothing else", stored[0].UVEvidence)
	}

	// go-webauthn 0.18 keeps userVerified once set, but a row written by an older version after a tap-only login has it clear.
	var record webauthn.Credential
	if err := json.Unmarshal(stored[0].Data, &record); err != nil {
		t.Fatalf("decode the stored credential: %v", err)
	}
	record.Flags.UserVerified = false
	drifted, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("encode the drifted credential: %v", err)
	}
	stored[0].Data = drifted
	if err := as.UpdateWebAuthnCredential(ctx, stored[0]); err != nil {
		t.Fatalf("store the drifted credential: %v", err)
	}

	// The premise for the leg below: the stored row really does have the flag clear.
	stored, _ = as.WebAuthnCredentialsByUser(ctx, admin.ID)
	var reread webauthn.Credential
	if err := json.Unmarshal(stored[0].Data, &reread); err != nil {
		t.Fatalf("decode the stored credential again: %v", err)
	}
	if reread.Flags.UserVerified {
		t.Fatal("the stored credential still has userVerified set, so the drift this test is about is not in place " +
			"and the leg below would pass either way")
	}

	// The route is still open, because it reads the registration and not the last tap.
	c := issueCookie(t, s, as, "uvadmin@test")
	ok := finishWith(t, s, c, target.ID, key.assert(t, beginChallenge(t, s, c), admin.ID, true))
	if ok.Code != http.StatusOK {
		t.Fatalf("the step-up after that login: status %d, want 200 (%s): one tap-only login must not close a "+
			"route the admin's authenticator can pass, with re-registering the only way back in", ok.Code, ok.Body)
	}
	if sessionCookieFrom(ok) == nil {
		t.Fatal("the verified assertion minted no impersonation session cookie")
	}
}
