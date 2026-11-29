package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// RecordLogBytes implements LogUsageStore over Postgres. Read-then-write would let
// two replicas read the same counter and both add the same delta, so the read, the
// arithmetic and the swap are one statement: ON CONFLICT takes the row lock, the
// second replica's CASE sees its own reading already stored, and the WHERE drops it.
// RowsAffected is the winner flag, the same signal ClaimCronFire returns.
//
// The second WHERE clause orders readings by when they were taken rather than by
// when they arrive. Without it a reading overtaken in flight is indistinguishable
// from a distributor restart, and the ELSE above bills the whole lifetime counter.
// A NULL counter_read_at has nothing to be ordered against, so the next reading
// is let through.
//
// bytes and last_counter are BIGINT because Postgres has no unsigned 64-bit type.
// Overflowing the signed half would need one team to push 9 exabytes in a month.
func (p *Postgres) RecordLogBytes(teamID string, periodStart time.Time, observed uint64, readAt time.Time) (bool, error) {
	if err := p.requireOwner(teamID); err != nil {
		return false, err
	}
	tag, err := p.pool.Exec(context.Background(),
		`INSERT INTO log_usage (team_id, period_start, bytes, last_counter, updated_at, measured_from, counter_read_at)
		 VALUES ($1, $2, 0, $3, now(), now(), $4)
		 ON CONFLICT (team_id, period_start) DO UPDATE
		 SET bytes = log_usage.bytes + CASE
		         WHEN EXCLUDED.last_counter >= log_usage.last_counter
		         THEN EXCLUDED.last_counter - log_usage.last_counter
		         ELSE EXCLUDED.last_counter
		     END,
		     last_counter = EXCLUDED.last_counter,
		     counter_read_at = EXCLUDED.counter_read_at,
		     updated_at = now()
		 WHERE log_usage.last_counter <> EXCLUDED.last_counter
		   AND (log_usage.counter_read_at IS NULL
		        OR EXCLUDED.counter_read_at > log_usage.counter_read_at)`,
		teamID, periodStart.UTC(), int64(observed), readAt.UTC())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// GetLogUsage implements LogUsageStore over Postgres. A team with no row for the
// period reads back zero rather than an error.
//
// measured_from and counter_read_at scan through pointers because both are
// nullable: a row without a timestamp reads back as nil.
func (p *Postgres) GetLogUsage(teamID string, periodStart time.Time) (LogUsage, error) {
	var (
		u                           LogUsage
		bytes, lastCounter          int64
		measuredFrom, counterReadAt *time.Time
	)
	err := p.pool.QueryRow(context.Background(),
		`SELECT team_id, period_start, bytes, last_counter, updated_at, measured_from, counter_read_at
		 FROM log_usage WHERE team_id = $1 AND period_start = $2`,
		teamID, periodStart.UTC()).
		Scan(&u.TeamID, &u.PeriodStart, &bytes, &lastCounter, &u.UpdatedAt, &measuredFrom, &counterReadAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return LogUsage{}, nil
	}
	if err != nil {
		return LogUsage{}, err
	}
	u.Bytes = uint64(bytes)
	u.LastCounter = uint64(lastCounter)
	if measuredFrom != nil {
		u.MeasuredFrom = *measuredFrom
	}
	if counterReadAt != nil {
		u.CounterReadAt = *counterReadAt
	}
	return u, nil
}

// EverMeteredLogs implements LogUsageStore over Postgres, off the primary key's
// team_id prefix.
func (p *Postgres) EverMeteredLogs(teamID string) (bool, error) {
	var ok bool
	err := p.pool.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM log_usage WHERE team_id = $1)`, teamID).Scan(&ok)
	return ok, err
}

// LogUsageSince implements LogUsageStore over Postgres, off the primary key.
func (p *Postgres) LogUsageSince(teamID string, fromPeriod time.Time) ([]LogUsage, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT team_id, period_start, bytes, last_counter, updated_at, measured_from, counter_read_at
		 FROM log_usage WHERE team_id = $1 AND period_start >= $2
		 ORDER BY period_start DESC`, teamID, fromPeriod.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LogUsage{}
	for rows.Next() {
		var (
			u                           LogUsage
			bytes, lastCounter          int64
			measuredFrom, counterReadAt *time.Time
		)
		if err := rows.Scan(&u.TeamID, &u.PeriodStart, &bytes, &lastCounter, &u.UpdatedAt, &measuredFrom, &counterReadAt); err != nil {
			return nil, err
		}
		u.Bytes = uint64(bytes)
		u.LastCounter = uint64(lastCounter)
		if measuredFrom != nil {
			u.MeasuredFrom = *measuredFrom
		}
		if counterReadAt != nil {
			u.CounterReadAt = *counterReadAt
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ClaimLogUsageReport implements LogUsageStore over Postgres. The IS NULL in the
// WHERE is the whole compare-and-swap: whichever replica's UPDATE lands first
// affects one row, and every other one affects none.
func (p *Postgres) ClaimLogUsageReport(teamID string, periodStart time.Time) (bool, error) {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE log_usage SET reported_at = now()
		 WHERE team_id = $1 AND period_start = $2 AND reported_at IS NULL`,
		teamID, periodStart.UTC())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// LogBytesByTeam implements AdminStore: team_id -> bytes for one period, across
// every team. One scan of a table holding a row per team per month, so the
// admin dashboard reads it the way it reads the workflow and run counts beside
// it, rather than asking once per team.
func (p *Postgres) LogBytesByTeam(periodStart time.Time) (map[string]uint64, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT team_id, bytes FROM log_usage WHERE period_start = $1`, periodStart.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]uint64{}
	for rows.Next() {
		var team string
		var b int64
		if err := rows.Scan(&team, &b); err != nil {
			return nil, err
		}
		out[team] = uint64(b)
	}
	return out, rows.Err()
}
