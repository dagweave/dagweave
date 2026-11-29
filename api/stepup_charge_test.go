// A second-factor guess is charged to the account budget before it is verified, so
// a guess the store cannot charge never reaches the verifier and a right code cannot
// slip in ahead of the count. These tests fail the charge write and want a 503 for
// both a wrong and a right guess, drive concurrent guesses that must not pass the
// cap, and prove a right code after the fumbles still succeeds and refunds only its own charge.
package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

func postOn(s *Server, path, body string) *httptest.ResponseRecorder {
	return serveOn(s.Handler(), http.MethodPost, path, body, nil)
}

// TestFailedStepUpChargeFailsClosed: a wrong guess whose charge write fails answers
// 503, at all five sites and both cap folds, never the refusal it could not count.
func TestFailedStepUpChargeFailsClosed(t *testing.T) {
	ctx := context.Background()

	t.Run("the login code step", func(t *testing.T) {
		for _, write := range []string{"ChargeFailedStepUp", "IncMFATokenAttempts"} {
			s, as := mfaServer()
			seedUser(t, as, "factor@test", "correct-horse")
			u, _ := as.UserByEmail(ctx, "factor@test")
			secret, _ := enrollAndConfirm(t, s, u)
			pending := pendingTokenFor(t, s, "factor@test")
			body := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, wrongCode(t, secret))

			if w := postOn(s, "/api/auth/login/mfa", body); w.Code != http.StatusUnauthorized || w.Body.String() != signInRefusal {
				t.Fatalf("a wrong code with every write working: %d %q, want the 401 it always got", w.Code, w.Body)
			}
			failIdentityReads(s, as, "", write)
			wantSignInOutage(t, "the login code step with "+write+" failing", postOn(s, "/api/auth/login/mfa", body))
		}
	})

	t.Run("the login passkey step", func(t *testing.T) {
		for _, write := range []string{"ChargeFailedStepUp", "IncMFATokenAttempts"} {
			s, as := webauthnServer(t)
			seedUser(t, as, "passkey@test", "correct-horse")
			u, _ := as.UserByEmail(ctx, "passkey@test")
			enrollAndConfirm(t, s, u)
			key := newSoftKey(t, "login-cred")
			key.register(t, as, u.ID, auth.UVEvidenceRequired)
			pending := pendingTokenFor(t, s, "passkey@test")
			if w := postOn(s, "/api/auth/login/mfa/webauthn/begin", fmt.Sprintf(`{"pendingToken":%q}`, pending)); w.Code != http.StatusOK {
				t.Fatalf("passkey begin: %d %s, want 200", w.Code, w.Body)
			}
			finish := fmt.Sprintf(`{"pendingToken":%q,"credential":{}}`, pending)

			if w := postOn(s, "/api/auth/login/mfa/webauthn/finish", finish); w.Code != http.StatusUnauthorized || w.Body.String() != signInRefusal {
				t.Fatalf("a bad assertion with every write working: %d %q, want the 401 it always got", w.Code, w.Body)
			}
			failIdentityReads(s, as, "", write)
			wantSignInOutage(t, "the login passkey step with "+write+" failing", postOn(s, "/api/auth/login/mfa/webauthn/finish", finish))
		}
	})

	t.Run("disabling two-factor", func(t *testing.T) {
		s, as := mfaServer()
		seedUser(t, as, "owner@test", "correct-horse")
		u, _ := as.UserByEmail(ctx, "owner@test")
		secret, _ := enrollAndConfirm(t, s, u)
		wrong := wrongCode(t, secret)
		guess := func() *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), u))
			return w
		}

		if w := guess(); w.Code != http.StatusBadRequest {
			t.Fatalf("a wrong code with the write working: %d %s, want 400", w.Code, w.Body)
		}
		failIdentityReads(s, as, "", "ChargeFailedStepUp")
		wantSignInOutage(t, "disable two-factor with the charge failing", guess())
	})

	t.Run("starting impersonation", func(t *testing.T) {
		s, as, _, secret := impServer(t)
		target, _ := as.UserByEmail(ctx, "target@test")
		admin := issueCookie(t, s, as, "admin@test")
		body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, wrongCode(t, secret))
		guess := func() *httptest.ResponseRecorder {
			return do(t, s, http.MethodPost, "/api/admin/impersonate", body, admin)
		}

		if w := guess(); w.Code != http.StatusForbidden {
			t.Fatalf("a wrong code with the write working: %d %s, want 403", w.Code, w.Body)
		}
		failIdentityReads(s, as, "", "ChargeFailedStepUp")
		wantSignInOutage(t, "impersonation start with the charge failing", guess())
	})

	t.Run("the impersonation passkey step", func(t *testing.T) {
		s, as, _, _, _ := passkeyImpServer(t)
		target, _ := as.UserByEmail(ctx, "target@test")
		admin := issueCookie(t, s, as, "passkey@test")
		beginChallenge(t, s, admin)
		guess := func() *httptest.ResponseRecorder {
			return finishWith(t, s, admin, target.ID, "{}")
		}

		if w := guess(); w.Code != http.StatusForbidden {
			t.Fatalf("a bad assertion with the write working: %d %s, want 403", w.Code, w.Body)
		}
		failIdentityReads(s, as, "", "ChargeFailedStepUp")
		wantSignInOutage(t, "impersonation passkey finish with the charge failing", guess())
	})
}

