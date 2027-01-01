package auth

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

const apiTokenColumns = `id, COALESCE(user_id, ''), kind, created_by, team_id, name, token_hash, scopes, created_at, expires_at, last_used_at, revoked_at`

func scanAPIToken(row interface{ Scan(...any) error }) (APIToken, error) {
	var t APIToken
	if err := row.Scan(&t.ID, &t.UserID, &t.Kind, &t.CreatedBy, &t.TeamID, &t.Name, &t.TokenHash, &t.Scopes,
		&t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt, &t.RevokedAt); err != nil {
		return APIToken{}, err
	}
	return t, nil
}

func (p *PostgresStore) CreateAPIToken(ctx context.Context, t APIToken) (string, error) {
	if t.ID == "" {
		id, err := NewUserID()
		if err != nil {
			return "", err
		}
		t.ID = id
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	if t.Scopes == nil {
		t.Scopes = []string{}
	}
	if t.Kind == "" {
		t.Kind = APITokenKindPersonal
	}
	// A team-owned token has no user, and the column's check constraint holds the two together.
	var userID *string
	if t.UserID != "" {
		userID = &t.UserID
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO api_tokens (id, user_id, kind, created_by, team_id, name, token_hash, scopes, created_at, expires_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		t.ID, userID, t.Kind, t.CreatedBy, t.TeamID, t.Name, t.TokenHash, t.Scopes, t.CreatedAt, t.ExpiresAt)
	if err != nil {
		return "", err
	}
	return t.ID, nil
}

func (p *PostgresStore) APITokenByHash(ctx context.Context, hash string) (APIToken, error) {
	t, err := scanAPIToken(p.pool.QueryRow(ctx,
		`SELECT `+apiTokenColumns+` FROM api_tokens
		 WHERE token_hash = $1 AND revoked_at IS NULL
		   AND (expires_at IS NULL OR expires_at > now())`, hash))
	if err == pgx.ErrNoRows {
		return APIToken{}, ErrAPITokenNotFound
	}
	return t, err
}

func (p *PostgresStore) APITokenByID(ctx context.Context, id string) (APIToken, error) {
	t, err := scanAPIToken(p.pool.QueryRow(ctx, `SELECT `+apiTokenColumns+` FROM api_tokens WHERE id = $1`, id))
	if err == pgx.ErrNoRows {
		return APIToken{}, ErrAPITokenNotFound
	}
	return t, err
}

func (p *PostgresStore) ListAPITokens(ctx context.Context, userID string) ([]APIToken, error) {
	return p.listAPITokens(ctx,
		`SELECT `+apiTokenColumns+` FROM api_tokens WHERE user_id = $1 AND kind = 'personal' ORDER BY created_at DESC`, userID)
}

func (p *PostgresStore) ListTeamTokens(ctx context.Context, teamID string) ([]APIToken, error) {
	return p.listAPITokens(ctx,
		`SELECT `+apiTokenColumns+` FROM api_tokens WHERE team_id = $1 AND kind = 'team' ORDER BY created_at DESC`, teamID)
}

func (p *PostgresStore) ListOwnerAPITokens(ctx context.Context, owner string) ([]APIToken, error) {
	return p.listAPITokens(ctx, `SELECT `+apiTokenColumns+` FROM api_tokens WHERE team_id = $1`, owner)
}

func (p *PostgresStore) listAPITokens(ctx context.Context, query, arg string) ([]APIToken, error) {
	rows, err := p.pool.Query(ctx, query, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *PostgresStore) RevokeAPIToken(ctx context.Context, id, userID string, at time.Time) error {
	ct, err := p.pool.Exec(ctx,
		`UPDATE api_tokens SET revoked_at = $3
		 WHERE id = $1 AND user_id = $2 AND kind = 'personal' AND revoked_at IS NULL`, id, userID, at)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrAPITokenNotFound
	}
	return nil
}

func (p *PostgresStore) RevokeTeamToken(ctx context.Context, id, teamID string, at time.Time) error {
	ct, err := p.pool.Exec(ctx,
		`UPDATE api_tokens SET revoked_at = $3
		 WHERE id = $1 AND team_id = $2 AND kind = 'team' AND revoked_at IS NULL`, id, teamID, at)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrAPITokenNotFound
	}
	return nil
}

func (p *PostgresStore) UpdateAPITokenScopes(ctx context.Context, id, userID string, scopes []string) error {
	ct, err := p.pool.Exec(ctx,
		`UPDATE api_tokens SET scopes = $3
		 WHERE id = $1 AND user_id = $2 AND kind = 'personal' AND revoked_at IS NULL
		   AND (expires_at IS NULL OR expires_at > now())`, id, userID, scopes)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrAPITokenNotFound
	}
	return nil
}

func (p *PostgresStore) UpdateTeamTokenScopes(ctx context.Context, id, teamID string, scopes []string) error {
	ct, err := p.pool.Exec(ctx,
		`UPDATE api_tokens SET scopes = $3
		 WHERE id = $1 AND team_id = $2 AND kind = 'team' AND revoked_at IS NULL
		   AND (expires_at IS NULL OR expires_at > now())`, id, teamID, scopes)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrAPITokenNotFound
	}
	return nil
}

func (p *PostgresStore) TouchAPIToken(ctx context.Context, hash string, at time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE api_tokens SET last_used_at = $2 WHERE token_hash = $1`, hash, at)
	return err
}

// Both stores satisfy APITokenStore.
var (
	_ APITokenStore = (*MemoryStore)(nil)
	_ APITokenStore = (*PostgresStore)(nil)
)
