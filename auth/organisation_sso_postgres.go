// Postgres twin of organisation_sso.go. Every write that decides something from
// more than one row takes its locks in one order: the team, its organisation,
// then the domain, so that none of them can deadlock another.
package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// lockOrganisation holds the organisation until the transaction ends. NO KEY, so that rows referencing it can still be written.
func lockOrganisation(ctx context.Context, tx pgx.Tx, orgID string) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM organisations WHERE id = $1 FOR NO KEY UPDATE`, orgID)
	return err
}

// lockTeamAndOrganisation holds the team, so that it can neither join nor leave, and then the organisation it is in,
// whose id it returns, "" for none. ErrTeamNotFound if unknown.
func lockTeamAndOrganisation(ctx context.Context, tx pgx.Tx, teamID string) (string, error) {
	var orgID string
	err := tx.QueryRow(ctx, `SELECT COALESCE(organisation_id, '') FROM teams WHERE id = $1 FOR NO KEY UPDATE`, teamID).Scan(&orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrTeamNotFound
	}
	if err != nil {
		return "", err
	}
	return orgID, lockOrganisation(ctx, tx, orgID)
}

// organisationSSOState is what an organisation and its teams require, as seen for one team.
type organisationSSOState struct {
	required, teamRequires, siblingRequires bool
}

func readOrganisationSSOState(ctx context.Context, tx pgx.Tx, orgID, teamID string) (organisationSSOState, error) {
	var s organisationSSOState
	err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM organisation_sso_connections WHERE organisation_id = $1 AND enforced),
		        EXISTS (SELECT 1 FROM sso_connections WHERE team_id = $2 AND enforced),
		        EXISTS (SELECT 1 FROM sso_connections c JOIN teams t ON t.id = c.team_id
		                WHERE t.organisation_id = $1 AND t.id <> $2 AND c.enforced)`,
		orgID, teamID).Scan(&s.required, &s.teamRequires, &s.siblingRequires)
	return s, err
}

func restartTeamClocks(ctx context.Context, tx pgx.Tx, teamID string) error {
	_, err := tx.Exec(ctx, `UPDATE team_members SET sso_signed_in_at = now() WHERE team_id = $1`, teamID)
	return err
}

// restartReturningClocks restarts the teams whose own requirement applies again now that the organisation's has ended.
func restartReturningClocks(ctx context.Context, tx pgx.Tx, orgID string) error {
	_, err := tx.Exec(ctx,
		`UPDATE team_members SET sso_signed_in_at = now()
		 WHERE team_id IN (SELECT t.id FROM teams t JOIN sso_connections c ON c.team_id = t.id
		                   WHERE t.organisation_id = $1 AND c.enforced)`, orgID)
	return err
}

// changeOrganisationSSO runs change with the organisation locked. was is whether its connection is required before.
func (p *PostgresStore) changeOrganisationSSO(ctx context.Context, orgID string, change func(tx pgx.Tx, was bool) error) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockOrganisation(ctx, tx, orgID); err != nil {
		return err
	}
	var was bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM organisation_sso_connections WHERE organisation_id = $1 AND enforced)`, orgID).Scan(&was); err != nil {
		return err
	}
	if err := change(tx, was); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) SSOConnectionByOrganisation(ctx context.Context, orgID string) (SSOConnection, error) {
	return p.scanSSO(p.pool.QueryRow(ctx,
		`SELECT `+orgSSOColumns+` FROM organisation_sso_connections WHERE organisation_id = $1`, orgID))
}

func (p *PostgresStore) SaveOrganisationSSO(ctx context.Context, c SSOConnection) error {
	domain := NormalizeDomain(c.HDDomain)
	return p.changeOrganisationSSO(ctx, c.OrganisationID, func(tx pgx.Tx, was bool) error {
		if err := lockSSODomain(ctx, tx, domain); err != nil {
			return err
		}
		// Another organisation's claim is the unique index's to refuse.
		var taken bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM sso_connections c JOIN teams t ON t.id = c.team_id
			                WHERE lower(c.hd_domain) = $2 AND t.organisation_id IS DISTINCT FROM $1)
			    AND NOT EXISTS (SELECT 1 FROM organisation_sso_connections WHERE organisation_id = $1 AND lower(hd_domain) = $2)`,
			c.OrganisationID, domain).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return ErrSSODomainTaken
		}
		enforced, err := upsertSSO(ctx, tx, "organisation_sso_connections", "organisation_id", c.OrganisationID, c, ErrOrganisationNotFound)
		if err != nil || !was || enforced {
			return err
		}
		return restartReturningClocks(ctx, tx, c.OrganisationID)
	})
}

