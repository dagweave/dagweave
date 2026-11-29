package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// authServer builds an auth-on Server backed by the in-memory stores, with no
// email verification (the login/signup surface only).
func authServer() (*Server, *auth.MemoryStore) {
	as := auth.NewMemoryStore()
	s := &Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions: auth.NewSessions(as, 0),
			Store:    as,
		},
	}
	return s, as
}

// seedUser creates a user directly in the store (bypassing the signup throttle)
// so a login test starts with a full token bucket.
func seedUser(t *testing.T, as *auth.MemoryStore, email, password string) {
	t.Helper()
	hash, err := auth.Hash(password)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	id, err := auth.NewUserID()
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if err := as.CreateUser(context.Background(), auth.User{ID: id, Email: email, PasswordHash: hash}); err != nil {
		t.Fatalf("create user: %v", err)
	}
}

func credsReq(target, email, password string) *http.Request {
	body, _ := json.Marshal(map[string]string{"email": email, "password": password})
	r := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r
}

// TestLoginRateLimited: repeated wrong-password logins from one IP get a burst of
// 401s and then a 429, so online brute-force is throttled.
func TestLoginRateLimited(t *testing.T) {
	s, as := authServer()
	seedUser(t, as, "user@test", "correct-horse")

	saw429 := false
	for i := 0; i < authBurst+5; i++ {
		w := httptest.NewRecorder()
		s.login(w, credsReq("/api/auth/login", "user@test", "wrong-password"))
		switch w.Code {
		case http.StatusUnauthorized:
			// expected while tokens remain
		case http.StatusTooManyRequests:
			saw429 = true
		default:
			t.Fatalf("attempt %d: status %d, want 401 or 429", i, w.Code)
		}
	}
	if !saw429 {
		t.Fatalf("login was never throttled after %d attempts", authBurst+5)
	}
}

// TestSignupRateLimited: automated signups from one IP are throttled to a 429.
func TestSignupRateLimited(t *testing.T) {
	s, _ := authServer()

	saw429 := false
	for i := 0; i < authBurst+5; i++ {
		w := httptest.NewRecorder()
		// Distinct emails so the store never rejects for a duplicate; only the throttle can stop the
		// loop.
		s.signup(w, credsReq("/api/auth/signup", string(rune('a'+i))+"@test", "correct-horse"))
		if w.Code == http.StatusTooManyRequests {
			saw429 = true
			break
		}
	}
	if !saw429 {
		t.Fatalf("signup was never throttled after %d attempts", authBurst+5)
	}
}

// TestLoginUnknownEmailUniform401: an unknown email and a wrong password are
// indistinguishable by status (both 401). The decoy hash keeps them
// indistinguishable by timing too (see auth.TestVerifyDecoy).
func TestLoginUnknownEmailUniform401(t *testing.T) {
	s, as := authServer()
	seedUser(t, as, "known@test", "correct-horse")

	wUnknown := httptest.NewRecorder()
	s.login(wUnknown, credsReq("/api/auth/login", "nobody@test", "whatever"))
	if wUnknown.Code != http.StatusUnauthorized {
		t.Fatalf("unknown email: status %d, want 401", wUnknown.Code)
	}

	wWrong := httptest.NewRecorder()
	s.login(wWrong, credsReq("/api/auth/login", "known@test", "wrong-password"))
	if wWrong.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: status %d, want 401", wWrong.Code)
	}
	if wUnknown.Body.String() != wWrong.Body.String() {
		t.Fatalf("bodies differ, enabling enumeration:\nunknown=%q\nwrong=%q",
			wUnknown.Body.String(), wWrong.Body.String())
	}
}

// jsonPost builds a POST carrying body from a chosen peer address, so a test can
// decide which rate-limit bucket a request lands in.
func jsonPost(target, body, remote string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = remote
	return r
}

