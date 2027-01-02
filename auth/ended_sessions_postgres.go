package auth

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

// EndSessionsForSSO deletes first and records second, so a record that fails leaves the sign-out done.
func (p *PostgresStore) EndSessionsForSSO(ctx context.Context, userID string, why SSOEnding) error {
	rows, err := p.pool.Query(ctx, `DELETE FROM sessions WHERE user_id = $1 RETURNING token_hash, expires_at, last_seen_at`, userID)
	if err != nil {
		return err
	}
	now := time.Now()
	var live []string
	var s Session
	if _, err := pgx.ForEachRow(rows, []any{&s.TokenHash, &s.ExpiresAt, &s.LastSeenAt}, func() error {
		if s.live(now) {
			live = append(live, s.TokenHash)
		}
		return nil
	}); err != nil {
		return err
	}
	// No cookie outlives DefaultSessionTTL, so an older row can never be asked for.
	_, err = p.pool.Exec(ctx, `DELETE FROM ended_sessions WHERE ended_at < $1`, now.Add(-DefaultSessionTTL))
	if err == nil {
		_, err = p.pool.Exec(ctx, `INSERT INTO ended_sessions (token_hash, provider, organisation)
			SELECT h, $2, $3 FROM unnest($1::text[]) AS h ON CONFLICT DO NOTHING`, live, why.Provider, why.Organisation)
	}
	if err != nil {
		log.Printf("sso: recording the sessions ended for %s: %v", userID, err)
	}
	return nil
}

func (p *PostgresStore) SSOEndedSession(ctx context.Context, tokenHash string) (SSOEnding, error) {
	var why SSOEnding
	err := p.pool.QueryRow(ctx, `SELECT provider, organisation FROM ended_sessions WHERE token_hash = $1`, tokenHash).
		Scan(&why.Provider, &why.Organisation)
	if errors.Is(err, pgx.ErrNoRows) {
		return SSOEnding{}, ErrSessionNotFound
	}
	return why, err
}
