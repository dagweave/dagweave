package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func (p *Postgres) MintArtifactToken(ownerID, runID, bucket, key string, expiresAt time.Time) (string, error) {
	if err := p.requireOwner(ownerID); err != nil {
		return "", err
	}
	token, err := newEnrollmentToken()
	if err != nil {
		return "", err
	}
	if _, err := p.pool.Exec(context.Background(),
		`INSERT INTO artifact_tokens (token_hash, owner_id, run_id, s3_bucket, s3_key, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		HashToken(token), ownerID, runID, bucket, key, expiresAt); err != nil {
		return "", err
	}
	return token, nil
}

// The expiry is a WHERE clause rather than a check on the returned row, so a token past its window cannot be read back at all.
func (p *Postgres) ArtifactTokenByHash(hash string, now time.Time) (ArtifactToken, error) {
	var t ArtifactToken
	err := p.pool.QueryRow(context.Background(),
		`SELECT owner_id, run_id, s3_bucket, s3_key, expires_at
		   FROM artifact_tokens
		  WHERE token_hash = $1 AND expires_at > $2`, hash, now).
		Scan(&t.OwnerID, &t.RunID, &t.Bucket, &t.Key, &t.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ArtifactToken{}, ErrNotFound
	}
	return t, err
}

func (p *Postgres) PruneArtifactTokens(now time.Time) error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM artifact_tokens WHERE expires_at <= $1`, now)
	return err
}
