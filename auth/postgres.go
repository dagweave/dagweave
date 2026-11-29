package auth

import (
	"context"
	"errors"
	"time"

	"github.com/dagweave/dagweave/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// uniqueViolation is the SQLSTATE Postgres returns for a unique-constraint
// breach, used to map a duplicate email onto ErrEmailTaken.
const uniqueViolation = "23505"

// foreignKeyViolation maps an insert against a vanished parent row onto a not-found error.
const foreignKeyViolation = "23503"

// PostgresStore is a Postgres-backed auth Store. Like the workflow store it is
// optional: nothing constructs it unless a database is configured.
type PostgresStore struct {
	pool *pgxpool.Pool
	// shared is a pool the caller owns, so Close leaves it open.
	shared bool
}

// NewPostgresStore connects to Postgres and migrates it. Whichever of this and store.NewPostgres runs first does the work; the other blocks on the lock and finds nothing pending.
func NewPostgresStore(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &PostgresStore{pool: pool}, nil
}

// NewPostgresStoreOnPool serves the auth tables from a pool somebody else opened and migrated, so one process holds one pool's worth of connections.
func NewPostgresStoreOnPool(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool, shared: true}
}

// Close releases the underlying connection pool, unless it was lent.
func (p *PostgresStore) Close() {
	if !p.shared {
		p.pool.Close()
	}
}

func (p *PostgresStore) CreateUser(ctx context.Context, u User) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO users (id, email, password_hash, created_at, email_verified, mfa_enabled)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		u.ID, u.Email, u.PasswordHash, stampCreated(u.CreatedAt), u.EmailVerified, u.MFAEnabled)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrEmailTaken
	}
	return err
}

func (p *PostgresStore) UserByEmail(ctx context.Context, email string) (User, error) {
	return p.scanUser(p.pool.QueryRow(ctx,
		`SELECT id, email, password_hash, created_at, default_team_id, email_verified, mfa_enabled
		 FROM users WHERE email = $1`, email))
}

func (p *PostgresStore) UserByID(ctx context.Context, id string) (User, error) {
	return p.scanUser(p.pool.QueryRow(ctx,
		`SELECT id, email, password_hash, created_at, default_team_id, email_verified, mfa_enabled
		 FROM users WHERE id = $1`, id))
}

func (p *PostgresStore) UserByIdentity(ctx context.Context, provider, providerUserID string) (User, error) {
	return p.scanUser(p.pool.QueryRow(ctx,
		`SELECT u.id, u.email, u.password_hash, u.created_at, u.default_team_id, u.email_verified, u.mfa_enabled
		 FROM users u JOIN user_identities i ON i.user_id = u.id
		 WHERE i.provider = $1 AND i.provider_user_id = $2`, provider, providerUserID))
}

// ON CONFLICT covers both uniques, so a second account claiming a taken identity changes nothing and reports nothing.
func (p *PostgresStore) LinkIdentity(ctx context.Context, userID, provider, providerUserID string) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO user_identities (user_id, provider, provider_user_id)
		 VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, userID, provider, providerUserID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolation {
		return ErrUserNotFound
	}
	return err
}

func (p *PostgresStore) scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt, &u.DefaultTeamID, &u.EmailVerified, &u.MFAEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, err
	}
	return u, nil
}

func (p *PostgresStore) CreateSession(ctx context.Context, s Session) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO sessions (token_hash, user_id, created_at, expires_at, last_seen_at, impersonator_user_id, impersonation_expires_at, groups_checked_at, sign_in_provider)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		s.TokenHash, s.UserID, s.CreatedAt, s.ExpiresAt, s.LastSeenAt, s.ImpersonatorUserID, s.ImpersonationExpiresAt, s.GroupsCheckedAt, s.SignInProvider)
	return err
}

func (p *PostgresStore) SessionByTokenHash(ctx context.Context, tokenHash string) (Session, error) {
	var s Session
	err := p.pool.QueryRow(ctx,
		`SELECT token_hash, user_id, created_at, expires_at, last_seen_at, active_team_id, impersonator_user_id, impersonation_expires_at, groups_checked_at, sign_in_provider, oidc_refresh_token
		 FROM sessions WHERE token_hash = $1`, tokenHash).
		Scan(&s.TokenHash, &s.UserID, &s.CreatedAt, &s.ExpiresAt, &s.LastSeenAt, &s.ActiveTeamID, &s.ImpersonatorUserID, &s.ImpersonationExpiresAt, &s.GroupsCheckedAt, &s.SignInProvider, &s.OIDCRefreshToken)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrSessionNotFound
	}
	if err != nil {
		return Session{}, err
	}
	return s, nil
}

