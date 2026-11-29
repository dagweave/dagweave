package store

import (
	"context"
	"time"
)

// WorkflowCountsByOwner implements AdminStore: owner_id -> workflow count across
// all owners, excluding the GlobalOwner (empty owner_id) shared examples.
func (p *Postgres) WorkflowCountsByOwner() (map[string]int, error) {
	return p.countsByOwner(`SELECT owner_id, count(*) FROM workflows WHERE owner_id <> '' GROUP BY owner_id`)
}

// RunCountsByOwner implements AdminStore: owner_id -> dispatched-run count across
// all owners.
func (p *Postgres) RunCountsByOwner() (map[string]int, error) {
	return p.countsByOwner(`SELECT owner_id, count(*) FROM runs GROUP BY owner_id`)
}

// RunCountsByPhase implements AdminStore: one grouped scan of runs, the same cost as RunCountsByOwner.
func (p *Postgres) RunCountsByPhase() (map[string]int, error) {
	return p.countsByOwner(`SELECT CASE WHEN phase = '' THEN 'UNKNOWN' ELSE upper(phase) END, count(*) FROM runs GROUP BY 1`)
}

// ConnectorCountsByStatus implements AdminStore over the connectors table.
func (p *Postgres) ConnectorCountsByStatus() (map[string]int, error) {
	return p.countsByOwner(`SELECT status, count(*) FROM connectors GROUP BY status`)
}

// AdminActivity implements AdminStore. Two aggregates, no joins: the connectors
// scan is over a table that holds one row per installed agent, and the runs count is
// the same seq scan RunCountsByOwner beside it already pays for. If runs ever grows
// enough for that to hurt, the fix is an index on runs (created_at), not a cache.
func (p *Postgres) AdminActivity(liveSince, runsSince time.Time) (AdminActivity, error) {
	ctx := context.Background()
	var a AdminActivity
	err := p.pool.QueryRow(ctx,
		`SELECT count(*), count(*) FILTER (WHERE last_seen_at > $1)
		 FROM connectors WHERE enrolled`, liveSince).
		Scan(&a.ConnectorsEnrolled, &a.ConnectorsLive)
	if err != nil {
		return AdminActivity{}, err
	}
	err = p.pool.QueryRow(ctx,
		`SELECT count(*) FROM runs WHERE created_at > $1`, runsSince).Scan(&a.RunsRecent)
	if err != nil {
		return AdminActivity{}, err
	}
	return a, nil
}

// countsByOwner runs an owner_id/count(*) group-by and collects it into a map.
func (p *Postgres) countsByOwner(query string) (map[string]int, error) {
	rows, err := p.pool.Query(context.Background(), query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var owner string
		var n int
		if err := rows.Scan(&owner, &n); err != nil {
			return nil, err
		}
		out[owner] = n
	}
	return out, rows.Err()
}