// TestPasswordResetRequestRateLimitedByIP: the endpoint is unauthenticated and every accepted call sends mail, so a script pointed at it must hit a 429. The addresses all differ, so the per-IP bucket is the only thing that can stop the loop.
func TestPasswordResetRequestRateLimitedByIP(t *testing.T) {
	s, _, as := verifyServer()
	for i := 0; i < authBurst+5; i++ {
		seedUser(t, as, fmt.Sprintf("u%d@test", i), "correct-horse")
	}

	for i := 0; i < authBurst+5; i++ {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"email":"u%d@test"}`, i)
		s.passwordResetRequest(w, jsonPost("/api/auth/password/reset-request", body, "203.0.113.7:1111"))
		if w.Code == http.StatusTooManyRequests {
			return
		}
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: status %d, want 200 or 429", i, w.Code)
		}
	}
	t.Fatalf("password reset was never throttled after %d requests from one address", authBurst+5)
}

// TestPasswordResetRequestRateLimitedByEmail: one mailbox cannot be bombed by
// spreading the requests over many source addresses. Every request here comes
// from a fresh IP, so only the per-address bucket can produce the 429.
func TestPasswordResetRequestRateLimitedByEmail(t *testing.T) {
	s, _, as := verifyServer()
	seedUser(t, as, "victim@test", "correct-horse")

	for i := 0; i < authBurst+5; i++ {
		w := httptest.NewRecorder()
		remote := fmt.Sprintf("203.0.113.%d:1111", i+1)
		s.passwordResetRequest(w, jsonPost("/api/auth/password/reset-request", `{"email":"victim@test"}`, remote))
		if w.Code == http.StatusTooManyRequests {
			return
		}
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: status %d, want 200 or 429", i, w.Code)
		}
	}
	t.Fatalf("one mailbox absorbed %d reset requests from %d addresses", authBurst+5, authBurst+5)
}

// TestPasswordResetConfirmRateLimited: reset-confirm is unauthenticated too, and
// a success rewrites a credential and drops every session, so it gets the same
// throttle as the request half.
func TestPasswordResetConfirmRateLimited(t *testing.T) {
	s, _, _ := verifyServer()

	for i := 0; i < authBurst+5; i++ {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"token":"guess-%d","password":"correct-horse"}`, i)
		s.passwordResetConfirm(w, jsonPost("/api/auth/password/reset", body, "203.0.113.7:1111"))
		if w.Code == http.StatusTooManyRequests {
			return
		}
		if w.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d: status %d, want 400 or 429", i, w.Code)
		}
	}
	t.Fatalf("reset-confirm was never throttled after %d attempts", authBurst+5)
}

// TestPasswordResetRequestFindsMixedCaseEmail: signup stores the lowercased
// address, so a reset typed with capitals has to be normalised or the account is
// silently never found and the uniform 200 hides it.
func TestPasswordResetRequestFindsMixedCaseEmail(t *testing.T) {
	s, mm, as := verifyServer()
	seedUser(t, as, "user@test", "correct-horse")

	w := httptest.NewRecorder()
	s.passwordResetRequest(w, jsonPost("/api/auth/password/reset-request", `{"email":"  User@TEST "}`, "203.0.113.7:1111"))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", w.Code)
	}
	if mm.resetLink == "" {
		t.Fatal("no reset mail sent for a mixed-case address that does have an account")
	}
}

// TestLoginThrottleFollowsIPv6Prefix: a typical IPv6 allocation is a /64, so rotating the low
// bits is free and a per-address bucket is not a rate limit at all. Every request below is a
// different address inside one /64, and the emails are all different so the per-account bucket
// cannot be what stops it.
func TestLoginThrottleFollowsIPv6Prefix(t *testing.T) {
	s, _ := authServer()

	for i := 0; i < authBurst+5; i++ {
		r := credsReq("/api/auth/login", fmt.Sprintf("u%d@test", i), "wrong-password")
		r.RemoteAddr = fmt.Sprintf("[2001:db8::%x]:443", i+1)
		w := httptest.NewRecorder()
		s.login(w, r)
		if w.Code == http.StatusTooManyRequests {
			return
		}
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401 or 429", i, w.Code)
		}
	}
	t.Fatalf("%d logins from one IPv6 /64 were never throttled", authBurst+5)
}

