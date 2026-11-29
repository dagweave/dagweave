package auth

import (
	"context"
	"sync"
	"testing"
	"time"
)

// mkUser inserts a bare user so the store's mfa methods (which touch users.mfa_enabled)
// have a row to update.
func mkMFAUser(t *testing.T, m *MemoryStore, id string) {
	t.Helper()
	if err := m.CreateUser(context.Background(), User{ID: id, Email: id + "@test"}); err != nil {
		t.Fatalf("create user: %v", err)
	}
}

func TestMFAEnrollConfirmFlow(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")

	// No confirmed factor before enrollment.
	if _, err := m.TOTPSecret(ctx, "u1"); err != ErrMFANotEnrolled {
		t.Fatalf("TOTPSecret before enroll = %v, want ErrMFANotEnrolled", err)
	}
	if _, err := m.PendingTOTP(ctx, "u1"); err != ErrMFAPendingNotFound {
		t.Fatalf("PendingTOTP before enroll = %v, want ErrMFAPendingNotFound", err)
	}
	// Confirming with nothing pending is rejected.
	if err := m.ConfirmTOTP(ctx, "u1", nil); err != ErrMFAPendingNotFound {
		t.Fatalf("ConfirmTOTP with no pending = %v, want ErrMFAPendingNotFound", err)
	}

	// Enroll: the pending secret is readable but not yet the confirmed factor.
	if err := m.SetPendingTOTP(ctx, "u1", "SECRET123"); err != nil {
		t.Fatalf("SetPendingTOTP: %v", err)
	}
	if got, err := m.PendingTOTP(ctx, "u1"); err != nil || got != "SECRET123" {
		t.Fatalf("PendingTOTP = %q,%v", got, err)
	}
	if _, err := m.TOTPSecret(ctx, "u1"); err != ErrMFANotEnrolled {
		t.Fatalf("TOTPSecret while only pending = %v, want ErrMFANotEnrolled", err)
	}

	// Confirm: pending is promoted, mfa_enabled flips, recovery codes installed.
	_, hashes, err := GenerateRecoveryCodes()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodes: %v", err)
	}
	if len(hashes) != RecoveryCodeCount {
		t.Fatalf("got %d recovery hashes, want %d", len(hashes), RecoveryCodeCount)
	}
	if err := m.ConfirmTOTP(ctx, "u1", hashes); err != nil {
		t.Fatalf("ConfirmTOTP: %v", err)
	}
	if got, err := m.TOTPSecret(ctx, "u1"); err != nil || got != "SECRET123" {
		t.Fatalf("TOTPSecret after confirm = %q,%v", got, err)
	}
	if _, err := m.PendingTOTP(ctx, "u1"); err != ErrMFAPendingNotFound {
		t.Fatalf("PendingTOTP after confirm = %v, want cleared", err)
	}
	u, _ := m.UserByID(ctx, "u1")
	if !u.MFAEnabled {
		t.Fatal("MFAEnabled not set after confirm")
	}
}

func TestMFARecoveryCodeSingleUse(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")
	plain, hashes, _ := GenerateRecoveryCodes()
	_ = m.SetPendingTOTP(ctx, "u1", "S")
	if err := m.ConfirmTOTP(ctx, "u1", hashes); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	h := HashRecoveryCode(plain[0])
	// First use succeeds.
	if used, _ := m.UseRecoveryCode(ctx, "u1", h); !used {
		t.Fatal("first UseRecoveryCode = false, want true")
	}
	// Replay is rejected (single-use).
	if used, _ := m.UseRecoveryCode(ctx, "u1", h); used {
		t.Fatal("second UseRecoveryCode = true, want false (already used)")
	}
	// Wrong user cannot spend another user's code.
	mkMFAUser(t, m, "u2")
	if used, _ := m.UseRecoveryCode(ctx, "u2", HashRecoveryCode(plain[1])); used {
		t.Fatal("cross-user UseRecoveryCode = true, want false")
	}
}

func TestMFADisableClearsEverything(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")
	plain, hashes, _ := GenerateRecoveryCodes()
	_ = m.SetPendingTOTP(ctx, "u1", "S")
	_ = m.ConfirmTOTP(ctx, "u1", hashes)

	if err := m.DisableMFA(ctx, "u1"); err != nil {
		t.Fatalf("DisableMFA: %v", err)
	}
	if _, err := m.TOTPSecret(ctx, "u1"); err != ErrMFANotEnrolled {
		t.Fatalf("TOTPSecret after disable = %v, want ErrMFANotEnrolled", err)
	}
	if used, _ := m.UseRecoveryCode(ctx, "u1", HashRecoveryCode(plain[2])); used {
		t.Fatal("recovery code still usable after disable")
	}
	u, _ := m.UserByID(ctx, "u1")
	if u.MFAEnabled {
		t.Fatal("MFAEnabled still set after disable")
	}
}

