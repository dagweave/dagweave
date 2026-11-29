package auth

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ChargeAPIRate implements APIRateStore over Postgres. The reset test, the
// increment and the read are one statement, so the row lock Postgres takes for the
// conflict serialises two instances charging the same caller. Every SET expression
// sees the row as it was before the update, so the second clause asks the same
// staleness question as the first.
func (p *PostgresStore) ChargeAPIRate(ctx context.Context, keys []string, window time.Duration, now time.Time) (map[string]APIRateCount, error) {
	rows, err := p.pool.Query(ctx,
		`INSERT INTO api_rate_counters (bucket_key, window_start, requests)
		 SELECT k, $2, 1 FROM unnest($1::text[]) AS k
		 ON CONFLICT (bucket_key) DO UPDATE SET
		     window_start = CASE WHEN api_rate_counters.window_start <= $3
		                         THEN excluded.window_start ELSE api_rate_counters.window_start END,
		     requests     = CASE WHEN api_rate_counters.window_start <= $3
		                         THEN 1 ELSE api_rate_counters.requests + 1 END
		 RETURNING bucket_key, window_start, requests`,
		keys, now.UTC(), now.Add(-window).UTC())
	if err != nil {
		return nil, err
	}
	return scanAPIRates(rows, keys, now)
}

// PeekAPIRate implements APIRateStore over Postgres. A stale row is filtered out
// here rather than in Go, so it reads exactly like a key nobody has spent yet.
func (p *PostgresStore) PeekAPIRate(ctx context.Context, keys []string, window time.Duration, now time.Time) (map[string]APIRateCount, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT bucket_key, window_start, requests FROM api_rate_counters
		 WHERE bucket_key = ANY($1) AND window_start > $2`,
		keys, now.Add(-window).UTC())
	if err != nil {
		return nil, err
	}
	return scanAPIRates(rows, keys, now)
}

// scanAPIRates reads the returned rows and gives every key the caller asked for
// an entry, so a missing row is an empty window rather than a zero time.
func scanAPIRates(rows pgx.Rows, keys []string, now time.Time) (map[string]APIRateCount, error) {
	defer rows.Close()
	out := make(map[string]APIRateCount, len(keys))
	for rows.Next() {
		var key string
		var c APIRateCount
		if err := rows.Scan(&key, &c.WindowStart, &c.Requests); err != nil {
			return nil, err
		}
		c.WindowStart = c.WindowStart.UTC()
		out[key] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, k := range keys {
		if _, ok := out[k]; !ok {
			out[k] = APIRateCount{WindowStart: now}
		}
	}
	return out, nil
}

// Both stores satisfy APIRateStore.
var (
	_ APIRateStore = (*MemoryStore)(nil)
	_ APIRateStore = (*PostgresStore)(nil)
)