// TestResetFloodDoesNotThrottleLogin: the per-account login bucket is drainable
// by anyone who knows an address, so if reset shared it, eight unauthenticated
// reset requests would be a remote off switch for the victim's own sign-in.
func TestResetFloodDoesNotThrottleLogin(t *testing.T) {
	s, _, as := verifyServer()
	seedUser(t, as, "victim@test", "correct-horse")
	// The subject here is the buckets, so keep the verification gate out of it.
	markVerified(t, s, "victim@test")

	for i := 0; i < authBurst+5; i++ {
		w := httptest.NewRecorder()
		remote := fmt.Sprintf("203.0.113.%d:1111", i+1)
		s.passwordResetRequest(w, jsonPost("/api/auth/password/reset-request", `{"email":"victim@test"}`, remote))
	}

	w := httptest.NewRecorder()
	r := credsReq("/api/auth/login", "victim@test", "correct-horse")
	r.RemoteAddr = "198.51.100.9:2222"
	s.login(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("login after a reset flood: status %d, want 200; the flood emptied the login bucket", w.Code)
	}
}

// TestSignupFloodDoesNotSilenceReset: the other half of the same trade. Anyone
// can type any address into signup, so while signup spent reset's per-mailbox
// bucket, a stranger could empty it and the owner's reset link never went out.
// The signup budget still has to run out, or the test measures nothing.
func TestSignupFloodDoesNotSilenceReset(t *testing.T) {
	s, mm, as := verifyServer()
	seedUser(t, as, "victim@test", "correct-horse")

	drained := false
	for i := 0; i < authBurst+5; i++ {
		r := credsReq("/api/auth/signup", "victim@test", "correct-horse")
		r.RemoteAddr = fmt.Sprintf("203.0.113.%d:1111", i+1)
		w := httptest.NewRecorder()
		s.signup(w, r)
		if w.Code == http.StatusTooManyRequests {
			drained = true
			break
		}
	}
	if !drained {
		t.Fatalf("%d signups at one address from %d sources were never throttled, so nothing was spent "+
			"and what follows proves nothing about the reset bucket", authBurst+5, authBurst+5)
	}

	// Cleared so the assertion below reads this reset and not an earlier mail.
	mm.resetLink = ""
	w := httptest.NewRecorder()
	s.passwordResetRequest(w, jsonPost("/api/auth/password/reset-request", `{"email":"victim@test"}`, "198.51.100.9:2222"))
	if w.Code != http.StatusOK {
		t.Fatalf("reset request after a signup flood at the same address: status %d, want 200", w.Code)
	}
	if mm.resetLink == "" {
		t.Fatal("the reset request was answered 200 and sent no mail after a signup flood; " +
			"spraying signup at an address is enough to hold the owner's way back in shut")
	}
}

// TestLimiterKeyLengthIsBounded: the bucket map caps how many keys it holds, so it must also
// cap how big one is, since every key is attacker-supplied. Sixteen thousand keys of a
// megabyte apiece, built from login bodies and webhook URLs, is more memory than the host has,
// and the requests to plant them are cheap.
func TestLimiterKeyLengthIsBounded(t *testing.T) {
	k := newKeyedLimiter(authRatePerSec, authBurst, authLimiterMax)
	huge := strings.Repeat("a", 1<<20)
	k.allow(huge)

	for stored := range k.cur {
		if len(stored) > maxLimiterKey {
			t.Fatalf("limiter retained a %d-byte key; %d of these is an out-of-memory kill", len(stored), authLimiterMax)
		}
	}
	// Still one bucket per distinct caller: two long keys must not collapse.
	k.allow(huge + "b")
	if len(k.cur) != 2 {
		t.Fatalf("two distinct oversized keys landed in %d bucket(s), want 2", len(k.cur))
	}
}

