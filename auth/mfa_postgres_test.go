//go:build pg_integration

package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The impersonation and disable-two-factor routes answer 503 when this read fails
// and a refusal when there is no authenticator app, so a failed read must come back
// as an error on Postgres too.
func TestPostgresTOTPSecretFailedReadIsNotNotEnrolled(t *testing.T) {
	ctx := context.Background()
	st := startPostgres(t)

	id, _ := NewUserID()
	hash, _ := Hash("pw")
	if err := st.CreateUser(ctx, User{ID: id, Email: "totp-" + id + "@example.com", PasswordHash: hash, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	const secret = "JBSWY3DPEHPK3PXP"
	if err := st.SetPendingTOTP(ctx, id, secret); err != nil {
		t.Fatalf("SetPendingTOTP: %v", err)
	}
	if err := st.ConfirmTOTP(ctx, id, nil); err != nil {
		t.Fatalf("ConfirmTOTP: %v", err)
	}
	if got, err := st.TOTPSecret(ctx, id); err != nil || got != secret {
		t.Fatalf("TOTPSecret for an enrolled account = %q, %v; want the secret", got, err)
	}

	// Cancelled before the query, so the read fails the way a dropped connection does.
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := st.TOTPSecret(dead, id); err == nil || errors.Is(err, ErrMFANotEnrolled) {
		t.Fatalf("TOTPSecret with a failed read = %v; want the read's own error, not ErrMFANotEnrolled", err)
	}
}
