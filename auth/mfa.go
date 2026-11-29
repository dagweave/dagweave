package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// RecoveryCodeCount is how many single-use recovery codes are minted at a
// successful enrollment. Shown to the user once; only their hashes are stored.
const RecoveryCodeCount = 10

// DefaultMFATokenTTL bounds the pending-MFA step-up window: after a password
// login for an MFA-enabled user, the client has this long to submit a code.
const DefaultMFATokenTTL = 5 * time.Minute

// MFAMaxAttempts is the hard cap on failed code submissions against one pending
// step-up token before it is destroyed. A 6-digit TOTP is brute-forceable, so a
// low cap plus the request throttle is what keeps the second factor meaningful.
const MFAMaxAttempts = 5

// MFAAccountMaxAttempts caps failed step-ups per account across every pending
// token and every factor. MFAMaxAttempts alone resets whenever another token is
// minted, which one password login does: totp.Validate accepts 3 of 10^6 codes at
// any instant, and the throttles left room for order 10^5 guesses a day. Ten an hour
// is 240 a day, which moves the expected hit from days to years.
const MFAAccountMaxAttempts = 10

// MFAAccountWindow is how long one failed step-up keeps counting against the
// account. The count decays instead of latching, so a password holder cannot pin
// the owner out of their own second factor for ever. Their way out is to change
// the password: there is no step-up to reach without one.
const MFAAccountWindow = time.Hour

// MFAToken is a short-lived, single-use pending step-up token. Like a session,
// only the SHA-256 hash of the opaque token is stored; the plaintext is returned
// to the client once, in the login response, and posted back to complete sign-in.
type MFAToken struct {
	TokenHash string
	UserID    string
	CreatedAt time.Time
	ExpiresAt time.Time
	Attempts  int
}