func (p *PostgresStore) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash)
	return err
}

// TouchSessionGroups records when this session last had its membership reconciled.
func (p *PostgresStore) TouchSessionGroups(ctx context.Context, tokenHash string, at time.Time) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE sessions SET groups_checked_at = $2 WHERE token_hash = $1`, tokenHash, at)
	return err
}

// SetSessionRefreshToken keeps the refresh token an OpenID Connect sign-in or refresh handed back.
func (p *PostgresStore) SetSessionRefreshToken(ctx context.Context, tokenHash, refreshToken string) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE sessions SET oidc_refresh_token = $2 WHERE token_hash = $1`, tokenHash, refreshToken)
	return err
}

func (p *PostgresStore) TouchSession(ctx context.Context, tokenHash string, lastSeen time.Time) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE sessions SET last_seen_at = $2 WHERE token_hash = $1`, tokenHash, lastSeen)
	return err
}

// --- VerificationStore ---------------------------------------------------

func (p *PostgresStore) CreateToken(ctx context.Context, t UserToken) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO user_tokens (token_hash, user_id, kind, created_at, expires_at, used_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		t.TokenHash, t.UserID, t.Kind, t.CreatedAt, t.ExpiresAt, t.UsedAt)
	return err
}

func (p *PostgresStore) TokenByHash(ctx context.Context, hash string) (UserToken, error) {
	var t UserToken
	err := p.pool.QueryRow(ctx,
		`SELECT token_hash, user_id, kind, created_at, expires_at, used_at
		 FROM user_tokens WHERE token_hash = $1`, hash).
		Scan(&t.TokenHash, &t.UserID, &t.Kind, &t.CreatedAt, &t.ExpiresAt, &t.UsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserToken{}, ErrTokenNotFound
	}
	if err != nil {
		return UserToken{}, err
	}
	if t.UsedAt != nil {
		return UserToken{}, ErrTokenUsed
	}
	if !time.Now().Before(t.ExpiresAt) {
		return UserToken{}, ErrTokenExpired
	}
	return t, nil
}

func (p *PostgresStore) UseToken(ctx context.Context, hash string) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE user_tokens SET used_at = now() WHERE token_hash = $1 AND used_at IS NULL`, hash)
	return err
}

// ConsumeToken spends the token in the same statement that checks it, so two
// requests racing the same link cannot both come away with a session. Postgres
// decides the expiry with its own now(), which is also the clock that wrote
// expires_at.
func (p *PostgresStore) ConsumeToken(ctx context.Context, hash, kind string) (UserToken, error) {
	var t UserToken
	err := p.pool.QueryRow(ctx,
		`UPDATE user_tokens SET used_at = now()
		 WHERE token_hash = $1 AND kind = $2 AND used_at IS NULL AND expires_at > now()
		 RETURNING token_hash, user_id, kind, created_at, expires_at, used_at`, hash, kind).
		Scan(&t.TokenHash, &t.UserID, &t.Kind, &t.CreatedAt, &t.ExpiresAt, &t.UsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserToken{}, ErrTokenNotFound
	}
	if err != nil {
		return UserToken{}, err
	}
	return t, nil
}

func (p *PostgresStore) InvalidateUserTokens(ctx context.Context, userID, kind string) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE user_tokens SET used_at = now()
		 WHERE user_id = $1 AND kind = $2 AND used_at IS NULL`, userID, kind)
	return err
}

func (p *PostgresStore) SetEmailVerified(ctx context.Context, userID string) error {
	_, err := p.pool.Exec(ctx, `UPDATE users SET email_verified = true WHERE id = $1`, userID)
	return err
}

func (p *PostgresStore) UpdatePassword(ctx context.Context, userID, passwordHash string) error {
	_, err := p.pool.Exec(ctx, `UPDATE users SET password_hash = $1 WHERE id = $2`, passwordHash, userID)
	return err
}

func (p *PostgresStore) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	return err
}
