package store

import (
	"context"
	"strings"
	"time"
)

// AdoptedRunPruner deletes adopted runs past retention. Nothing else bounds them: a
// cluster running a workflow every few seconds adds tens of thousands of rows a day.
// It is its own interface, and Memory and Postgres both implement it, so a RunStore stand-in need not.
type AdoptedRunPruner interface {
	// PruneAdoptedRuns deletes adopted runs that SUCCEEDED before succeededBefore and
	// adopted runs that FAILED or ERRORed before failedBefore, aged by when they
	// finished (when they were created if they never recorded it). Dispatched runs
	// and runs in any other phase are never touched. It returns how many went.
	PruneAdoptedRuns(ctx context.Context, succeededBefore, failedBefore time.Time) (int64, error)
}

var (
	_ AdoptedRunPruner = (*Memory)(nil)
	_ AdoptedRunPruner = (*Postgres)(nil)
)

func (m *Memory) PruneAdoptedRuns(_ context.Context, succeededBefore, failedBefore time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, r := range m.runs {
		if adoptedRunExpired(r, succeededBefore, failedBefore) {
			delete(m.runs, id)
			delete(m.stopRequested, id)
			n++
		}
	}
	return n, nil
}

func adoptedRunExpired(r Run, succeededBefore, failedBefore time.Time) bool {
	// The archive keeps these long past retention; pruning one would only have the next read bring it back.
	if !r.Adopted || r.Archived {
		return false
	}
	at := r.CreatedAt
	if r.FinishedAt != nil {
		at = *r.FinishedAt
	}
	switch strings.ToUpper(r.Phase) {
	case "SUCCEEDED":
		return at.Before(succeededBefore)
	case "FAILED", "ERROR":
		return at.Before(failedBefore)
	}
	return false
}

// pruneAdoptedRunsBatch keeps each DELETE short on a small database: a first
// sweep can face a backlog of a hundred thousand rows.
const pruneAdoptedRunsBatch = 1000

// PruneAdoptedRuns implements AdoptedRunPruner over Postgres. created_at is in the
// WHERE as well as the finished age so idx_runs_adopted_created can serve it: a run
// finishes after it is created, so the extra bound never drops a row that is due.
func (p *Postgres) PruneAdoptedRuns(ctx context.Context, succeededBefore, failedBefore time.Time) (int64, error) {
	var total int64
	for {
		tag, err := p.pool.Exec(ctx,
			`DELETE FROM runs WHERE id IN (
			   SELECT id FROM runs
			    WHERE adopted AND NOT archived
			      AND ((upper(phase) = 'SUCCEEDED'
			            AND created_at < $1 AND COALESCE(finished_at, created_at) < $1)
			        OR (upper(phase) IN ('FAILED', 'ERROR')
			            AND created_at < $2 AND COALESCE(finished_at, created_at) < $2))
			    LIMIT $3)`,
			succeededBefore.UTC(), failedBefore.UTC(), pruneAdoptedRunsBatch)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < pruneAdoptedRunsBatch {
			return total, nil
		}
	}
}