// TestLoginRejectsAbsurdEmail: login validates nothing about the address before
// writing it to the failed-login audit record, so the length has to be the gate.
func TestLoginRejectsAbsurdEmail(t *testing.T) {
	s, _ := authServer()

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", strings.Repeat("a", 4096)+"@test", "whatever"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: a 4 KiB address reached the store and the audit row", w.Code)
	}
}

// loginFromFreshIP posts one login for email from an address in the given /24,
// so the per-IP bucket is never the thing that answers and the per-account
// bucket is left as the only candidate.
func loginFromFreshIP(s *Server, subnet int, host int, email, password string) int {
	r := credsReq("/api/auth/login", email, password)
	r.RemoteAddr = fmt.Sprintf("203.0.%d.%d:1111", subnet, host)
	w := httptest.NewRecorder()
	s.login(w, r)
	return w.Code
}

// TestLoginFloodCannotLockTheOwnerOut: the per-account bucket is drainable by anyone who knows an address, so if it were charged before the password was checked, a stranger sending a wrong password every three seconds could lock the account permanently. The owner's password is correct and must be answered whatever the bucket says.
func TestLoginFloodCannotLockTheOwnerOut(t *testing.T) {
	s, as := authServer()
	seedUser(t, as, "victim@test", "correct-horse")

	attempts := authBurst + 5
	for i := 0; i < attempts; i++ {
		loginFromFreshIP(s, 113, i+1, "victim@test", "not-the-password")
	}

	if code := loginFromFreshIP(s, 114, 9, "victim@test", "correct-horse"); code != http.StatusOK {
		t.Fatalf("owner's correct password after %d wrong ones from strangers: status %d, want 200; "+
			"knowing the address is enough to hold the account shut", attempts, code)
	}
}

// TestLoginBruteForceStillRefused: the other half of the trade. Moving the
// charge behind the password check must not turn the per-account budget off: wrong passwords
// against one address still run out of it, even when every request arrives from a different
// source and the per-IP bucket never binds.
func TestLoginBruteForceStillRefused(t *testing.T) {
	s, as := authServer()
	seedUser(t, as, "victim@test", "correct-horse")

	attempts := authBurst + 5
	for i := 0; i < attempts; i++ {
		code := loginFromFreshIP(s, 113, i+1, "victim@test", fmt.Sprintf("guess-%d", i))
		if code == http.StatusTooManyRequests {
			return
		}
		if code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401 or 429", i, code)
		}
	}
	t.Fatalf("%d wrong passwords against one address, each from its own source address, were all "+
		"answered 401; the per-account budget is spending nothing", attempts)
}

// attemptsBeforeThrottled counts how many wrong-password logins against email
// are answered 401 before the first 429, every one from its own source address.
func attemptsBeforeThrottled(t *testing.T, s *Server, subnet int, email string) int {
	t.Helper()
	for i := 0; i < authBurst+5; i++ {
		if loginFromFreshIP(s, subnet, i+1, email, "not-the-password") == http.StatusTooManyRequests {
			return i
		}
	}
	t.Fatalf("%s was never throttled in %d attempts", email, authBurst+5)
	return 0
}

// TestLoginThrottleDoesNotEnumerateAccounts: charging the per-account bucket only where there
// is an account to charge would hand back the enumeration the uniform 401 and the decoy hash
// exist to deny, since the address that 429s is the one that exists. Both failure paths have
// to spend the same budget at the same point.
func TestLoginThrottleDoesNotEnumerateAccounts(t *testing.T) {
	s, as := authServer()
	seedUser(t, as, "known@test", "correct-horse")

	known := attemptsBeforeThrottled(t, s, 113, "known@test")
	unknown := attemptsBeforeThrottled(t, s, 114, "nobody@test")
	if known != unknown {
		t.Fatalf("throttle arrived after %d attempts on a registered address and %d on an unregistered one; "+
			"the 429 says which addresses have accounts", known, unknown)
	}
}
