package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

var _ ConnectorHealthStore = (*Postgres)(nil)

// OpenConnectorStream ends whatever is still open for the connector and inserts the new
// stream in one statement, so two replicas cannot both come out holding it.
func (p *Postgres) OpenConnectorStream(connectorID, holder string, now time.Time) (int64, error) {
	var id int64
	err := p.pool.QueryRow(context.Background(),
		`WITH sup AS (
		   UPDATE connector_streams SET ended_at = $3, end_reason = 'superseded'
		    WHERE connector_id = $1 AND ended_at IS NULL RETURNING 1),
		 h AS (
		   INSERT INTO connector_health (connector_id, first_seen_at, opens_total)
		   VALUES ($1, $3, 1)
		   ON CONFLICT (connector_id) DO UPDATE SET
		     opens_total = connector_health.opens_total + 1,
		     ended_by = CASE WHEN (SELECT count(*) FROM sup) > 0
		       THEN jsonb_set(connector_health.ended_by, '{superseded}',
		         to_jsonb(COALESCE((connector_health.ended_by->>'superseded')::bigint, 0) + (SELECT count(*) FROM sup)))
		       ELSE connector_health.ended_by END
		   RETURNING 1)
		 INSERT INTO connector_streams (connector_id, holder, opened_at, renewed_at)
		 VALUES ($1, $2, $3, $3) RETURNING id`,
		connectorID, holder, now.UTC()).Scan(&id)
	return id, err
}

// EndConnectorStream is one statement: the stream row only moves from open to ended once,
// and the connector's counters change only for the caller that moved it.
func (p *Postgres) EndConnectorStream(streamID int64, now time.Time, reason string, short time.Duration) error {
	_, err := p.pool.Exec(context.Background(),
		`WITH ended AS (
		   UPDATE connector_streams SET ended_at = $2, end_reason = $3
		    WHERE id = $1 AND ended_at IS NULL RETURNING connector_id, opened_at)
		 UPDATE connector_health h SET
		   ended_by = jsonb_set(h.ended_by, ARRAY[$3::text],
		     to_jsonb(COALESCE((h.ended_by->>$3)::bigint, 0) + 1)),
		   short_runs = CASE WHEN $3 = 'superseded' THEN h.short_runs
		                     WHEN $2::timestamptz - ended.opened_at < make_interval(secs => $4) THEN h.short_runs + 1
		                     ELSE 0 END
		 FROM ended WHERE h.connector_id = ended.connector_id`,
		streamID, now.UTC(), reason, short.Seconds())
	return err
}

