package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dagweave/dagweave/authz"
)

const instanceOIDCColumns = `issuer, client_id, client_secret, name, scopes, groups_claim, tested_at, tested_fingerprint, tested_email, test_groups, enforced, updated_at`

func (p *PostgresStore) InstanceOIDC(ctx context.Context) (InstanceOIDC, error) {
	var c InstanceOIDC
	err := p.pool.QueryRow(ctx, `SELECT `+instanceOIDCColumns+` FROM instance_oidc`).Scan(
		&c.Issuer, &c.ClientID, &c.ClientSecret, &c.Name, &c.Scopes, &c.GroupsClaim,
		&c.TestedAt, &c.TestedFingerprint, &c.TestedEmail, &c.TestGroups, &c.Enforced, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return InstanceOIDC{}, ErrInstanceOIDCNotConfigured
	}
	return c, err
}

// The stored fingerprint stays only when the new fields hash to it, in the same statement.
func (p *PostgresStore) SaveInstanceOIDC(ctx context.Context, c InstanceOIDC) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO instance_oidc (issuer, client_id, client_secret, name, scopes, groups_claim)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (singleton) DO UPDATE SET
		   issuer = EXCLUDED.issuer, client_id = EXCLUDED.client_id, client_secret = EXCLUDED.client_secret,
		   name = EXCLUDED.name, scopes = EXCLUDED.scopes, groups_claim = EXCLUDED.groups_claim,
		   tested_at          = CASE WHEN instance_oidc.tested_fingerprint = $7 THEN instance_oidc.tested_at END,
		   tested_fingerprint = CASE WHEN instance_oidc.tested_fingerprint = $7 THEN instance_oidc.tested_fingerprint ELSE '' END,
		   tested_email       = CASE WHEN instance_oidc.tested_fingerprint = $7 THEN instance_oidc.tested_email ELSE '' END,
		   test_groups        = CASE WHEN instance_oidc.tested_fingerprint = $7 THEN instance_oidc.test_groups ELSE '{}' END,
		   enforced           = instance_oidc.enforced AND instance_oidc.tested_fingerprint = $7,
		   updated_at = now()`,
		c.Issuer, c.ClientID, c.ClientSecret, c.Name, c.Scopes, c.GroupsClaim, c.Fingerprint())
	return err
}

func (p *PostgresStore) RecordInstanceOIDCTest(ctx context.Context, fingerprint, email string, groups []string, at time.Time) error {
	if groups == nil {
		groups = []string{}
	}
	tag, err := p.pool.Exec(ctx,
		`UPDATE instance_oidc SET tested_at = $1, tested_fingerprint = $2, tested_email = $3, test_groups = $4`,
		at, fingerprint, email, groups)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrInstanceOIDCNotConfigured
	}
	return err
}

func (p *PostgresStore) SetInstanceOIDCEnforced(ctx context.Context, on bool) error {
	c, err := p.InstanceOIDC(ctx)
	if err != nil {
		return err
	}
	if on && !c.Tested() {
		return ErrInstanceOIDCNotTested
	}
	_, err = p.pool.Exec(ctx, `UPDATE instance_oidc SET enforced = $1`, on)
	return err
}

func (p *PostgresStore) IDPGroupMappings(ctx context.Context) ([]IDPGroupMapping, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT g.team_id, t.name, g.name, g.idp_group_id, g.sso_role
		 FROM groups g JOIN teams t ON t.id = g.team_id
		 WHERE g.source = $1 ORDER BY t.name, g.name`, GroupSourceIDP)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IDPGroupMapping{}
	for rows.Next() {
		var m IDPGroupMapping
		var role string
		if err := rows.Scan(&m.TeamID, &m.TeamName, &m.GroupName, &m.IDPGroupID, &role); err != nil {
			return nil, err
		}
		m.Role, _ = authz.ParseRole(role)
		out = append(out, m)
	}
	return out, rows.Err()
}