// TestRightGuessRefusedWhenTheChargeFails : while the
// charge write fails, even a correct code must answer 503 and mint no session. The
// charge comes before the verify, so a right code never signs in uncounted.
func TestRightGuessRefusedWhenTheChargeFails(t *testing.T) {
	ctx := context.Background()

	t.Run("the login code step", func(t *testing.T) {
		s, as := mfaServer()
		seedUser(t, as, "factor@test", "correct-horse")
		u, _ := as.UserByEmail(ctx, "factor@test")
		secret, _ := enrollAndConfirm(t, s, u)
		pending := pendingTokenFor(t, s, "factor@test")
		failIdentityReads(s, as, "", "ChargeFailedStepUp")
		w := postOn(s, "/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret)))
		wantSignInOutage(t, "the right code while the charge fails", w)
		if hasSessionCookie(w) {
			t.Fatal("a session was issued for a right code the account could not be charged for")
		}
	})

	t.Run("disabling two-factor", func(t *testing.T) {
		s, as := mfaServer()
		seedUser(t, as, "owner@test", "correct-horse")
		u, _ := as.UserByEmail(ctx, "owner@test")
		secret, _ := enrollAndConfirm(t, s, u)
		failIdentityReads(s, as, "", "ChargeFailedStepUp")
		w := httptest.NewRecorder()
		s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, totpCode(t, secret)), u))
		wantSignInOutage(t, "the right disable code while the charge fails", w)
		if u2, _ := as.UserByEmail(ctx, "owner@test"); !u2.MFAEnabled {
			t.Fatal("two-factor was turned off by a request the account could not be charged for")
		}
	})

	t.Run("starting impersonation", func(t *testing.T) {
		s, as, _, secret := impServer(t)
		target, _ := as.UserByEmail(ctx, "target@test")
		admin := issueCookie(t, s, as, "admin@test")
		failIdentityReads(s, as, "", "ChargeFailedStepUp")
		w := do(t, s, http.MethodPost, "/api/admin/impersonate",
			fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, totpCode(t, secret)), admin)
		wantSignInOutage(t, "the right impersonation code while the charge fails", w)
		if sessionCookieFrom(w) != nil {
			t.Fatal("an impersonation session was minted for a code the account could not be charged for")
		}
	})
}