func TestMFATokenExpiryAndAttempts(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")

	now := time.Now()
	live := MFAToken{TokenHash: "live", UserID: "u1", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	dead := MFAToken{TokenHash: "dead", UserID: "u1", CreatedAt: now, ExpiresAt: now.Add(-time.Minute)}
	_ = m.CreateMFAToken(ctx, live)
	_ = m.CreateMFAToken(ctx, dead)

	if _, err := m.MFATokenByHash(ctx, "live"); err != nil {
		t.Fatalf("live token lookup: %v", err)
	}
	if _, err := m.MFATokenByHash(ctx, "dead"); err != ErrMFATokenNotFound {
		t.Fatalf("expired token = %v, want ErrMFATokenNotFound", err)
	}
	if _, err := m.MFATokenByHash(ctx, "nope"); err != ErrMFATokenNotFound {
		t.Fatalf("unknown token = %v, want ErrMFATokenNotFound", err)
	}

	if n, _ := m.IncMFATokenAttempts(ctx, "live"); n != 1 {
		t.Fatalf("first attempt count = %d, want 1", n)
	}
	if n, _ := m.IncMFATokenAttempts(ctx, "live"); n != 2 {
		t.Fatalf("second attempt count = %d, want 2", n)
	}
	if err := m.DeleteMFAToken(ctx, "live"); err != nil {
		t.Fatalf("DeleteMFAToken: %v", err)
	}
	if _, err := m.MFATokenByHash(ctx, "live"); err != ErrMFATokenNotFound {
		t.Fatalf("token after delete = %v, want ErrMFATokenNotFound", err)
	}
}

// The account counter is the one that has to survive a new pending token, so it
// is keyed on the user and has nothing to do with any token. It also has to decay,
// or a password holder parks the owner outside their own second factor for ever.
func TestFailedStepUpsAccumulateAndDecay(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")
	mkMFAUser(t, m, "u2")

	if n, err := m.FailedStepUps(ctx, "u1", time.Hour); n != 0 || err != nil {
		t.Fatalf("a user who has never failed reads %d,%v, want 0,nil", n, err)
	}
	for want := 1; want <= 3; want++ {
		if n, err := m.RecordFailedStepUp(ctx, "u1", time.Hour); n != want || err != nil {
			t.Fatalf("failure %d recorded as %d,%v", want, n, err)
		}
	}
	if n, _ := m.FailedStepUps(ctx, "u1", time.Hour); n != 3 {
		t.Fatalf("u1 reads %d failures, want 3", n)
	}
	if n, _ := m.FailedStepUps(ctx, "u2", time.Hour); n != 0 {
		t.Fatalf("u2 picked up %d of u1's failures", n)
	}

	// A nanosecond window puts the failure just recorded already outside it.
	if n, _ := m.FailedStepUps(ctx, "u1", time.Nanosecond); n != 0 {
		t.Fatalf("an aged-out failure still reads %d, want 0", n)
	}
	if n, _ := m.RecordFailedStepUp(ctx, "u1", time.Nanosecond); n != 1 {
		t.Fatalf("recording past the window continued at %d, want a restart at 1", n)
	}

	if err := m.ClearFailedStepUps(ctx, "u1"); err != nil {
		t.Fatalf("ClearFailedStepUps: %v", err)
	}
	if n, _ := m.FailedStepUps(ctx, "u1", time.Hour); n != 0 {
		t.Fatalf("cleared account reads %d failures, want 0", n)
	}
}

// A refused attempt during the lockout must not push the window forward, or a
// password holder who keeps retrying parks the owner outside their factor for ever.
func TestChargeFailedStepUpDoesNotExtendLockout(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")
	clock := time.Unix(1_000_000, 0)
	m.now = func() time.Time { return clock }
	const window = time.Hour
	const max = 3

	for i := 1; i <= max; i++ {
		if n, charged, err := m.ChargeFailedStepUp(ctx, "u1", window, max); n != i || !charged || err != nil {
			t.Fatalf("charge %d recorded as %d,%v,%v, want %d,true,nil", i, n, charged, err, i)
		}
	}
	lastReal := clock

	// Refused attempts spread across the lockout: none charges, none moves the window.
	for i := 0; i < 5; i++ {
		clock = clock.Add(10 * time.Minute)
		if n, charged, err := m.ChargeFailedStepUp(ctx, "u1", window, max); n != max || charged || err != nil {
			t.Fatalf("refused attempt %d recorded as %d,%v,%v, want %d,false,nil", i, n, charged, err, max)
		}
	}

	clock = lastReal.Add(window - time.Second)
	if n, _ := m.FailedStepUps(ctx, "u1", window); n != max {
		t.Fatalf("a second before the window closes, FailedStepUps=%d, want %d (still locked)", n, max)
	}
	clock = lastReal.Add(window + time.Second)
	if n, _ := m.FailedStepUps(ctx, "u1", window); n != 0 {
		t.Fatalf("an hour after the last real charge, FailedStepUps=%d, want 0 (unlocked despite later refused attempts)", n)
	}
}

// A refund hands back one charge, never goes below zero, and leaves the hour running from the last charge.
func TestRefundFailedStepUpHandsBackOneCharge(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")
	clock := time.Unix(1_000_000, 0)
	m.now = func() time.Time { return clock }
	const window, max = time.Hour, 10
	charge := func() {
		t.Helper()
		if _, charged, err := m.ChargeFailedStepUp(ctx, "u1", window, max); !charged || err != nil {
			t.Fatalf("charge refused: %v,%v", charged, err)
		}
	}
	refund := func() {
		t.Helper()
		if err := m.RefundFailedStepUp(ctx, "u1"); err != nil {
			t.Fatalf("RefundFailedStepUp: %v", err)
		}
	}

	// Two refunds against one charge floor at zero, which the next charge reading 1 shows.
	charge()
	refund()
	refund()
	if n, charged, err := m.ChargeFailedStepUp(ctx, "u1", window, max); n != 1 || !charged || err != nil {
		t.Fatalf("a charge after refunding past zero recorded %d,%v,%v, want 1,true,nil", n, charged, err)
	}

	charge()
	charge()
	lastCharge := clock
	clock = clock.Add(50 * time.Minute)
	refund()
	if n, _ := m.FailedStepUps(ctx, "u1", window); n != 2 {
		t.Fatalf("three charges and one refund read %d, want 2", n)
	}
	clock = lastCharge.Add(window + time.Second)
	if n, _ := m.FailedStepUps(ctx, "u1", window); n != 0 {
		t.Fatalf("an hour after the last charge the account reads %d, want 0: the refund restarted the hour", n)
	}
}

// A refund cannot take back a charge made alongside it, however the two interleave.
func TestRefundsLeaveConcurrentChargesCounted(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")
	const window, max = time.Hour, 1000
	const before, during, owners = 5, 40, 20

	for i := 0; i < before; i++ {
		if _, _, err := m.ChargeFailedStepUp(ctx, "u1", window, max); err != nil {
			t.Fatalf("charge: %v", err)
		}
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < during; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, _ = m.ChargeFailedStepUp(ctx, "u1", window, max)
		}()
	}
	for i := 0; i < owners; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, _ = m.ChargeFailedStepUp(ctx, "u1", window, max)
			_ = m.RefundFailedStepUp(ctx, "u1")
		}()
	}
	close(start)
	wg.Wait()
	if n, _ := m.FailedStepUps(ctx, "u1", window); n != before+during {
		t.Fatalf("%d guesses and %d refunded successes left the account at %d, want %d", before+during, owners, n, before+during)
	}
}