// MFAStore is the optional persistence seam for app-based (TOTP) multi-factor auth.
// Like VerificationStore it is separate from the core Store, so the feature is inert
// until wired. Both auth stores implement it, and main type-asserts it when
// MFA_ENABLED is on. The TOTP secret must be readable to validate codes, so unlike the
// hashed tokens it is stored in the clear in a dedicated column and never returned to
// the client after enrollment.
type MFAStore interface {
	// SetPendingTOTP stores (replacing any prior) an unconfirmed enrollment
	// secret for a user.
	SetPendingTOTP(ctx context.Context, userID, secret string) error
	// PendingTOTP returns the user's unconfirmed enrollment secret, or
	// ErrMFAPendingNotFound.
	PendingTOTP(ctx context.Context, userID string) (string, error)
	// ConfirmTOTP promotes the pending secret to the confirmed secret, flips the
	// user's mfa_enabled to true, and installs the given recovery-code hashes as
	// the user's fresh single-use set, atomically. It returns
	// ErrMFAPendingNotFound if there is no pending secret to confirm.
	ConfirmTOTP(ctx context.Context, userID string, recoveryHashes []string) error
	// TOTPSecret returns the user's confirmed secret, or ErrMFANotEnrolled.
	TOTPSecret(ctx context.Context, userID string) (string, error)
	// DisableMFA clears the confirmed and pending secret, flips mfa_enabled to
	// false, and deletes every recovery code the user holds.
	DisableMFA(ctx context.Context, userID string) error
	// CountMFAEnrolledUsers is how many users hold a confirmed second factor.
	CountMFAEnrolledUsers(ctx context.Context) (int, error)
	// UseRecoveryCode consumes a single unused recovery code by hash for a user,
	// returning true if one was found and marked used, false otherwise.
	UseRecoveryCode(ctx context.Context, userID, codeHash string) (bool, error)

	// CreateMFAToken persists a pending step-up token.
	CreateMFAToken(ctx context.Context, t MFAToken) error
	// MFATokenByHash returns a live pending token, or ErrMFATokenNotFound for an
	// unknown or expired one.
	MFATokenByHash(ctx context.Context, hash string) (MFAToken, error)
	// DeleteMFAToken removes a pending token (consumed on success, or destroyed
	// once its failed-attempt cap is hit).
	DeleteMFAToken(ctx context.Context, hash string) error
	// IncMFATokenAttempts increments and returns the failed-attempt count for a
	// pending token. Returns ErrMFATokenNotFound for an unknown token.
	IncMFATokenAttempts(ctx context.Context, hash string) (int, error)

	// FailedStepUps returns how many step-ups the account has failed inside
	// window, counting every pending token and every factor together. Failures
	// older than window are not counted.
	FailedStepUps(ctx context.Context, userID string, window time.Duration) (int, error)
	// RecordFailedStepUp charges one failed step-up to the account and returns
	// the running count inside window, restarting at 1 when the previous failure
	// has already aged out.
	RecordFailedStepUp(ctx context.Context, userID string, window time.Duration) (int, error)
	// ChargeFailedStepUp charges one failed step-up against the account, unless the
	// account is already at or over max inside window, in which case it leaves the row
	// untouched, no increment and no timestamp change, and reports charged false. That
	// way a refused guess does not push the lockout forward. It returns the resulting count.
	ChargeFailedStepUp(ctx context.Context, userID string, window time.Duration, max int) (count int, charged bool, err error)
	// ClearFailedStepUps zeroes the account's count, as the window running out would.
	ClearFailedStepUps(ctx context.Context, userID string) error
	// RefundFailedStepUp hands back one charge, the one a proven factor spent, and leaves the timestamp alone.
	RefundFailedStepUp(ctx context.Context, userID string) error

	// --- Passkeys / WebAuthn -----------------------
	// A registered passkey is a second factor alongside TOTP: it counts toward
	// mfa_enabled ("has at least 1 confirmed factor") and is usable at the same login
	// step-up. The store owns the mfa_enabled bookkeeping: adding a passkey flips
	// it true, and removing a factor recomputes it from what remains.

	// WebAuthnCredentialsByUser returns every passkey registered by a user (an
	// empty slice, not an error, when they have none).
	WebAuthnCredentialsByUser(ctx context.Context, userID string) ([]WebAuthnCredential, error)
	// AddWebAuthnCredential persists a newly-registered passkey and flips the
	// user's mfa_enabled to true (a factor was added).
	AddWebAuthnCredential(ctx context.Context, c WebAuthnCredential) error
	// UpdateWebAuthnCredential rewrites the mutable fields of a stored passkey
	// (the signature counter and the refreshed serialized record) after a
	// successful assertion, so clone detection stays meaningful. UVEvidence is
	// not one of them: the serialized record carries the last assertion's flags
	// and would otherwise drag the registration's claim along with it.
	UpdateWebAuthnCredential(ctx context.Context, c WebAuthnCredential) error
	// DeleteWebAuthnCredential removes one passkey owned by userID and recomputes
	// mfa_enabled from the user's remaining factors (a confirmed TOTP or any other
	// passkey). It returns false when the credential was not found for the user.
	DeleteWebAuthnCredential(ctx context.Context, userID, credentialID string) (bool, error)

	// SetWebAuthnSession stores (replacing any prior) the in-flight ceremony
	// challenge for a key ("reg:<userID>" or "login:<pendingTokenHash>").
	SetWebAuthnSession(ctx context.Context, key string, data []byte, expiresAt time.Time) error
	// WebAuthnSession returns a live stored challenge, or ErrWebAuthnSessionNotFound
	// for an unknown or expired one.
	WebAuthnSession(ctx context.Context, key string) ([]byte, error)
	// DeleteWebAuthnSession removes a stored challenge (consumed once a ceremony
	// finishes).
	DeleteWebAuthnSession(ctx context.Context, key string) error
}

// Both stores satisfy MFAStore. A drift here does not disable a route, it disables
// the step-up: mfaOn goes false and a user who enrolled a second factor logs in on
// their password alone, with nothing said anywhere.
var (
	_ MFAStore = (*MemoryStore)(nil)
	_ MFAStore = (*PostgresStore)(nil)
)

// WebAuthnCredential is one registered passkey. CredentialID is the base64url of
// the raw WebAuthn credential ID (the unique lookup key). The scalar fields are
// projections for lookup and display; Data is the full serialized go-webauthn
// Credential (JSON), the authoritative record the library needs to verify an
// assertion. It carries the backup-eligibility flags and transports a login
// re-checks, which the scalar columns alone would drop. Name is the user-facing
// label; SignCount is refreshed on every successful login. UVEvidence is written
// once at registration and never rewritten, unlike the flags inside Data.
type WebAuthnCredential struct {
	CredentialID    string
	UserID          string
	PublicKey       []byte
	AttestationType string
	AAGUID          []byte
	SignCount       uint32
	Name            string
	CreatedAt       time.Time
	Data            []byte
	UVEvidence      string
}