// TestConcurrentGuessesCannotExceedTheCap fires more wrong guesses at once than the
// cap allows. The charge increments atomically and refuses on the returned count, so
// no more than the cap reach the verifier however the requests interleave.
func TestConcurrentGuessesCannotExceedTheCap(t *testing.T) {
	s, as := mfaServer()
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	secret, _ := enrollAndConfirm(t, s, u)
	wrong := wrongCode(t, secret)

	n := auth.MFAAccountMaxAttempts + 5
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := httptest.NewRecorder()
			s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), u))
			codes[i] = w.Code
		}(i)
	}
	wg.Wait()

	reachedVerifier, capped := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusBadRequest:
			reachedVerifier++
		case http.StatusTooManyRequests:
			capped++
		default:
			t.Fatalf("a concurrent wrong disable answered %d, want 400 or 429", c)
		}
	}
	if reachedVerifier > auth.MFAAccountMaxAttempts {
		t.Fatalf("%d wrong guesses reached the verifier, want at most the cap of %d", reachedVerifier, auth.MFAAccountMaxAttempts)
	}
	if capped == 0 {
		t.Fatalf("%d concurrent guesses and none was capped, so the cap did not bind", n)
	}
	if u2, _ := as.UserByEmail(ctx, "user@test"); !u2.MFAEnabled {
		t.Fatal("two-factor was turned off by one of the wrong concurrent guesses")
	}
}

// TestRightCodeAfterFailuresRefundsOnlyItsOwnCharge: a right code after cap-1 wrong ones still succeeds, and the wrong ones stay counted.
func TestRightCodeAfterFailuresRefundsOnlyItsOwnCharge(t *testing.T) {
	s, as := mfaServer()
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	secret, _ := enrollAndConfirm(t, s, u)
	wrong := wrongCode(t, secret)

	for i := 0; i < auth.MFAAccountMaxAttempts-1; i++ {
		w := httptest.NewRecorder()
		s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), u))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("wrong code %d: %d %s, want 400", i+1, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, totpCode(t, secret)), u))
	if w.Code != http.StatusOK {
		t.Fatalf("the right code after %d wrong ones: %d %s, want 200", auth.MFAAccountMaxAttempts-1, w.Code, w.Body)
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != auth.MFAAccountMaxAttempts-1 {
		t.Fatalf("the account count is %d after a proven factor, want %d: the right code refunds its own charge, not the wrong ones before it",
			n, auth.MFAAccountMaxAttempts-1)
	}
}

// TestAnOwnersRightCodeLeavesAnAttackersGuessesCounted: an owner signing in mid-attack refunds only their own charge, so guesses before and alongside it still count.
func TestAnOwnersRightCodeLeavesAnAttackersGuessesCounted(t *testing.T) {
	s, as := mfaServer()
	ctx := context.Background()
	seedUser(t, as, "owner@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "owner@test")
	secret, _ := enrollAndConfirm(t, s, u)
	wrong := wrongCode(t, secret)
	nextIP := ipPool()
	guess := func() int {
		w := httptest.NewRecorder()
		s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, wrong), u))
		return w.Code
	}

	const before, during = 3, 3
	for i := 0; i < before; i++ {
		if c := guess(); c != http.StatusBadRequest {
			t.Fatalf("guess %d: %d, want 400", i+1, c)
		}
	}
	// Tokens and codes are minted first, because t.Fatalf cannot run inside the goroutines.
	type signIn struct{ body, ip string }
	signIns := make([]signIn, 2)
	for i := range signIns {
		pending := doLoginExpectingMFAFrom(t, s, "owner@test", "correct-horse", nextIP())
		signIns[i] = signIn{fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret)), nextIP()}
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	guesses := make([]int, during)
	owners := make([]*httptest.ResponseRecorder, len(signIns))
	for i := range guesses {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			guesses[i] = guess()
		}(i)
	}
	for i, in := range signIns {
		wg.Add(1)
		go func(i int, in signIn) {
			defer wg.Done()
			<-start
			w := httptest.NewRecorder()
			s.loginMFA(w, fromIP(jsonReq("/api/auth/login/mfa", in.body), in.ip))
			owners[i] = w
		}(i, in)
	}
	close(start)
	wg.Wait()

	for i, c := range guesses {
		if c != http.StatusBadRequest {
			t.Fatalf("concurrent guess %d: %d, want 400", i+1, c)
		}
	}
	for i, w := range owners {
		if w.Code != http.StatusOK || !hasSessionCookie(w) {
			t.Fatalf("owner sign-in %d with the right code: %d cookie=%v, want 200 and a session", i+1, w.Code, hasSessionCookie(w))
		}
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != before+during {
		t.Fatalf("the account counts %d after %d wrong guesses and %d right codes, want %d: a right code refunds its own charge and cannot take back anyone else's",
			n, before+during, len(signIns), before+during)
	}
}