func (p *Postgres) FlushConnectorHealth(holder string, calls []ConnectorCallCount, now time.Time) error {
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if len(calls) > 0 {
		ids := make([]string, len(calls))
		mins := make([]int64, len(calls))
		idle := make([]int32, len(calls))
		status := make([]int32, len(calls))
		first := make([]time.Time, len(calls))
		for i, c := range calls {
			ids[i], mins[i], idle[i], status[i], first[i] = c.ConnectorID, c.Minute, int32(c.Idle), int32(c.Status), c.FirstAt.UTC()
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO connector_health (connector_id, first_seen_at)
			 SELECT connector_id, min(first_at) FROM unnest($1::text[], $2::timestamptz[]) AS t(connector_id, first_at)
			  GROUP BY connector_id
			 ON CONFLICT (connector_id) DO UPDATE SET first_seen_at = LEAST(connector_health.first_seen_at, EXCLUDED.first_seen_at)`,
			ids, first); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO connector_call_minutes (connector_id, minute, idle, status)
			 SELECT * FROM unnest($1::text[], $2::bigint[], $3::int[], $4::int[])
			 ON CONFLICT (connector_id, minute) DO UPDATE SET
			   idle = connector_call_minutes.idle + EXCLUDED.idle,
			   status = connector_call_minutes.status + EXCLUDED.status`,
			ids, mins, idle, status); err != nil {
			return err
		}
	}
	cut := now.Add(-ConnectorHealthKeep).UTC()
	if _, err := tx.Exec(ctx,
		`UPDATE connector_streams SET renewed_at = $2 WHERE holder = $1 AND ended_at IS NULL`,
		holder, now.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM connector_call_minutes WHERE minute < $1`, cut.Unix()/60); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM connector_streams WHERE ended_at < $1 OR (ended_at IS NULL AND renewed_at < $1)`, cut); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) ConnectorHealthRecords(now time.Time, short time.Duration) ([]ConnectorHealthRecord, error) {
	ctx := context.Background()
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	byID := map[string]*ConnectorHealthRecord{}
	var order []string
	rows, err := tx.Query(ctx, `SELECT connector_id, first_seen_at, opens_total, ended_by, short_runs FROM connector_health`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		r := &ConnectorHealthRecord{Idle: map[int64]int{}, Status: map[int64]int{}}
		var endedBy []byte
		if err := rows.Scan(&r.ConnectorID, &r.FirstSeen, &r.OpensTotal, &endedBy, &r.ShortRuns); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal(endedBy, &r.EndedBy); err != nil {
			rows.Close()
			return nil, err
		}
		if r.EndedBy == nil {
			r.EndedBy = map[string]int{}
		}
		byID[r.ConnectorID] = r
		order = append(order, r.ConnectorID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	cut := now.Add(-ConnectorHealthKeep).UTC()
	rows, err = tx.Query(ctx,
		`SELECT connector_id,
		        count(*) FILTER (WHERE opened_at >= $1),
		        count(*) FILTER (WHERE ended_at >= $1 AND end_reason <> 'superseded'
		                           AND (end_reason <> 'client_gone' OR ended_at - opened_at < make_interval(secs => $2))),
		        max(opened_at) FILTER (WHERE ended_at IS NULL AND renewed_at >= $3)
		   FROM connector_streams GROUP BY connector_id`,
		cut, short.Seconds(), now.Add(-ConnectorStreamLive).UTC())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var opens, errs int
		var since *time.Time
		if err := rows.Scan(&id, &opens, &errs, &since); err != nil {
			rows.Close()
			return nil, err
		}
		if r := byID[id]; r != nil {
			r.Opens1h, r.Errors1h = opens, errs
			if since != nil {
				r.StreamSince = *since
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = tx.Query(ctx, `SELECT connector_id, minute, idle, status FROM connector_call_minutes WHERE minute >= $1`, cut.Unix()/60)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var min int64
		var idle, status int
		if err := rows.Scan(&id, &min, &idle, &status); err != nil {
			rows.Close()
			return nil, err
		}
		if r := byID[id]; r != nil {
			r.Idle[min], r.Status[min] = idle, status
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]ConnectorHealthRecord, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, nil
}

// ClaimConnectorAlert is one statement: the row is inserted, or taken over only when
// its last send is old enough, so of two replicas sweeping at once one gets a row back.
func (p *Postgres) ClaimConnectorAlert(connectorID, problem string, now time.Time, cooldown time.Duration) (bool, error) {
	tag, err := p.pool.Exec(context.Background(),
		`INSERT INTO connector_alerts (connector_id, problem, sent_at) VALUES ($1, $2, $3)
		 ON CONFLICT (connector_id, problem) DO UPDATE SET sent_at = EXCLUDED.sent_at
		  WHERE connector_alerts.sent_at <= $3::timestamptz - make_interval(secs => $4)`,
		connectorID, problem, now.UTC().Truncate(time.Microsecond), cooldown.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) ReleaseConnectorAlert(connectorID, problem string, claimedAt time.Time) error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM connector_alerts WHERE connector_id = $1 AND problem = $2 AND sent_at = $3`,
		connectorID, problem, claimedAt.UTC().Truncate(time.Microsecond))
	return err
}
