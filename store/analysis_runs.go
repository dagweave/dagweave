package store

import (
	"context"
	"sort"
	"time"
)

// analysisFields is the list columns plus the node list: what the analysis page
// reads per run, without the manifest, params, artifacts and logs a list row skips.
var analysisFields = func() []runField {
	out := []runField{}
	for _, f := range runFields {
		if f.onList || f.column == "nodes" {
			out = append(out, f)
		}
	}
	return out
}()

var analysisColumns = columnList(analysisFields)

func (m *Memory) AnalysisRuns(ownerID string, since time.Time, limit int) ([]Run, error) {
	m.mu.RLock()
	out := []Run{}
	for _, r := range m.runs {
		if r.OwnerID != ownerID || !aggregated(r) || r.CreatedAt.Before(since) {
			continue
		}
		out = append(out, r)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (p *Postgres) AnalysisRuns(ownerID string, since time.Time, limit int) ([]Run, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+analysisColumns+` FROM runs
		 WHERE owner_id = $1 AND created_at >= $2 AND NOT test AND NOT adopted
		   AND upper(phase) <> 'QUEUED' AND `+sqlNotLocalPrivate+`
		 ORDER BY created_at DESC
		 LIMIT $3`,
		ownerID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRunFields(rows, analysisFields)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// WorkflowHealthOf is the aggregation WorkflowsHealth runs per workflow, for a
// caller that already holds the runs: the same counts, success rate and p50/p95
// over succeeded runs, so a window cut in Go and one cut in SQL agree.
func WorkflowHealthOf(workflowID string, rows []Run, mid time.Time) WorkflowHealth {
	return computeWorkflowHealth(workflowID, rows, mid)
}

// PercentileCont is the linear-interpolated percentile over sorted values, the
// one Postgres percentile_cont and the Memory store use.
func PercentileCont(sorted []float64, p float64) float64 { return percentileCont(sorted, p) }