// tokenAtCap is a store whose pending token is already past its own cap, and which
// records whether the code verifier was reached.
type tokenAtCap struct {
	*auth.MemoryStore
	verified bool
}

func (c *tokenAtCap) IncMFATokenAttempts(ctx context.Context, hash string) (int, error) {
	return auth.MFAMaxAttempts + 1, nil
}

func (c *tokenAtCap) TOTPSecret(ctx context.Context, userID string) (string, error) {
	c.verified = true
	return c.MemoryStore.TOTPSecret(ctx, userID)
}

// TestPendingTokenCapRefusesBeforeVerifying: a token past its own cap is refused
// before the code is checked, so concurrent guesses past the cap cannot reach the
// verifier. A correct code proves the refusal is the token cap, not a wrong code.
func TestPendingTokenCapRefusesBeforeVerifying(t *testing.T) {
	s, as := mfaServer()
	spy := &tokenAtCap{MemoryStore: as}
	s.Auth.MFAStore = spy
	ctx := context.Background()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "user@test")
	secret, _ := enrollAndConfirm(t, s, u)
	pending := pendingTokenFor(t, s, "user@test")

	spy.verified = false
	w := postOn(s, "/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret)))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("a token past its cap: %d %s, want 401", w.Code, w.Body)
	}
	if spy.verified {
		t.Error("the code was verified even though the token had spent its cap")
	}
	if hasSessionCookie(w) {
		t.Fatal("a session was issued for a token past its cap")
	}
}

// cancelAwareCharge is a store whose account charge honours the context it is given,
// so a test can see whether a hung-up request cancelled it. Everything else reads
// through the embedded store, which ignores the context, so only the charge is under
// test.
type cancelAwareCharge struct {
	*auth.MemoryStore
	charges      int
	sawCancelled bool
}

func (c *cancelAwareCharge) ChargeFailedStepUp(ctx context.Context, userID string, window time.Duration, max int) (int, bool, error) {
	if err := ctx.Err(); err != nil {
		c.sawCancelled = true
		return 0, false, err
	}
	c.charges++
	return c.MemoryStore.ChargeFailedStepUp(ctx, userID, window, max)
}

// TestFailedStepUpChargeSurvivesRequestCancellation drives a wrong code on a request
// whose context is already cancelled, as a client that hangs up mid-guess leaves it.
// The charge runs detached, so it lands and the guess is the ordinary refusal, not a
// 503 the attacker could farm to dodge the cap.
func TestFailedStepUpChargeSurvivesRequestCancellation(t *testing.T) {
	s, as := mfaServer()
	spy := &cancelAwareCharge{MemoryStore: as}
	s.Auth.MFAStore = spy
	ctx := context.Background()
	seedUser(t, as, "cancel@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "cancel@test")
	secret, _ := enrollAndConfirm(t, s, u)
	pending := pendingTokenFor(t, s, "cancel@test")

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	r := jsonReq("/api/auth/login/mfa", fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, wrongCode(t, secret)))
	r.Header.Set(csrfHeader, "1")
	w := httptest.NewRecorder()
	s.loginMFA(w, r.WithContext(cctx))

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("a cancelled request with a wrong code: %d %s, want the 401 refusal", w.Code, w.Body)
	}
	if spy.sawCancelled {
		t.Error("the account charge ran on the request context, so a client hanging up cancels it and the guess is free")
	}
	if spy.charges != 1 {
		t.Fatalf("the account was charged %d times, want 1: a cancelled request must still spend the budget", spy.charges)
	}
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != 1 {
		t.Fatalf("the account budget shows %d after a cancelled guess, want 1", n)
	}
}
