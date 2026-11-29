package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"
)

// DefaultSessionTTL is the absolute lifetime cap of an issued session.
const DefaultSessionTTL = 30 * 24 * time.Hour

// DefaultIdleTTL expires a session that has gone unused for this long, even
// before its absolute DefaultSessionTTL. Fourteen days lets a normal user return
// after a break without re-login while bounding the window a stolen-but-idle
// token stays valid.
const DefaultIdleTTL = 14 * 24 * time.Hour

// sessionTouchInterval throttles last_seen_at writes: Verify only persists a new
// activity time once the recorded one is older than this, so a busy session
// costs at most one write per interval instead of one per request.
const sessionTouchInterval = time.Hour

// ErrSessionExpired is returned by Verify when a session exists but has passed
// its expiry.
var ErrSessionExpired = errors.New("session expired")

// Sessions issues, verifies, and revokes opaque login tokens. The plaintext
// token is returned to the caller once (to set as a cookie); only its SHA-256
// hash is persisted, so a leaked database cannot be used to mint sessions.
type Sessions struct {
	store   Store
	ttl     time.Duration
	idleTTL time.Duration
	now     func() time.Time // injectable for tests; nil means time.Now
}

// NewSessions returns a Sessions backed by store. A zero ttl uses
// DefaultSessionTTL; the idle timeout is always DefaultIdleTTL.
func NewSessions(store Store, ttl time.Duration) *Sessions {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	return &Sessions{store: store, ttl: ttl, idleTTL: DefaultIdleTTL}
}

func (s *Sessions) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Issue creates a session for userID and returns the plaintext opaque token.
// The token is unguessable (256 bits) and never stored; store keeps only its
// hash.
func (s *Sessions) Issue(ctx context.Context, userID string) (string, error) {
	return s.IssueVia(ctx, userID, "")
}

// IssueVia is Issue for a session an OAuth provider vouched for, which it records.
func (s *Sessions) IssueVia(ctx context.Context, userID, provider string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	now := s.clock()
	sess := Session{
		TokenHash:      hashToken(token),
		UserID:         userID,
		CreatedAt:      now,
		ExpiresAt:      now.Add(s.ttl),
		LastSeenAt:     now,
		SignInProvider: provider,
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return "", err
	}
	return token, nil
}

// Verify resolves a plaintext token to its user id. It returns
// ErrSessionNotFound for unknown or revoked tokens and ErrSessionExpired for a
// session past either its absolute expiry or its idle window. A live session's
// activity time is refreshed, throttled to at most one write per
// sessionTouchInterval.
func (s *Sessions) Verify(ctx context.Context, token string) (string, error) {
	hash := hashToken(token)
	sess, err := s.store.SessionByTokenHash(ctx, hash)
	if err != nil {
		return "", err
	}
	now := s.clock()
	if !now.Before(sess.ExpiresAt) {
		return "", ErrSessionExpired
	}
	// Idle timeout: unused for longer than idleTTL, even within the absolute cap.
	if now.Sub(sess.LastSeenAt) >= s.idleTTL {
		return "", ErrSessionExpired
	}
	// Refresh the idle clock, but only once the recorded activity is stale, not on
	// every request. A write failure must not fail an otherwise-valid session, so
	// it is best-effort.
	if now.Sub(sess.LastSeenAt) >= sessionTouchInterval {
		_ = s.store.TouchSession(ctx, hash, now)
	}
	return sess.UserID, nil
}

// IssueImpersonation mints a short-lived superadmin impersonation session. It
// acts as targetUserID (so the existing owner resolver scopes to the target) but
// records adminUserID as the real actor, and caps itself at ttl: both the
// absolute session expiry and the impersonation cap are set to ttl, so the whole
// session ends when the window closes. It returns the plaintext token to set on
// the same session cookie; there is no separate impersonation cookie.
func (s *Sessions) IssueImpersonation(ctx context.Context, targetUserID, adminUserID string, ttl time.Duration) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	now := s.clock()
	exp := now.Add(ttl)
	sess := Session{
		TokenHash:              hashToken(token),
		UserID:                 targetUserID,
		CreatedAt:              now,
		ExpiresAt:              exp,
		LastSeenAt:             now,
		ImpersonatorUserID:     &adminUserID,
		ImpersonationExpiresAt: &exp,
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return "", err
	}
	return token, nil
}

// Revoke deletes the session for token. Revoking an unknown token is a no-op.
func (s *Sessions) Revoke(ctx context.Context, token string) error {
	return s.store.DeleteSession(ctx, hashToken(token))
}

// newToken returns a URL-safe, unpadded, 256-bit random token.
func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken returns the hex SHA-256 of a token. Tokens are high-entropy, so a
// plain fast hash (not a password KDF) is the correct choice for lookup.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewUserID returns a random hex id suitable for a User.ID.
func NewUserID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
