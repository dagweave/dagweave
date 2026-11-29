package auth

import (
	"context"
	"time"
)

// Token time-to-live windows. Both links grant a way into the account (the reset
// link by rewriting the password, the verification link by signing its holder
// in), so they get the same hour: a credential that sits in a mailbox all day is
// a credential somebody else can find.
const (
	DefaultVerifyTTL = 1 * time.Hour
	DefaultResetTTL  = 1 * time.Hour
)

// GenerateToken returns a fresh opaque token (URL-safe, 256-bit) to place in an
// emailed link, alongside the SHA-256 hash to persist. Only the hash is stored,
// so a leaked database cannot reconstruct a live link, the same shape as
// sessions.
func GenerateToken() (plaintext, hash string, err error) {
	t, err := newToken()
	if err != nil {
		return "", "", err
	}
	return t, hashToken(t), nil
}

// HashToken returns the storage hash of a plaintext token, for looking one up on
// redemption.
func HashToken(token string) string { return hashToken(token) }

// Both stores have to satisfy this at compile time, because main only checks at
// run time, with a comma-ok that falls through in silence. A store that stopped
// implementing the interface would leave verification switched off, so password
// login would reopen to unverified accounts and the enumeration oracle would
// come back.
var (
	_ VerificationStore = (*MemoryStore)(nil)
	_ VerificationStore = (*PostgresStore)(nil)
)

// VerificationStore is the optional persistence seam for email verification and
// password reset. It is separate from the core Store, like
// TeamStore, so the base contract stays lean and the feature is inert until
// wired. Both the Memory and Postgres auth stores implement it, so main type-
// asserts it when EMAIL_VERIFICATION_ENABLED is on.
type VerificationStore interface {
	// CreateToken persists a verification or reset token.
	CreateToken(ctx context.Context, t UserToken) error
	// TokenByHash returns the token for a storage hash, or ErrTokenNotFound. It
	// returns ErrTokenExpired / ErrTokenUsed for a token that exists but is no
	// longer redeemable.
	TokenByHash(ctx context.Context, hash string) (UserToken, error)
	// UseToken marks a token spent (sets used_at). Redeeming an unknown or
	// already-used token is a no-op.
	UseToken(ctx context.Context, hash string) error
	// ConsumeToken spends a token of kind and returns it, in one step that no
	// concurrent caller can also win. TokenByHash followed by UseToken leaves a
	// gap two requests can both pass, which is survivable when the prize is a flag
	// but not when it is a session. Anything not redeemable right now (unknown,
	// wrong kind, expired, already spent) comes back as ErrTokenNotFound, so a
	// caller cannot tell which.
	ConsumeToken(ctx context.Context, hash, kind string) (UserToken, error)
	// InvalidateUserTokens spends every unused token of kind a user holds. Called
	// before minting a replacement, so a mailbox holds at most one working link
	// and the newest mail is always the live one.
	InvalidateUserTokens(ctx context.Context, userID, kind string) error
	// SetEmailVerified flips a user's email_verified to true.
	SetEmailVerified(ctx context.Context, userID string) error
	// UpdatePassword replaces a user's password hash (password reset).
	UpdatePassword(ctx context.Context, userID, passwordHash string) error
	// DeleteUserSessions revokes every session a user holds. Called after a
	// password reset so a leaked session cannot outlive the credential change.
	DeleteUserSessions(ctx context.Context, userID string) error
}
