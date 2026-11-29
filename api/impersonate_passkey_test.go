// A refusal here only means something if the same request would otherwise be handed
// a session, so these tests carry a software authenticator instead of a forged blob.
// Every leg is one bit, one challenge or one session away from the one that gets 200.
package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// The RP the test server is built for; the assertion's origin has to be one of these.
const (
	testRPID   = "localhost"
	testOrigin = "http://localhost"
)

// softKey is a software authenticator. It holds a P-256 key and signs assertions the
// way a real one does, so the user-verified bit is something the response carries
// rather than something the fixture claims.
type softKey struct {
	priv  *ecdsa.PrivateKey
	id    []byte
	count uint32
}

func newSoftKey(t *testing.T, id string) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate authenticator key: %v", err)
	}
	return &softKey{priv: priv, id: []byte(id)}
}

// coseEC2 encodes a P-256 public key as the COSE_Key a credential record stores: a
// five-entry map of kty=EC2, alg=ES256, crv=P-256 and the two 32-byte coordinates.
func coseEC2(pub *ecdsa.PublicKey) []byte {
	out := []byte{
		0xa5,
		0x01, 0x02,
		0x03, 0x26,
		0x20, 0x01,
		0x21, 0x58, 0x20,
	}
	out = append(out, pub.X.FillBytes(make([]byte, 32))...)
	out = append(out, 0x22, 0x58, 0x20)
	return append(out, pub.Y.FillBytes(make([]byte, 32))...)
}

// register stores this key as a registered passkey. evidence is what the record says
// about verifying the holder, which is what the begin step reads to decide whether the
// account holds a factor that can pass: required for a passkey registered under the
// demand, observed for one that predates it, empty for an authenticator that has never
// verified anybody.
func (k *softKey) register(t *testing.T, as *auth.MemoryStore, userID, evidence string) {
	t.Helper()
	cred := webauthn.Credential{
		ID:              k.id,
		PublicKey:       coseEC2(&k.priv.PublicKey),
		AttestationType: "none",
		Flags:           webauthn.CredentialFlags{UserPresent: true, UserVerified: evidence != ""},
	}
	ac, err := toAuthCredential(userID, "soft key", &cred)
	if err != nil {
		t.Fatalf("toAuthCredential: %v", err)
	}
	ac.UVEvidence = evidence
	if err := as.AddWebAuthnCredential(context.Background(), ac); err != nil {
		t.Fatalf("AddWebAuthnCredential: %v", err)
	}
}

