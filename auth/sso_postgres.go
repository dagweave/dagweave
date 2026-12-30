package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// checkViolation is the SQLSTATE for a failed CHECK, which here is only ever sso_enforced_needs_verified.
const checkViolation = "23514"

const ssoColumns = `team_id, provider, hd_domain, admin_subject, verified_at, enforced, created_at, test_groups, sign_in_limit_days`

func (p *PostgresStore) scanSSO(row pgx.Row) (SSOConnection, error) {
	var c SSOConnection
	err := row.Scan(&c.TeamID, &c.Provider, &c.HDDomain, &c.AdminSubject, &c.VerifiedAt, &c.Enforced, &c.CreatedAt, &c.TestGroups, &c.SignInLimitDays)
	if errors.Is(err, pgx.ErrNoRows) {
		return SSOConnection{}, ErrSSONotConfigured
	}
	if err != nil {
		return SSOConnection{}, err
	}
	return c, nil
}

func (p *PostgresStore) SSOConnectionByTeam(ctx context.Context, teamID string) (SSOConnection, error) {
	return p.scanSSO(p.pool.QueryRow(ctx,
		`SELECT `+ssoColumns+` FROM sso_connections WHERE team_id = $1`, teamID))
}

// Compared lowercased, the way the unique index stores it.
func (p *PostgresStore) SSOConnectionByDomain(ctx context.Context, domain string) (SSOConnection, error) {
	return p.scanSSO(p.pool.QueryRow(ctx,
		`SELECT `+ssoColumns+` FROM sso_connections WHERE lower(hd_domain) = $1`, NormalizeDomain(domain)))
}

// A changed domain or provider resets the proof and the enforcement that rested on it, in the same statement.
func (p *PostgresStore) SaveSSOConnection(ctx context.Context, c SSOConnection) error {
	provider := c.Provider
	if provider == "" {
		provider = ProviderGoogle
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO sso_connections (team_id, provider, hd_domain, admin_subject)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (team_id) DO UPDATE SET
		   provider      = EXCLUDED.provider,
		   hd_domain     = EXCLUDED.hd_domain,
		   admin_subject = CASE WHEN EXCLUDED.admin_subject = '' THEN sso_connections.admin_subject
		                        ELSE EXCLUDED.admin_subject END,
		   verified_at = CASE WHEN sso_connections.hd_domain = EXCLUDED.hd_domain AND sso_connections.provider = EXCLUDED.provider
		                      THEN sso_connections.verified_at ELSE NULL END,
		   enforced    = CASE WHEN sso_connections.hd_domain = EXCLUDED.hd_domain AND sso_connections.provider = EXCLUDED.provider
		                      THEN sso_connections.enforced ELSE false END,
		   test_groups = CASE WHEN sso_connections.hd_domain = EXCLUDED.hd_domain AND sso_connections.provider = EXCLUDED.provider
		                      THEN sso_connections.test_groups ELSE '{}' END`,
		c.TeamID, provider, NormalizeDomain(c.HDDomain), c.AdminSubject)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case uniqueViolation:
			return ErrSSODomainTaken
		case foreignKeyViolation:
			return ErrTeamNotFound
		}
	}
	return err
}

func (p *PostgresStore) VerifySSOConnection(ctx context.Context, teamID string, at time.Time, groups ...string) error {
	if groups == nil {
		groups = []string{}
	}
	tag, err := p.pool.Exec(ctx,
		`UPDATE sso_connections SET verified_at = $2, test_groups = $3 WHERE team_id = $1`, teamID, at, groups)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSSONotConfigured
	}
	return nil
}

// The schema's check is the backstop; this returns a sentinel the API can turn into a message rather than a 500.
// The row is locked so that of two calls turning enforcement on, only one restarts the clocks.
func (p *PostgresStore) SetSSOEnforced(ctx context.Context, teamID string, on bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var was bool
	err = tx.QueryRow(ctx,
		`SELECT enforced FROM sso_connections WHERE team_id = $1 FOR UPDATE`, teamID).Scan(&was)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSSONotConfigured
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE sso_connections SET enforced = $2 WHERE team_id = $1`, teamID, on)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == checkViolation {
		return ErrSSONotVerified
	}
	if err != nil {
		return err
	}
	if on && !was {
		if _, err := tx.Exec(ctx, `UPDATE team_members SET sso_signed_in_at = now() WHERE team_id = $1`, teamID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) RecordSSOSignIn(ctx context.Context, teamID, userID string, at time.Time) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE team_members SET sso_signed_in_at = $3 WHERE team_id = $1 AND user_id = $2`, teamID, userID, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrMemberNotFound
	}
	return nil
}

func (p *PostgresStore) SetSSOSignInLimit(ctx context.Context, teamID string, days int) error {
	if days < 0 || days > maxSSOSignInLimitDays {
		return ErrSSOSignInLimit
	}
	tag, err := p.pool.Exec(ctx,
		`UPDATE sso_connections SET sign_in_limit_days = $2 WHERE team_id = $1`, teamID, days)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSSONotConfigured
	}
	return nil
}

func (p *PostgresStore) DeleteSSOConnection(ctx context.Context, teamID string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM sso_connections WHERE team_id = $1`, teamID)
	return err
}
