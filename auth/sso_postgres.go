package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// checkViolation is the SQLSTATE for a failed CHECK, which here is only ever a connection enforced without its proof.
const checkViolation = "23514"

// The two tables read alike: whose connection it is, then the settings they share.
const (
	ssoSettings   = `provider, hd_domain, admin_subject, verified_at, enforced, created_at, test_groups, sign_in_limit_days`
	ssoColumns    = `team_id, '' AS organisation_id, ` + ssoSettings
	orgSSOColumns = `'' AS team_id, organisation_id, ` + ssoSettings
)

func (p *PostgresStore) scanSSO(row pgx.Row) (SSOConnection, error) {
	var c SSOConnection
	err := row.Scan(&c.TeamID, &c.OrganisationID, &c.Provider, &c.HDDomain, &c.AdminSubject, &c.VerifiedAt, &c.Enforced, &c.CreatedAt, &c.TestGroups, &c.SignInLimitDays)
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

func (p *PostgresStore) SaveSSOConnection(ctx context.Context, c SSOConnection) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	domain := NormalizeDomain(c.HDDomain)
	if err := lockSSODomain(ctx, tx, domain); err != nil {
		return err
	}
	// Another team's claim is the unique index's to refuse.
	var taken bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM organisation_sso_connections WHERE lower(hd_domain) = $2
		                AND organisation_id IS DISTINCT FROM (SELECT organisation_id FROM teams WHERE id = $1))
		    AND NOT EXISTS (SELECT 1 FROM sso_connections WHERE team_id = $1 AND lower(hd_domain) = $2)`,
		c.TeamID, domain).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return ErrSSODomainTaken
	}
	if _, err := upsertSSO(ctx, tx, "sso_connections", "team_id", c.TeamID, c, ErrTeamNotFound); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// lockSSODomain makes two saves of one domain take turns until the transaction ends, since no index spans both tables.
func lockSSODomain(ctx context.Context, tx pgx.Tx, domain string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('dagweave.sso_domain:' || $1, 0))`, domain)
	return err
}

// upsertSSO saves a team's or an organisation's connection and says whether it is enforced afterwards. A changed
// domain or provider resets the proof and the enforcement that rested on it, in the same statement.
func upsertSSO(ctx context.Context, tx pgx.Tx, table, key, id string, c SSOConnection, unknown error) (enforced bool, err error) {
	provider := c.Provider
	if provider == "" {
		provider = ProviderGoogle
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO `+table+` AS s (`+key+`, provider, hd_domain, admin_subject)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (`+key+`) DO UPDATE SET
		   provider      = EXCLUDED.provider,
		   hd_domain     = EXCLUDED.hd_domain,
		   admin_subject = CASE WHEN EXCLUDED.admin_subject = '' THEN s.admin_subject
		                        ELSE EXCLUDED.admin_subject END,
		   verified_at = CASE WHEN s.hd_domain = EXCLUDED.hd_domain AND s.provider = EXCLUDED.provider
		                      THEN s.verified_at ELSE NULL END,
		   enforced    = CASE WHEN s.hd_domain = EXCLUDED.hd_domain AND s.provider = EXCLUDED.provider
		                      THEN s.enforced ELSE false END,
		   test_groups = CASE WHEN s.hd_domain = EXCLUDED.hd_domain AND s.provider = EXCLUDED.provider
		                      THEN s.test_groups ELSE '{}' END
		 RETURNING enforced`,
		id, provider, NormalizeDomain(c.HDDomain), c.AdminSubject).Scan(&enforced)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case uniqueViolation:
			return false, ErrSSODomainTaken
		case foreignKeyViolation:
			return false, unknown
		}
	}
	return enforced, err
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
	// Taken first, so that two teams of one organisation take turns and the check below sees the other's answer.
	orgID, err := lockTeamAndOrganisation(ctx, tx, teamID)
	if errors.Is(err, ErrTeamNotFound) {
		return ErrSSONotConfigured
	}
	if err != nil {
		return err
	}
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
		org, err := readOrganisationSSOState(ctx, tx, orgID, teamID)
		if err != nil {
			return err
		}
		if !org.required {
			if org.siblingRequires {
				return ErrSSOSetForOrganisation
			}
			if err := restartTeamClocks(ctx, tx, teamID); err != nil {
				return err
			}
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