// assert signs an assertion over the server's challenge and returns the JSON a
// browser would post. uv sets the user-verified bit in the authenticator data.
func (k *softKey) assert(t *testing.T, challenge, userID string, uv bool) string {
	t.Helper()
	k.count++
	rpHash := sha256.Sum256([]byte(testRPID))
	flags := byte(0x01)
	if uv {
		flags |= 0x04
	}
	authData := append([]byte{}, rpHash[:]...)
	authData = append(authData, flags)
	authData = binary.BigEndian.AppendUint32(authData, k.count)

	clientData := fmt.Sprintf(`{"type":"webauthn.get","challenge":%q,"origin":%q,"crossOrigin":false}`,
		challenge, testOrigin)
	clientHash := sha256.Sum256([]byte(clientData))
	digest := sha256.Sum256(append(append([]byte{}, authData...), clientHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	if err != nil {
		t.Fatalf("sign assertion: %v", err)
	}

	b64 := base64.RawURLEncoding.EncodeToString
	return fmt.Sprintf(`{"id":%q,"rawId":%q,"type":"public-key","response":{"clientDataJSON":%q,`+
		`"authenticatorData":%q,"signature":%q,"userHandle":%q}}`,
		b64(k.id), b64(k.id), b64([]byte(clientData)), b64(authData), b64(sig), b64([]byte(userID)))
}

// passkeyImpServer is impServer with a Relying Party wired, a passkey-only superadmin
// holding one authenticator that verifies its holder, and a lockout mailer to watch.
func passkeyImpServer(t *testing.T) (*Server, *auth.MemoryStore, store.AuditStore, *softKey, *lockoutMailer) {
	t.Helper()
	s, as, aud, _ := impServer(t)
	wa, err := BuildWebAuthn(testRPID, "dagweave", []string{testOrigin})
	if err != nil {
		t.Fatalf("BuildWebAuthn: %v", err)
	}
	s.Auth.WebAuthn = wa
	mail := &lockoutMailer{}
	s.Auth.Mailer = mail

	s.Auth.AdminEmails["passkey@test"] = true
	seedUser(t, as, "passkey@test", "correct-horse")
	pk, _ := as.UserByEmail(context.Background(), "passkey@test")
	_ = as.SetEmailVerified(context.Background(), pk.ID)
	key := newSoftKey(t, "imp-uv-cred")
	key.register(t, as, pk.ID, auth.UVEvidenceRequired)
	return s, as, aud, key, mail
}

// beginChallenge runs the begin step on cookie c and returns the challenge it minted.
func beginChallenge(t *testing.T, s *Server, c *http.Cookie) string {
	t.Helper()
	w := do(t, s, http.MethodPost, "/api/admin/impersonate/passkey/begin", `{}`, c)
	if w.Code != http.StatusOK {
		t.Fatalf("passkey step-up begin: status %d, want 200 (%s)", w.Code, w.Body)
	}
	var opts struct {
		PublicKey struct {
			Challenge        string `json:"challenge"`
			UserVerification string `json:"userVerification"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &opts); err != nil {
		t.Fatalf("decode assertion options: %v (%s)", err, w.Body)
	}
	if opts.PublicKey.Challenge == "" {
		t.Fatalf("begin returned no challenge (%s)", w.Body)
	}
	if opts.PublicKey.UserVerification != "required" {
		t.Fatalf("begin asked the authenticator for userVerification %q, want \"required\": preferred is a bit the "+
			"authenticator may drop, and a passkey on the admin's own laptop then proves only that somebody clicked "+
			"on the machine the session cookie is already sitting on", opts.PublicKey.UserVerification)
	}
	return opts.PublicKey.Challenge
}

// finishWith posts an assertion for target on cookie c.
func finishWith(t *testing.T, s *Server, c *http.Cookie, targetID, assertion string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"targetUserId":%q,"credential":%s}`, targetID, assertion)
	return do(t, s, http.MethodPost, "/api/admin/impersonate/passkey/finish", body, c)
}

// TestImpersonatePasskeyStepUp: a superadmin whose only factor is a passkey can
// impersonate, and the assertion has to carry a PIN or a biometric, be the one this
// session asked for, and be spent only once. The first leg returns 200.
func TestImpersonatePasskeyStepUp(t *testing.T) {
	s, as, aud, key, mail := passkeyImpServer(t)
	ctx := context.Background()
	pk, _ := as.UserByEmail(ctx, "passkey@test")
	target, _ := as.UserByEmail(ctx, "target@test")

	// The premise: this admin holds no authenticator app, so the code route is shut.
	if _, err := as.TOTPSecret(ctx, pk.ID); err == nil {
		t.Fatal("the passkey admin has a confirmed TOTP secret, so this fixture is not the account the change " +
			"is about and every leg below could be passing through the code route instead")
	}
	if w := do(t, s, http.MethodPost, "/api/admin/impersonate",
		fmt.Sprintf(`{"targetUserId":%q,"mfaCode":"000000"}`, target.ID),
		issueCookie(t, s, as, "passkey@test")); refusalText(w) != errImpersonateNeedsTOTP.Error() {
		t.Fatalf("the code route answered this admin %q, want %q: the passkey route is the only door they have",
			refusalText(w), errImpersonateNeedsTOTP.Error())
	}

	// A verified assertion is handed the session.
	admin := issueCookie(t, s, as, "passkey@test")
	challenge := beginChallenge(t, s, admin)
	verified := key.assert(t, challenge, pk.ID, true)
	w := finishWith(t, s, admin, target.ID, verified)
	if w.Code != http.StatusOK {
		t.Fatalf("a passkey admin's user-verified assertion: status %d, want 200 (%s): every refusal below "+
			"proves nothing unless this leg passes", w.Code, w.Body)
	}
	if sessionCookieFrom(w) == nil {
		t.Fatal("the verified assertion minted no impersonation session cookie")
	}
	var got map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got["email"] != "target@test" {
		t.Fatalf("the start returned %v, want the target: the step-up passed but the handover did not", got["email"])
	}
	if n, _ := as.FailedStepUps(ctx, pk.ID, auth.MFAAccountWindow); n != 0 {
		t.Fatalf("a passing step-up left %d failures on the account, want 0", n)
	}

	// The same assertion again buys nothing, because the challenge was consumed.
	replay := finishWith(t, s, admin, target.ID, verified)
	if replay.Code == http.StatusOK || sessionCookieFrom(replay) != nil {
		t.Fatalf("posting the same assertion a second time: status %d (%s): a signed assertion the server has "+
			"already spent must not mint a second impersonation, or one prompt on the admin's laptop is worth as "+
			"many sessions as anybody cares to ask for", replay.Code, replay.Body)
	}
	if got := refusalText(replay); got != errWebAuthnNoSession.Error() {
		t.Fatalf("the replay was refused with %q, want %q", got, errWebAuthnNoSession.Error())
	}

	// One bit's difference: the same key, a live challenge, no user verification.
	admin2 := issueCookie(t, s, as, "passkey@test")
	challenge2 := beginChallenge(t, s, admin2)
	unverified := finishWith(t, s, admin2, target.ID, key.assert(t, challenge2, pk.ID, false))
	if unverified.Code != http.StatusForbidden || refusalText(unverified) != errImpersonateBadPasskey.Error() {
		t.Fatalf("an assertion from the same passkey with the user-verified bit clear: status %d, %q (%s), want "+
			"403 and %q: user presence is a tap, and a tap is all a walk-up attacker at the admin's unlocked "+
			"browser has to do", unverified.Code, refusalText(unverified), unverified.Body, errImpersonateBadPasskey.Error())
	}
	if sessionCookieFrom(unverified) != nil {
		t.Fatal("an impersonation session was minted for an assertion that verified nobody")
	}
	if n, _ := as.FailedStepUps(ctx, pk.ID, auth.MFAAccountWindow); n != 1 {
		t.Fatalf("the account counted %d failures after one unverified assertion, want 1: a passkey failure here "+
			"has to cost what a wrong code costs, or the route the budget was added for has a way round it", n)
	}

	// Two of the admin's sessions, each with a ceremony in flight.
	sessA := issueCookie(t, s, as, "passkey@test")
	sessB := issueCookie(t, s, as, "passkey@test")
	challengeA := beginChallenge(t, s, sessA)
	_ = beginChallenge(t, s, sessB)
	crossed := finishWith(t, s, sessB, target.ID, key.assert(t, challengeA, pk.ID, true))
	if crossed.Code == http.StatusOK || sessionCookieFrom(crossed) != nil {
		t.Fatalf("session A's assertion posted to session B, both holding live challenges: status %d (%s): the "+
			"ceremony is keyed on the session, and an assertion lifted off one has to be worthless on another",
			crossed.Code, crossed.Body)
	}
	if ok := finishWith(t, s, sessA, target.ID, key.assert(t, challengeA, pk.ID, true)); ok.Code != http.StatusOK {
		t.Fatalf("session A's own assertion after session B began one of its own: status %d, want 200 (%s): one "+
			"key per account rather than per session means the admin's second tab quietly cancels the first, and "+
			"the refusal above stops being about the session at all", ok.Code, ok.Body)
	}

	// The trail says what happened, and nobody was mailed about an attack.
	ev, err := aud.ListAudit(store.AuditFilter{OwnerID: pk.ID})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(ev) == 0 {
		t.Fatal("no audit rows for the refused passkey step-ups")
	}
	var details map[string]any
	_ = json.Unmarshal(ev[0].Details, &details)
	if ev[0].Action != auditActionImpersonateStart || details["reason"] != "bad_passkey" {
		t.Fatalf("the newest row on the admin's own trail is %s reason %v, want %s reason bad_passkey",
			ev[0].Action, details["reason"], auditActionImpersonateStart)
	}
	if got := mail.notices(); len(got) != 0 {
		t.Fatalf("lockout notices = %+v, want none: one fumbled assertion is not an account under attack", got)
	}

	// The cap is asked before the assertion is checked, so a good one loses too.
	for n, _ := as.FailedStepUps(ctx, pk.ID, auth.MFAAccountWindow); n < auth.MFAAccountMaxAttempts; n++ {
		if _, err := as.RecordFailedStepUp(ctx, pk.ID, auth.MFAAccountWindow); err != nil {
			t.Fatalf("RecordFailedStepUp: %v", err)
		}
	}
	capped := issueCookie(t, s, as, "passkey@test")
	challengeC := beginChallenge(t, s, capped)
	atCap := finishWith(t, s, capped, target.ID, key.assert(t, challengeC, pk.ID, true))
	if atCap.Code != http.StatusTooManyRequests || sessionCookieFrom(atCap) != nil {
		t.Fatalf("a user-verified assertion once the account is at the cap: status %d, want 429 (%s): a budget "+
			"that still honours the winning proof is not a budget, and this route hands out somebody else's session",
			atCap.Code, atCap.Body)
	}

	// Time is the way out, and the same request goes through once the count decays.
	if err := as.ClearFailedStepUps(ctx, pk.ID); err != nil {
		t.Fatalf("ClearFailedStepUps: %v", err)
	}
	after := issueCookie(t, s, as, "passkey@test")
	if ok := finishWith(t, s, after, target.ID, key.assert(t, beginChallenge(t, s, after), pk.ID, true)); ok.Code != http.StatusOK {
		t.Fatalf("the identical request once the count is cleared: status %d, want 200 (%s): the 429 above has to "+
			"be the budget and nothing else about the request", ok.Code, ok.Body)
	}
}

// TestImpersonatePasskeyRefusesAnAuthenticatorThatCannotVerify: an admin whose only
// passkey never verified its holder is told so before anything is charged. Otherwise
// the user-verification requirement would be a step-up they cannot pass, charged
// against the budget that gates the one factor they hold.
func TestImpersonatePasskeyRefusesAnAuthenticatorThatCannotVerify(t *testing.T) {
	s, as, aud, _, mail := passkeyImpServer(t)
	ctx := context.Background()
	target, _ := as.UserByEmail(ctx, "target@test")

	s.Auth.AdminEmails["nouv@test"] = true
	seedUser(t, as, "nouv@test", "correct-horse")
	nouv, _ := as.UserByEmail(ctx, "nouv@test")
	_ = as.SetEmailVerified(ctx, nouv.ID)
	tapOnly := newSoftKey(t, "imp-tap-cred")
	tapOnly.register(t, as, nouv.ID, "")
	nouv, _ = as.UserByEmail(ctx, "nouv@test")
	if !nouv.MFAEnabled {
		t.Fatal("registering the passkey left mfa_enabled false, so this fixture stops at a gate above the arm " +
			"under test and proves nothing about it")
	}

	// Two past the cap, so a route that charged them would have locked the account.
	for i := 0; i < auth.MFAAccountMaxAttempts+2; i++ {
		w := do(t, s, http.MethodPost, "/api/admin/impersonate/passkey/begin", `{}`,
			issueCookie(t, s, as, "nouv@test"))
		if w.Code != http.StatusForbidden {
			t.Fatalf("begin %d for an admin whose passkey cannot verify them: status %d, want 403 (%s)",
				i+1, w.Code, w.Body)
		}
		if got := refusalText(w); got != errImpersonateNeedsUVPasskey.Error() {
			t.Fatalf("begin %d refused with %q, want %q: telling this admin their passkey failed sends them back "+
				"to an authenticator that was never going to satisfy the challenge",
				i+1, got, errImpersonateNeedsUVPasskey.Error())
		}
	}
	if n, _ := as.FailedStepUps(ctx, nouv.ID, auth.MFAAccountWindow); n != 0 {
		t.Fatalf("the account counted %d failures over %d refused begins, want 0: not one of them could have "+
			"succeeded, and that counter is the same one gating this admin's passkey login",
			n, auth.MFAAccountMaxAttempts+2)
	}
	if got := mail.notices(); len(got) != 0 {
		t.Fatalf("lockout notices = %+v, want none: nothing was guessed at, so a mail naming an attack names one "+
			"that did not happen", got)
	}
	ev, err := aud.ListAudit(store.AuditFilter{OwnerID: nouv.ID})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(ev) != auth.MFAAccountMaxAttempts+2 {
		t.Fatalf("the trail holds %d rows for %d refused begins, want one each: costing nothing must not mean "+
			"leaving no trace", len(ev), auth.MFAAccountMaxAttempts+2)
	}
	var details map[string]any
	_ = json.Unmarshal(ev[0].Details, &details)
	if details["reason"] != "no_uv_passkey" {
		t.Fatalf("the newest row's reason is %v, want no_uv_passkey", details["reason"])
	}

	// Sitting at the cap, the answer is still the authenticator and not a wait.
	for i := 0; i < auth.MFAAccountMaxAttempts; i++ {
		if _, err := as.RecordFailedStepUp(ctx, nouv.ID, auth.MFAAccountWindow); err != nil {
			t.Fatalf("RecordFailedStepUp: %v", err)
		}
	}
	atCap := do(t, s, http.MethodPost, "/api/admin/impersonate/passkey/begin", `{}`, issueCookie(t, s, as, "nouv@test"))
	if got := refusalText(atCap); atCap.Code != http.StatusForbidden || got != errImpersonateNeedsUVPasskey.Error() {
		t.Fatalf("a begin by an admin whose passkey logins have already met the cap: status %d, %q, want 403 and "+
			"%q: a 429 here sends them off to wait out a window that will not help, which is the lie about a "+
			"fixable problem the route next door already avoids", atCap.Code, got, errImpersonateNeedsUVPasskey.Error())
	}
	if got := mail.notices(); len(got) != 0 {
		t.Fatalf("lockout notices = %+v, want none: the cap must not be asked by a caller it cannot answer for, or "+
			"a route this admin could never pass mails them a warning about an attack", got)
	}
	if err := as.ClearFailedStepUps(ctx, nouv.ID); err != nil {
		t.Fatalf("ClearFailedStepUps: %v", err)
	}

	// The premise: a passkey that verifies its holder is the only thing missing.
	uvKey := newSoftKey(t, "imp-nouv-upgraded")
	uvKey.register(t, as, nouv.ID, auth.UVEvidenceRequired)
	admin := issueCookie(t, s, as, "nouv@test")
	ok := finishWith(t, s, admin, target.ID, uvKey.assert(t, beginChallenge(t, s, admin), nouv.ID, true))
	if ok.Code != http.StatusOK {
		t.Fatalf("the same admin once a verifying passkey is registered: status %d, want 200 (%s): the refusals "+
			"above prove nothing unless this leg passes", ok.Code, ok.Body)
	}
}

// TestImpersonatePasskeyLeavesTheCodePathAlone: the passkey door does not open the
// code path. The endpoint tells a passkey-only superadmin the truth and does not charge
// them the budget, so a passkey branch that skipped either would be a regression, and
// so would one that let an assertion stand in for a code.
func TestImpersonatePasskeyLeavesTheCodePathAlone(t *testing.T) {
	s, as, _, key, _ := passkeyImpServer(t)
	ctx := context.Background()
	target, _ := as.UserByEmail(ctx, "target@test")
	pk, _ := as.UserByEmail(ctx, "passkey@test")
	enrolled, _ := as.UserByEmail(ctx, "admin@test")

	// An enrolled admin's wrong code is still refused by name and still charged.
	secret, _ := as.TOTPSecret(ctx, enrolled.ID)
	wrong := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, wrongCode(t, secret))
	w := do(t, s, http.MethodPost, "/api/admin/impersonate", wrong, issueCookie(t, s, as, "admin@test"))
	if w.Code != http.StatusForbidden || refusalText(w) != errMFABadCode.Error() {
		t.Fatalf("an enrolled admin's wrong code: status %d, %q (%s), want 403 and %q",
			w.Code, refusalText(w), w.Body, errMFABadCode.Error())
	}
	if n, _ := as.FailedStepUps(ctx, enrolled.ID, auth.MFAAccountWindow); n != 1 {
		t.Fatalf("an enrolled admin's wrong code counted %d against the account, want 1: the passkey route must "+
			"not have switched the code route's budget off", n)
	}

	// A TOTP-only admin gets the enrolment refusal rather than an unanswerable challenge.
	noPasskey := do(t, s, http.MethodPost, "/api/admin/impersonate/passkey/begin", `{}`,
		issueCookie(t, s, as, "admin@test"))
	if noPasskey.Code != http.StatusForbidden || refusalText(noPasskey) != errImpersonateNeedsUVPasskey.Error() {
		t.Fatalf("a TOTP-only admin's passkey begin: status %d, %q, want 403 and %q",
			noPasskey.Code, refusalText(noPasskey), errImpersonateNeedsUVPasskey.Error())
	}

	// A finish with no begin cannot skip the ceremony, even holding a real assertion.
	admin := issueCookie(t, s, as, "passkey@test")
	stale := beginChallenge(t, s, admin)
	fresh := issueCookie(t, s, as, "passkey@test")
	skipped := finishWith(t, s, fresh, target.ID, key.assert(t, stale, pk.ID, true))
	if skipped.Code == http.StatusOK || sessionCookieFrom(skipped) != nil {
		t.Fatalf("a finish on a session that never began a ceremony: status %d (%s), want a refusal",
			skipped.Code, skipped.Body)
	}

	// A non-superadmin cannot see either half of the new pair.
	for _, path := range []string{"/api/admin/impersonate/passkey/begin", "/api/admin/impersonate/passkey/finish"} {
		if w := do(t, s, http.MethodPost, path, `{}`, issueCookie(t, s, as, "target@test")); w.Code != http.StatusNotFound {
			t.Fatalf("%s as an ordinary user: status %d, want 404 (%s)", path, w.Code, w.Body)
		}
	}

	// And an impersonation session cannot launch another through it.
	imp := startImp(t, s, as, secret)
	if w := do(t, s, http.MethodPost, "/api/admin/impersonate/passkey/begin", `{}`, imp); w.Code != http.StatusNotFound {
		t.Fatalf("a nested passkey begin: status %d, want 404 (%s)", w.Code, w.Body)
	}
}
