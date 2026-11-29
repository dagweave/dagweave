package auth

import (
	"context"
	"errors"
	"testing"
)

func TestLinkOrCreateOAuthUser(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()

	// A new GitHub identity creates an OAuth-only account.
	u1, created, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-123", "octo@example.com")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !created {
		t.Fatal("the call that minted the account reported created=false, so the signup it is cannot be recorded as one")
	}
	if got, err := st.UserByIdentity(ctx, ProviderGitHub, "gh-123"); err != nil || got.ID != u1.ID {
		t.Fatalf("the identity does not resolve to the account it just made: %+v, %v", got, err)
	}
	if u1.PasswordHash != "" {
		t.Fatalf("oauth account should have no password, got %q", u1.PasswordHash)
	}

	// The same identity resolves to the same account, not a new one.
	u2, created, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-123", "octo@example.com")
	if err != nil {
		t.Fatalf("relookup: %v", err)
	}
	if u2.ID != u1.ID {
		t.Fatalf("second call created a new account: %s vs %s", u2.ID, u1.ID)
	}
	if created {
		t.Fatal("a returning sign-in reported created=true, which records a second signup for one account")
	}

	// A GitHub login whose email matches an existing password account links to it.
	if err := st.CreateUser(ctx, User{ID: "pw-1", Email: "dev@example.com", PasswordHash: "x"}); err != nil {
		t.Fatalf("seed password user: %v", err)
	}
	u3, created, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-999", "dev@example.com")
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if u3.ID != "pw-1" {
		t.Fatalf("did not link to the existing email account: got %s", u3.ID)
	}
	if created {
		t.Fatal("linking onto an account somebody already had reported created=true, which records a signup for an account that predates this call")
	}

	// An empty GitHub id is rejected.
	if _, _, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "", "x@example.com"); err == nil {
		t.Fatal("empty github id should error")
	}
}

// TestLinkGitHubWritesTheLinkAndConfirmsTheAddress holds the two halves of the
// ErrEmailTaken branch together. The link must be written, so the next sign-in
// resolves by github id instead of hitting ErrEmailTaken again. The address is
// confirmed too, because GitHub only returns a primary-verified address.
func TestLinkGitHubWritesTheLinkAndConfirmsTheAddress(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	if err := st.CreateUser(ctx, User{ID: "pw-1", Email: "dev@example.com", PasswordHash: "x"}); err != nil {
		t.Fatalf("seed the password account: %v", err)
	}

	u, _, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-42", "dev@example.com")
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if u.ID != "pw-1" {
		t.Fatalf("signed in to %s rather than the account that owns the address", u.ID)
	}
	if got, err := st.UserByIdentity(ctx, ProviderGitHub, "gh-42"); err != nil || got.ID != "pw-1" {
		t.Fatalf("the link was not written, so the next sign-in takes this same branch again: %+v, %v", got, err)
	}
	if !u.EmailVerified {
		t.Fatal("linking left the address unconfirmed; GitHub only returns a primary-verified address, and that is the same attestation that mints a fresh GitHub account verified, so refusing it here leaves somebody GitHub has vouched for stuck behind the onboarding gate")
	}

	// The state transition: the second sign-in resolves by id, not by the taken email.
	again, _, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-42", "dev@example.com")
	if err != nil {
		t.Fatalf("second sign-in: %v", err)
	}
	if again.ID != "pw-1" {
		t.Fatalf("second sign-in landed on %s", again.ID)
	}
	if !again.EmailVerified {
		t.Fatal("the second sign-in lost the confirmation the first one wrote; it resolves by id and never reaches the link path, so nothing should be able to take it back")
	}
	if _, err := st.UserByIdentity(ctx, ProviderGitHub, "gh-42"); err != nil {
		t.Fatalf("UserByIdentity still misses after a link: %v", err)
	}

	// Two GitHub accounts on one address: the link that is already there stands.
	if err := st.CreateUser(ctx, User{ID: "pw-2", Email: "two@example.com", PasswordHash: "x"}); err != nil {
		t.Fatalf("seed the linked account: %v", err)
	}
	if err := st.LinkIdentity(ctx, "pw-2", ProviderGitHub, "gh-first"); err != nil {
		t.Fatalf("seed the first link: %v", err)
	}
	if _, _, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-second", "two@example.com"); err != nil {
		t.Fatalf("link a second identity: %v", err)
	}
	if got, err := st.UserByIdentity(ctx, ProviderGitHub, "gh-first"); err != nil || got.ID != "pw-2" {
		t.Fatalf("a second GitHub account overwrote the first one's link: %+v, %v", got, err)
	}
	if _, err := st.UserByIdentity(ctx, ProviderGitHub, "gh-second"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("the second GitHub account got a link on an account that already had one: %v", err)
	}
}

// TestLinkGitHubRequiresVerifiedEmail: an empty email (the provider returns ""
// when GitHub has no primary-verified address) must not create or link an
// account, or an unverified/spoofed email could take over a password
// account, and empty-email accounts would collide. A returning GitHub user,
// already linked by id, still signs in with no email.
func TestLinkGitHubRequiresVerifiedEmail(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()

	// New identity + no verified email is refused, with a sentinel the API can answer with 400.
	if _, _, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-new", ""); !errors.Is(err, ErrOAuthEmailUnverified) {
		t.Fatalf("empty email should refuse to create a new account with ErrOAuthEmailUnverified: %v", err)
	}

	// A returning identity resolves by github id even with no email.
	seeded, _, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-seen", "seen@example.com")
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	got, _, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "gh-seen", "")
	if err != nil {
		t.Fatalf("returning user with empty email should still sign in: %v", err)
	}
	if got.ID != seeded.ID {
		t.Fatalf("returning user resolved to a different account: %s vs %s", got.ID, seeded.ID)
	}
}
