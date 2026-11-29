package auth

import (
	"context"
	"testing"
	"time"
)

// mkCred builds a minimal stored passkey for a user. The Data blob is opaque to
// the store, so a placeholder is fine at this layer.
func mkCred(userID, credID string) WebAuthnCredential {
	return WebAuthnCredential{
		CredentialID: credID,
		UserID:       userID,
		PublicKey:    []byte("pk-" + credID),
		SignCount:    0,
		Name:         "key-" + credID,
		CreatedAt:    time.Now(),
		Data:         []byte(`{"id":"` + credID + `"}`),
	}
}

func TestWebAuthnCredentialCRUD(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")

	// No credentials to start.
	if got, err := m.WebAuthnCredentialsByUser(ctx, "u1"); err != nil || len(got) != 0 {
		t.Fatalf("initial creds = %v,%v, want empty", got, err)
	}

	// Add flips mfa_enabled true (a passkey is a confirmed factor).
	if err := m.AddWebAuthnCredential(ctx, mkCred("u1", "c1")); err != nil {
		t.Fatalf("AddWebAuthnCredential: %v", err)
	}
	if u, _ := m.UserByID(ctx, "u1"); !u.MFAEnabled {
		t.Fatal("MFAEnabled not set after first passkey")
	}
	got, err := m.WebAuthnCredentialsByUser(ctx, "u1")
	if err != nil || len(got) != 1 || got[0].CredentialID != "c1" {
		t.Fatalf("after add = %v,%v, want one c1", got, err)
	}

	// Update writes back the signature counter.
	upd := mkCred("u1", "c1")
	upd.SignCount = 42
	upd.Data = []byte(`{"id":"c1","sc":42}`)
	if err := m.UpdateWebAuthnCredential(ctx, upd); err != nil {
		t.Fatalf("UpdateWebAuthnCredential: %v", err)
	}
	got, _ = m.WebAuthnCredentialsByUser(ctx, "u1")
	if got[0].SignCount != 42 || string(got[0].Data) != `{"id":"c1","sc":42}` {
		t.Fatalf("after update = signcount %d data %s, want 42 + new data", got[0].SignCount, got[0].Data)
	}

	// A second user's credential cannot be deleted through u1.
	mkMFAUser(t, m, "u2")
	_ = m.AddWebAuthnCredential(ctx, mkCred("u2", "c2"))
	if removed, _ := m.DeleteWebAuthnCredential(ctx, "u1", "c2"); removed {
		t.Fatal("u1 removed u2's credential")
	}

	// Deleting the last factor turns MFA off.
	removed, err := m.DeleteWebAuthnCredential(ctx, "u1", "c1")
	if err != nil || !removed {
		t.Fatalf("DeleteWebAuthnCredential = %v,%v, want removed", removed, err)
	}
	if u, _ := m.UserByID(ctx, "u1"); u.MFAEnabled {
		t.Fatal("MFAEnabled still set after removing the only factor")
	}
	// Deleting an unknown credential reports not-found.
	if removed, _ := m.DeleteWebAuthnCredential(ctx, "u1", "nope"); removed {
		t.Fatal("delete of unknown credential reported removed")
	}
}

// TestMFAEnabledGeneralization covers the "at least one confirmed factor" rule
// across TOTP and passkeys: either factor keeps mfa_enabled on, and it only
// clears once the last factor is gone.
func TestMFAEnabledGeneralization(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	mkMFAUser(t, m, "u1")

	// Confirm a TOTP factor → enabled.
	_, hashes, _ := GenerateRecoveryCodes()
	_ = m.SetPendingTOTP(ctx, "u1", "SECRET")
	if err := m.ConfirmTOTP(ctx, "u1", hashes); err != nil {
		t.Fatalf("ConfirmTOTP: %v", err)
	}
	if u, _ := m.UserByID(ctx, "u1"); !u.MFAEnabled {
		t.Fatal("not enabled after TOTP confirm")
	}

	// Add a passkey → still enabled (now two factors coexist).
	_ = m.AddWebAuthnCredential(ctx, mkCred("u1", "c1"))
	if u, _ := m.UserByID(ctx, "u1"); !u.MFAEnabled {
		t.Fatal("not enabled with TOTP + passkey")
	}

	// Disable the TOTP factor → still enabled, because a passkey remains.
	if err := m.DisableMFA(ctx, "u1"); err != nil {
		t.Fatalf("DisableMFA: %v", err)
	}
	if _, err := m.TOTPSecret(ctx, "u1"); err != ErrMFANotEnrolled {
		t.Fatalf("TOTP secret after disable = %v, want cleared", err)
	}
	if u, _ := m.UserByID(ctx, "u1"); !u.MFAEnabled {
		t.Fatal("MFA turned off despite a remaining passkey")
	}

	// Remove the last passkey → now disabled.
	if _, err := m.DeleteWebAuthnCredential(ctx, "u1", "c1"); err != nil {
		t.Fatalf("delete last passkey: %v", err)
	}
	if u, _ := m.UserByID(ctx, "u1"); u.MFAEnabled {
		t.Fatal("MFA still on after the last factor was removed")
	}

	// And the reverse ordering: passkey first, then TOTP disable is a no-op on the
	// flag while the passkey stands.
	_ = m.AddWebAuthnCredential(ctx, mkCred("u1", "c2"))
	_ = m.SetPendingTOTP(ctx, "u1", "SECRET2")
	_, hashes2, _ := GenerateRecoveryCodes()
	_ = m.ConfirmTOTP(ctx, "u1", hashes2)
	if err := m.DisableMFA(ctx, "u1"); err != nil {
		t.Fatalf("DisableMFA #2: %v", err)
	}
	if u, _ := m.UserByID(ctx, "u1"); !u.MFAEnabled {
		t.Fatal("passkey should keep MFA on after TOTP is disabled")
	}
}

func TestWebAuthnSessionStore(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()

	// Missing key → not found.
	if _, err := m.WebAuthnSession(ctx, "reg:u1"); err != ErrWebAuthnSessionNotFound {
		t.Fatalf("missing session = %v, want ErrWebAuthnSessionNotFound", err)
	}

	// Live session round-trips.
	if err := m.SetWebAuthnSession(ctx, "reg:u1", []byte("challenge"), time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("SetWebAuthnSession: %v", err)
	}
	if got, err := m.WebAuthnSession(ctx, "reg:u1"); err != nil || string(got) != "challenge" {
		t.Fatalf("WebAuthnSession = %q,%v, want challenge", got, err)
	}

	// Expired session reads as not-found.
	_ = m.SetWebAuthnSession(ctx, "reg:u2", []byte("stale"), time.Now().Add(-time.Second))
	if _, err := m.WebAuthnSession(ctx, "reg:u2"); err != ErrWebAuthnSessionNotFound {
		t.Fatalf("expired session = %v, want ErrWebAuthnSessionNotFound", err)
	}

	// Delete consumes it.
	_ = m.DeleteWebAuthnSession(ctx, "reg:u1")
	if _, err := m.WebAuthnSession(ctx, "reg:u1"); err != ErrWebAuthnSessionNotFound {
		t.Fatalf("deleted session = %v, want ErrWebAuthnSessionNotFound", err)
	}
}