// The two ways a stored passkey can claim it verifies its holder, and they are not
// the same claim. UVEvidenceRequired is user verification the registration ceremony
// demanded and the library refused the credential without. UVEvidenceObserved is
// user verification an authenticator volunteered while the server asked for nothing,
// which is what older passkeys carry. Empty is neither.
const (
	UVEvidenceRequired = "required"
	UVEvidenceObserved = "observed"
)

// GenerateRecoveryCodes returns RecoveryCodeCount fresh recovery codes: the
// plaintext codes to show the user once, and their SHA-256 hashes to persist.
// Only the hashes are ever stored, so a leaked database cannot reconstruct a live
// code, the same shape as sessions and verification tokens.
func GenerateRecoveryCodes() (plaintext, hashes []string, err error) {
	plaintext = make([]string, RecoveryCodeCount)
	hashes = make([]string, RecoveryCodeCount)
	for i := range plaintext {
		code, err := newRecoveryCode()
		if err != nil {
			return nil, nil, err
		}
		plaintext[i] = code
		hashes[i] = HashRecoveryCode(code)
	}
	return plaintext, hashes, nil
}

// newRecoveryCode returns one URL-safe base32 recovery code (~50 bits), a length
// that is comfortable to type once from a printout while staying infeasible to
// guess.
func newRecoveryCode() (string, error) {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

// HashRecoveryCode returns the storage hash of a recovery code, for looking one
// up on redemption. Recovery codes are high-entropy, so a plain fast hash (not a
// password KDF) is enough, matching sessions/tokens.
func HashRecoveryCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// GenerateMFAToken returns a fresh opaque pending-MFA token plus its SHA-256 hash
// to persist. Only the hash is stored, mirroring sessions and verification
// tokens.
func GenerateMFAToken() (plaintext, hash string, err error) {
	t, err := newToken()
	if err != nil {
		return "", "", err
	}
	return t, hashToken(t), nil
}

// --- Memory twin ---------------------------------------------------------

// mfaTOTP is one user's TOTP secret state in the in-memory store.
type mfaTOTP struct {
	secret      string // confirmed factor; empty until enrollment is confirmed
	pending     string // unconfirmed enrollment secret; empty once promoted
	confirmedAt *time.Time
}

// mfaRecovery is one single-use recovery code in the in-memory store.
type mfaRecovery struct {
	userID string
	usedAt *time.Time
}

// mfaStepUpFailures is one account's rolling failed-step-up count, the memory
// twin of users.mfa_failed_attempts / users.mfa_failed_at.
type mfaStepUpFailures struct {
	count int
	last  time.Time
}

func (m *MemoryStore) SetPendingTOTP(_ context.Context, userID, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.totp[userID]
	if t == nil {
		t = &mfaTOTP{}
		m.totp[userID] = t
	}
	t.pending = secret
	return nil
}

func (m *MemoryStore) PendingTOTP(_ context.Context, userID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t := m.totp[userID]
	if t == nil || t.pending == "" {
		return "", ErrMFAPendingNotFound
	}
	return t.pending, nil
}

func (m *MemoryStore) ConfirmTOTP(_ context.Context, userID string, recoveryHashes []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.totp[userID]
	if t == nil || t.pending == "" {
		return ErrMFAPendingNotFound
	}
	now := time.Now()
	t.secret = t.pending
	t.pending = ""
	t.confirmedAt = &now
	u, ok := m.users[userID]
	if !ok {
		return ErrUserNotFound
	}
	u.MFAEnabled = true
	m.users[userID] = u
	// Replace the recovery-code set with the fresh batch.
	for h, rc := range m.recovery {
		if rc.userID == userID {
			delete(m.recovery, h)
		}
	}
	for _, h := range recoveryHashes {
		m.recovery[h] = &mfaRecovery{userID: userID}
	}
	return nil
}

func (m *MemoryStore) TOTPSecret(_ context.Context, userID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t := m.totp[userID]
	if t == nil || t.secret == "" {
		return "", ErrMFANotEnrolled
	}
	return t.secret, nil
}

func (m *MemoryStore) DisableMFA(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.totp, userID)
	for h, rc := range m.recovery {
		if rc.userID == userID {
			delete(m.recovery, h)
		}
	}
	// Removing the TOTP factor only turns MFA off if no passkey remains: a user
	// with a registered passkey still has a confirmed second factor.
	m.recomputeMFAEnabledLocked(userID)
	return nil
}

