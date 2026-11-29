package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ClaimIdempotentWrite wins or loses on the primary key, so two replicas racing
// the same retry cannot both dispatch. The loser reads the row the winner holds
// and answers from it.
func (p *Postgres) ClaimIdempotentWrite(ownerID, key, requestHash string, expiresAt time.Time) (IdempotentWrite, bool, error) {
	if err := p.requireOwner(ownerID); err != nil {
		return IdempotentWrite{}, false, err
	}
	rec := IdempotentWrite{OwnerID: ownerID, Key: key, RequestHash: requestHash, ExpiresAt: expiresAt}
	err := p.pool.QueryRow(context.Background(),
		`INSERT INTO api_idempotent_writes (owner_id, key, request_hash, status, body, done, expires_at)
		 VALUES ($1, $2, $3, 0, NULL, false, $4)
		 ON CONFLICT (owner_id, key) DO UPDATE
		   SET request_hash = EXCLUDED.request_hash, status = 0, body = NULL,
		       done = false, expires_at = EXCLUDED.expires_at
		  WHERE api_idempotent_writes.expires_at <= now()
		 RETURNING request_hash`,
		ownerID, key, requestHash, expiresAt).Scan(&rec.RequestHash)
	if err == nil {
		return rec, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return IdempotentWrite{}, false, err
	}
	// The conflicting row is still live, so it is the answer.
	held := IdempotentWrite{OwnerID: ownerID, Key: key}
	if err := p.pool.QueryRow(context.Background(),
		`SELECT request_hash, status, body, done, expires_at
		   FROM api_idempotent_writes WHERE owner_id = $1 AND key = $2`,
		ownerID, key).Scan(&held.RequestHash, &held.Status, &held.Body, &held.Done, &held.ExpiresAt); err != nil {
		return IdempotentWrite{}, false, err
	}
	return held, false, nil
}

func (p *Postgres) CompleteIdempotentWrite(ownerID, key string, status int, body []byte) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE api_idempotent_writes SET status = $3, body = $4, done = true
		  WHERE owner_id = $1 AND key = $2`,
		ownerID, key, status, body)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ReleaseIdempotentWrite(ownerID, key string) error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM api_idempotent_writes WHERE owner_id = $1 AND key = $2`, ownerID, key)
	return err
}

func (p *Postgres) PruneIdempotentWrites() error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM api_idempotent_writes WHERE expires_at <= now()`)
	return err
}