// The security panel promises "They will not be shown again." This asserts both
// halves of that: what is persisted is not the code, and the code still works.
// Storing nothing would satisfy the first half alone, so both are in one test.
func TestRecoveryCodesArePersistedOnlyAsHashes(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")
	if err := m.SetPendingTOTP(ctx, "u1", "SECRET123"); err != nil {
		t.Fatalf("SetPendingTOTP: %v", err)
	}

	plaintext, hashes, err := GenerateRecoveryCodes()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodes: %v", err)
	}
	if len(plaintext) == 0 || len(plaintext) != len(hashes) {
		t.Fatalf("got %d codes and %d hashes; a batch this test cannot compare proves nothing",
			len(plaintext), len(hashes))
	}
	if err := m.ConfirmTOTP(ctx, "u1", hashes); err != nil {
		t.Fatalf("ConfirmTOTP: %v", err)
	}

	// Half one: no code survives anywhere in the stored set, in any form a leaked
	// database would hand back. Compared against every key rather than positionally,
	// because a code stored under somebody else's slot is still a code that leaked.
	for i, code := range plaintext {
		if code == "" {
			t.Fatalf("code %d is empty, so the comparison below would pass on nothing", i)
		}
		for stored := range m.recovery {
			if stored == code {
				t.Errorf("recovery code %d is in the store as plaintext, so the panel's promise is false", i)
			}
		}
	}

	// Half two: the codes still open the account. Without this the test passes on a
	// store that threw the batch away, which keeps the promise and loses the user.
	ok, err := m.UseRecoveryCode(ctx, "u1", HashRecoveryCode(plaintext[0]))
	if err != nil {
		t.Fatalf("UseRecoveryCode: %v", err)
	}
	if !ok {
		t.Fatal("a freshly minted recovery code was refused, so enrolment handed the user codes that do not work")
	}

	// And the plaintext is not itself a key: submitting the code where a hash goes
	// must fail, or the hashing is decorative.
	if ok, _ := m.UseRecoveryCode(ctx, "u1", plaintext[1]); ok {
		t.Error("the raw code was accepted as a hash, so the store is matching on plaintext after all")
	}
}