func (m *MemoryStore) CountMFAEnrolledUsers(context.Context) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, u := range m.users {
		if u.MFAEnabled {
			n++
		}
	}
	return n, nil
}

// recomputeMFAEnabledLocked sets users.mfa_enabled to reflect whether the user
// still holds any confirmed factor (a confirmed TOTP secret or at least one
// passkey). The caller must hold m.mu.
func (m *MemoryStore) recomputeMFAEnabledLocked(userID string) {
	u, ok := m.users[userID]
	if !ok {
		return
	}
	has := false
	if t := m.totp[userID]; t != nil && t.secret != "" {
		has = true
	}
	if !has {
		for _, c := range m.webauthnCreds {
			if c.UserID == userID {
				has = true
				break
			}
		}
	}
	u.MFAEnabled = has
	m.users[userID] = u
}

func (m *MemoryStore) UseRecoveryCode(_ context.Context, userID, codeHash string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rc, ok := m.recovery[codeHash]
	if !ok || rc.userID != userID || rc.usedAt != nil {
		return false, nil
	}
	now := time.Now()
	rc.usedAt = &now
	return true, nil
}

func (m *MemoryStore) CreateMFAToken(_ context.Context, t MFAToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mfaTokens[t.TokenHash] = t
	return nil
}

func (m *MemoryStore) MFATokenByHash(_ context.Context, hash string) (MFAToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.mfaTokens[hash]
	if !ok {
		return MFAToken{}, ErrMFATokenNotFound
	}
	if !time.Now().Before(t.ExpiresAt) {
		return MFAToken{}, ErrMFATokenNotFound
	}
	return t, nil
}

func (m *MemoryStore) DeleteMFAToken(_ context.Context, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.mfaTokens, hash)
	return nil
}

func (m *MemoryStore) IncMFATokenAttempts(_ context.Context, hash string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.mfaTokens[hash]
	if !ok {
		return 0, ErrMFATokenNotFound
	}
	t.Attempts++
	m.mfaTokens[hash] = t
	return t.Attempts, nil
}

func (m *MemoryStore) FailedStepUps(_ context.Context, userID string, window time.Duration) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	f, ok := m.stepUpFails[userID]
	if !ok || m.clock().Sub(f.last) >= window {
		return 0, nil
	}
	return f.count, nil
}

func (m *MemoryStore) RecordFailedStepUp(_ context.Context, userID string, window time.Duration) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	f, ok := m.stepUpFails[userID]
	if !ok || now.Sub(f.last) >= window {
		f = mfaStepUpFailures{}
	}
	f.count++
	f.last = now
	m.stepUpFails[userID] = f
	return f.count, nil
}

func (m *MemoryStore) ChargeFailedStepUp(_ context.Context, userID string, window time.Duration, max int) (int, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	f, ok := m.stepUpFails[userID]
	if !ok || now.Sub(f.last) >= window {
		f = mfaStepUpFailures{}
	}
	if f.count >= max {
		// Already at the cap inside the window: leave it untouched so a refused guess does not extend the lockout.
		return f.count, false, nil
	}
	f.count++
	f.last = now
	m.stepUpFails[userID] = f
	return f.count, true, nil
}

func (m *MemoryStore) ClearFailedStepUps(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.stepUpFails, userID)
	return nil
}

func (m *MemoryStore) RefundFailedStepUp(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f, ok := m.stepUpFails[userID]; ok && f.count > 0 {
		f.count--
		m.stepUpFails[userID] = f
	}
	return nil
}