// updateOrganisationSSO runs one UPDATE of an organisation's connection, or returns ErrSSONotConfigured if it has none.
func (p *PostgresStore) updateOrganisationSSO(ctx context.Context, set string, args ...any) error {
	tag, err := p.pool.Exec(ctx, `UPDATE organisation_sso_connections SET `+set+` WHERE organisation_id = $1`, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSSONotConfigured
	}
	return nil
}

func (p *PostgresStore) VerifyOrganisationSSO(ctx context.Context, orgID string, at time.Time, groups ...string) error {
	if groups == nil {
		groups = []string{}
	}
	return p.updateOrganisationSSO(ctx, `verified_at = $2, test_groups = $3`, orgID, at, groups)
}

func (p *PostgresStore) SetOrganisationSSOSignInLimit(ctx context.Context, orgID string, days int) error {
	if days < 0 || days > maxSSOSignInLimitDays {
		return ErrSSOSignInLimit
	}
	return p.updateOrganisationSSO(ctx, `sign_in_limit_days = $2`, orgID, days)
}

func (p *PostgresStore) SetOrganisationSSOEnforced(ctx context.Context, orgID string, on bool) error {
	return p.changeOrganisationSSO(ctx, orgID, func(tx pgx.Tx, was bool) error {
		var enforced bool
		err := tx.QueryRow(ctx,
			`UPDATE organisation_sso_connections SET enforced = $2 AND verified_at IS NOT NULL
			 WHERE organisation_id = $1 RETURNING enforced`, orgID, on).Scan(&enforced)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSSONotConfigured
		}
		if err != nil {
			return err
		}
		switch {
		case on && !enforced:
			return ErrSSONotVerified
		case on && !was:
			_, err = tx.Exec(ctx,
				`UPDATE team_members SET sso_signed_in_at = now()
				 WHERE team_id IN (SELECT id FROM teams WHERE organisation_id = $1)`, orgID)
		case was && !on:
			err = restartReturningClocks(ctx, tx, orgID)
		}
		return err
	})
}

func (p *PostgresStore) DeleteOrganisationSSO(ctx context.Context, orgID string) error {
	return p.changeOrganisationSSO(ctx, orgID, func(tx pgx.Tx, was bool) error {
		_, err := tx.Exec(ctx, `DELETE FROM organisation_sso_connections WHERE organisation_id = $1`, orgID)
		if err != nil || !was {
			return err
		}
		return restartReturningClocks(ctx, tx, orgID)
	})
}

func (p *PostgresStore) RecordOrganisationSSOSignIn(ctx context.Context, orgID, userID string, at time.Time) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE team_members SET sso_signed_in_at = $3
		 WHERE user_id = $2 AND team_id IN (SELECT id FROM teams WHERE organisation_id = $1)`, orgID, userID, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrMemberNotFound
	}
	return nil
}

// teamSSOSetAside is true of a row of sso_connections whose team's organisation requires its own connection.
const teamSSOSetAside = `EXISTS (SELECT 1 FROM teams t JOIN organisation_sso_connections o ON o.organisation_id = t.organisation_id
	WHERE t.id = sso_connections.team_id AND o.enforced)`

// One statement, so that the answer is never half before and half after a change.
func (p *PostgresStore) SSOConnectionInForce(ctx context.Context, teamID string) (SSOConnection, error) {
	return p.scanSSO(p.pool.QueryRow(ctx,
		`SELECT `+orgSSOColumns+` FROM organisation_sso_connections
		 WHERE enforced AND organisation_id = (SELECT organisation_id FROM teams WHERE id = $1)
		 UNION ALL
		 SELECT `+ssoColumns+` FROM sso_connections WHERE team_id = $1 AND NOT `+teamSSOSetAside, teamID))
}

func (p *PostgresStore) SSOConnectionsInForceByDomain(ctx context.Context, domain string) ([]SSOConnection, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT `+orgSSOColumns+` FROM organisation_sso_connections WHERE enforced AND lower(hd_domain) = $1
		 UNION ALL
		 SELECT `+ssoColumns+` FROM sso_connections WHERE lower(hd_domain) = $1 AND NOT `+teamSSOSetAside+`
		 ORDER BY team_id`, NormalizeDomain(domain))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SSOConnection{}
	for rows.Next() {
		c, err := p.scanSSO(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
