package auth

import (
	"context"
	"time"
)

// RecordAPIUsage implements APIUsageStore over Postgres. The read, the addition and
// the write are one statement, so Postgres does the arithmetic under the row lock it
// already took for the conflict and two replicas cannot store the same total. The
// whole batch goes in one unnest, one round trip per flush.
func (p *PostgresStore) RecordAPIUsage(ctx context.Context, deltas []APIUsage) error {
	if len(deltas) == 0 {
		return nil
	}
	tokenIDs := make([]string, len(deltas))
	buckets := make([]time.Time, len(deltas))
	endpoints := make([]string, len(deltas))
	outcomes := make([]string, len(deltas))
	counts := make([]int64, len(deltas))
	for i, d := range deltas {
		tokenIDs[i] = d.TokenID
		buckets[i] = d.BucketStart.UTC()
		endpoints[i] = d.Endpoint
		outcomes[i] = d.Outcome
		counts[i] = d.Requests
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO api_token_usage (token_id, bucket_start, endpoint, outcome, requests)
		 SELECT * FROM unnest($1::text[], $2::timestamptz[], $3::text[], $4::text[], $5::bigint[])
		 ON CONFLICT (token_id, bucket_start, endpoint, outcome)
		 DO UPDATE SET requests = api_token_usage.requests + EXCLUDED.requests`,
		tokenIDs, buckets, endpoints, outcomes, counts)
	return err
}

// APIUsageSince implements APIUsageStore over Postgres. The join is the ownership
// gate: a caller only ever sees rows belonging to tokens they minted.
func (p *PostgresStore) APIUsageSince(ctx context.Context, userID string, since time.Time) ([]APIUsage, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT u.token_id, u.bucket_start, u.endpoint, u.outcome, u.requests
		 FROM api_token_usage u JOIN api_tokens t ON t.id = u.token_id
		 WHERE t.user_id = $1 AND u.bucket_start >= $2
		 ORDER BY u.bucket_start, u.token_id, u.endpoint, u.outcome`,
		userID, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIUsage{}
	for rows.Next() {
		var u APIUsage
		if err := rows.Scan(&u.TokenID, &u.BucketStart, &u.Endpoint, &u.Outcome, &u.Requests); err != nil {
			return nil, err
		}
		u.BucketStart = u.BucketStart.UTC()
		out = append(out, u)
	}
	return out, rows.Err()
}

// PruneAPIUsage implements APIUsageStore over Postgres.
func (p *PostgresStore) PruneAPIUsage(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := p.pool.Exec(ctx, `DELETE FROM api_token_usage WHERE bucket_start < $1`, cutoff.UTC())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// Both stores satisfy APIUsageStore.
var (
	_ APIUsageStore = (*MemoryStore)(nil)
	_ APIUsageStore = (*PostgresStore)(nil)
)