func (m *MemoryStore) WebAuthnCredentialsByUser(_ context.Context, userID string) ([]WebAuthnCredential, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []WebAuthnCredential{}
	for _, c := range m.webauthnCreds {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *MemoryStore) AddWebAuthnCredential(_ context.Context, c WebAuthnCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.webauthnCreds[c.CredentialID] = c
	// A newly-registered passkey is a confirmed factor.
	if u, ok := m.users[c.UserID]; ok {
		u.MFAEnabled = true
		m.users[c.UserID] = u
	}
	return nil
}

func (m *MemoryStore) UpdateWebAuthnCredential(_ context.Context, c WebAuthnCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.webauthnCreds[c.CredentialID]
	if !ok || existing.UserID != c.UserID {
		return nil
	}
	existing.SignCount = c.SignCount
	existing.Data = c.Data
	m.webauthnCreds[c.CredentialID] = existing
	return nil
}

func (m *MemoryStore) DeleteWebAuthnCredential(_ context.Context, userID, credentialID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.webauthnCreds[credentialID]
	if !ok || c.UserID != userID {
		return false, nil
	}
	delete(m.webauthnCreds, credentialID)
	// Dropping a passkey only turns MFA off if no other factor remains.
	m.recomputeMFAEnabledLocked(userID)
	return true, nil
}

func (m *MemoryStore) SetWebAuthnSession(_ context.Context, key string, data []byte, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.webauthnSessions[key] = webauthnSession{data: data, expiresAt: expiresAt}
	return nil
}

func (m *MemoryStore) WebAuthnSession(_ context.Context, key string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.webauthnSessions[key]
	if !ok || !time.Now().Before(s.expiresAt) {
		return nil, ErrWebAuthnSessionNotFound
	}
	return s.data, nil
}

func (m *MemoryStore) DeleteWebAuthnSession(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.webauthnSessions, key)
	return nil
}

// --- Postgres twin -------------------------------------------------------

func (p *PostgresStore) SetPendingTOTP(ctx context.Context, userID, secret string) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO mfa_totp (user_id, pending_secret) VALUES ($1, $2)
		 ON CONFLICT (user_id) DO UPDATE SET pending_secret = EXCLUDED.pending_secret`,
		userID, secret)
	return err
}

func (p *PostgresStore) PendingTOTP(ctx context.Context, userID string) (string, error) {
	var secret *string
	err := p.pool.QueryRow(ctx,
		`SELECT pending_secret FROM mfa_totp WHERE user_id = $1`, userID).Scan(&secret)
	if errors.Is(err, pgx.ErrNoRows) || secret == nil || *secret == "" {
		return "", ErrMFAPendingNotFound
	}
	if err != nil {
		return "", err
	}
	return *secret, nil
}

func (p *PostgresStore) ConfirmTOTP(ctx context.Context, userID string, recoveryHashes []string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var pending *string
	err = tx.QueryRow(ctx,
		`SELECT pending_secret FROM mfa_totp WHERE user_id = $1`, userID).Scan(&pending)
	if errors.Is(err, pgx.ErrNoRows) || pending == nil || *pending == "" {
		return ErrMFAPendingNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE mfa_totp SET secret = pending_secret, pending_secret = NULL, confirmed_at = now()
		 WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET mfa_enabled = true WHERE id = $1`, userID); err != nil {
		return err
	}
	// Replace the recovery-code set with the fresh batch.
	if _, err := tx.Exec(ctx, `DELETE FROM mfa_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, h := range recoveryHashes {
		if _, err := tx.Exec(ctx,
			`INSERT INTO mfa_recovery_codes (code_hash, user_id) VALUES ($1, $2)`, h, userID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) TOTPSecret(ctx context.Context, userID string) (string, error) {
	var secret *string
	err := p.pool.QueryRow(ctx,
		`SELECT secret FROM mfa_totp WHERE user_id = $1`, userID).Scan(&secret)
	// err first: a Scan that failed leaves secret nil as well.
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if err != nil || secret == nil || *secret == "" {
		return "", ErrMFANotEnrolled
	}
	return *secret, nil
}

func (p *PostgresStore) DisableMFA(ctx context.Context, userID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM mfa_totp WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM mfa_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	// Removing the TOTP factor only turns MFA off if no passkey remains: recompute
	// mfa_enabled from the user's surviving factors rather than hard-clearing it.
	if err := recomputeMFAEnabledTx(ctx, tx, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) CountMFAEnrolledUsers(ctx context.Context) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE mfa_enabled`).Scan(&n)
	return n, err
}

