package auth

import (
	"context"
	"time"
)

func (p *PostgresStore) CreateGitHubTrustRule(ctx context.Context, r GitHubTrustRule) (string, error) {
	if r.ID == "" {
		id, err := NewUserID()
		if err != nil {
			return "", err
		}
		r.ID = id
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	if r.Scopes == nil {
		r.Scopes = []string{}
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO github_trust_rules (id, team_id, repository, ref, environment, scopes, created_by, created_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		r.ID, r.TeamID, r.Repository, r.Ref, r.Environment, r.Scopes, r.CreatedBy, r.CreatedAt)
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

func (p *PostgresStore) ListGitHubTrustRules(ctx context.Context, teamID string) ([]GitHubTrustRule, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, team_id, repository, ref, environment, scopes, created_by, created_at
		 FROM github_trust_rules WHERE team_id = $1 ORDER BY created_at, id`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitHubTrustRule{}
	for rows.Next() {
		var r GitHubTrustRule
		if err := rows.Scan(&r.ID, &r.TeamID, &r.Repository, &r.Ref, &r.Environment, &r.Scopes, &r.CreatedBy, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PostgresStore) DeleteGitHubTrustRule(ctx context.Context, id, teamID string) error {
	ct, err := p.pool.Exec(ctx, `DELETE FROM github_trust_rules WHERE id = $1 AND team_id = $2`, id, teamID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrGitHubTrustRuleNotFound
	}
	return nil
}

func (p *PostgresStore) UpdateGitHubTrustRuleScopes(ctx context.Context, id, teamID string, scopes []string) error {
	ct, err := p.pool.Exec(ctx, `UPDATE github_trust_rules SET scopes = $3 WHERE id = $1 AND team_id = $2`, id, teamID, scopes)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrGitHubTrustRuleNotFound
	}
	return nil
}

// Both stores satisfy GitHubTrustStore.
var (
	_ GitHubTrustStore = (*MemoryStore)(nil)
	_ GitHubTrustStore = (*PostgresStore)(nil)
)