// pgExecer is the subset of a pgx tx/pool the recompute helper needs.
type pgExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// recomputeMFAEnabledTx sets users.mfa_enabled to reflect whether the user still
// holds any confirmed factor: a confirmed TOTP secret or at least one registered passkey.
func recomputeMFAEnabledTx(ctx context.Context, q pgExecer, userID string) error {
	var has bool
	err := q.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM mfa_totp WHERE user_id = $1 AND secret IS NOT NULL AND secret <> '')
		     OR EXISTS (SELECT 1 FROM webauthn_credentials WHERE user_id = $1)`, userID).Scan(&has)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE users SET mfa_enabled = $2 WHERE id = $1`, userID, has)
	return err
}

func (p *PostgresStore) UseRecoveryCode(ctx context.Context, userID, codeHash string) (bool, error) {
	tag, err := p.pool.Exec(ctx,
		`UPDATE mfa_recovery_codes SET used_at = now()
		 WHERE code_hash = $1 AND user_id = $2 AND used_at IS NULL`, codeHash, userID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *PostgresStore) CreateMFAToken(ctx context.Context, t MFAToken) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO mfa_pending_tokens (token_hash, user_id, created_at, expires_at, attempts)
		 VALUES ($1, $2, $3, $4, $5)`,
		t.TokenHash, t.UserID, t.CreatedAt, t.ExpiresAt, t.Attempts)
	return err
}

func (p *PostgresStore) MFATokenByHash(ctx context.Context, hash string) (MFAToken, error) {
	var t MFAToken
	err := p.pool.QueryRow(ctx,
		`SELECT token_hash, user_id, created_at, expires_at, attempts
		 FROM mfa_pending_tokens WHERE token_hash = $1`, hash).
		Scan(&t.TokenHash, &t.UserID, &t.CreatedAt, &t.ExpiresAt, &t.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return MFAToken{}, ErrMFATokenNotFound
	}
	if err != nil {
		return MFAToken{}, err
	}
	if !time.Now().Before(t.ExpiresAt) {
		return MFAToken{}, ErrMFATokenNotFound
	}
	return t, nil
}

func (p *PostgresStore) DeleteMFAToken(ctx context.Context, hash string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM mfa_pending_tokens WHERE token_hash = $1`, hash)
	return err
}

func (p *PostgresStore) IncMFATokenAttempts(ctx context.Context, hash string) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx,
		`UPDATE mfa_pending_tokens SET attempts = attempts + 1 WHERE token_hash = $1
		 RETURNING attempts`, hash).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrMFATokenNotFound
	}
	return n, err
}

func (p *PostgresStore) FailedStepUps(ctx context.Context, userID string, window time.Duration) (int, error) {
	var n int
	// A backfilled row has mfa_failed_at NULL, and NULL > anything is NULL, so ELSE takes it.
	err := p.pool.QueryRow(ctx,
		`SELECT CASE WHEN mfa_failed_at > $2 THEN mfa_failed_attempts ELSE 0 END
		 FROM users WHERE id = $1`, userID, time.Now().Add(-window)).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrUserNotFound
	}
	return n, err
}

func (p *PostgresStore) RecordFailedStepUp(ctx context.Context, userID string, window time.Duration) (int, error) {
	now := time.Now()
	var n int
	err := p.pool.QueryRow(ctx,
		`UPDATE users
		    SET mfa_failed_attempts = CASE WHEN mfa_failed_at > $2 THEN mfa_failed_attempts + 1 ELSE 1 END,
		        mfa_failed_at = $3
		  WHERE id = $1
		  RETURNING mfa_failed_attempts`,
		userID, now.Add(-window), now).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrUserNotFound
	}
	return n, err
}

func (p *PostgresStore) ChargeFailedStepUp(ctx context.Context, userID string, window time.Duration, max int) (int, bool, error) {
	now := time.Now()
	var n int
	// The WHERE skips a row already at the cap inside the window, so a refused guess neither counts nor moves it.
	err := p.pool.QueryRow(ctx,
		`UPDATE users
		    SET mfa_failed_attempts = CASE WHEN mfa_failed_at > $2 THEN mfa_failed_attempts + 1 ELSE 1 END,
		        mfa_failed_at = $3
		  WHERE id = $1 AND (mfa_failed_at IS NULL OR mfa_failed_at <= $2 OR mfa_failed_attempts < $4)
		  RETURNING mfa_failed_attempts`,
		userID, now.Add(-window), now, max).Scan(&n)
	if err == nil {
		return n, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, false, err
	}
	// No row charged: the account is at the cap, or there is no such user.
	err = p.pool.QueryRow(ctx, `SELECT mfa_failed_attempts FROM users WHERE id = $1`, userID).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, ErrUserNotFound
	}
	if err != nil {
		return 0, false, err
	}
	return n, false, nil
}

func (p *PostgresStore) ClearFailedStepUps(ctx context.Context, userID string) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE users SET mfa_failed_attempts = 0, mfa_failed_at = NULL WHERE id = $1`, userID)
	return err
}

func (p *PostgresStore) RefundFailedStepUp(ctx context.Context, userID string) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE users SET mfa_failed_attempts = GREATEST(mfa_failed_attempts - 1, 0) WHERE id = $1`, userID)
	return err
}

func (p *PostgresStore) WebAuthnCredentialsByUser(ctx context.Context, userID string) ([]WebAuthnCredential, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT credential_id, user_id, public_key, attestation_type, aaguid, sign_count, name, created_at, credential, uv_evidence
		 FROM webauthn_credentials WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebAuthnCredential{}
	for rows.Next() {
		var c WebAuthnCredential
		var signCount int64
		if err := rows.Scan(&c.CredentialID, &c.UserID, &c.PublicKey, &c.AttestationType,
			&c.AAGUID, &signCount, &c.Name, &c.CreatedAt, &c.Data, &c.UVEvidence); err != nil {
			return nil, err
		}
		c.SignCount = uint32(signCount)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *PostgresStore) AddWebAuthnCredential(ctx context.Context, c WebAuthnCredential) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`INSERT INTO webauthn_credentials
		   (credential_id, user_id, public_key, attestation_type, aaguid, sign_count, name, credential, created_at, uv_evidence)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		c.CredentialID, c.UserID, c.PublicKey, c.AttestationType, c.AAGUID,
		int64(c.SignCount), c.Name, c.Data, c.CreatedAt, c.UVEvidence); err != nil {
		return err
	}
	// A newly-registered passkey is a confirmed factor.
	if _, err := tx.Exec(ctx, `UPDATE users SET mfa_enabled = true WHERE id = $1`, c.UserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) UpdateWebAuthnCredential(ctx context.Context, c WebAuthnCredential) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE webauthn_credentials SET sign_count = $3, credential = $4
		 WHERE credential_id = $1 AND user_id = $2`,
		c.CredentialID, c.UserID, int64(c.SignCount), c.Data)
	return err
}

func (p *PostgresStore) DeleteWebAuthnCredential(ctx context.Context, userID, credentialID string) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx,
		`DELETE FROM webauthn_credentials WHERE credential_id = $1 AND user_id = $2`, credentialID, userID)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	// Dropping a passkey only turns MFA off if no other factor remains.
	if err := recomputeMFAEnabledTx(ctx, tx, userID); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (p *PostgresStore) SetWebAuthnSession(ctx context.Context, key string, data []byte, expiresAt time.Time) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO webauthn_sessions (session_key, data, expires_at) VALUES ($1, $2, $3)
		 ON CONFLICT (session_key) DO UPDATE SET data = EXCLUDED.data, expires_at = EXCLUDED.expires_at`,
		key, string(data), expiresAt)
	return err
}

func (p *PostgresStore) WebAuthnSession(ctx context.Context, key string) ([]byte, error) {
	var data string
	var expiresAt time.Time
	err := p.pool.QueryRow(ctx,
		`SELECT data, expires_at FROM webauthn_sessions WHERE session_key = $1`, key).Scan(&data, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrWebAuthnSessionNotFound
	}
	if err != nil {
		return nil, err
	}
	if !time.Now().Before(expiresAt) {
		return nil, ErrWebAuthnSessionNotFound
	}
	return []byte(data), nil
}

func (p *PostgresStore) DeleteWebAuthnSession(ctx context.Context, key string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM webauthn_sessions WHERE session_key = $1`, key)
	return err
}
