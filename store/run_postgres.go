package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (p *Postgres) CreateRun(r Run) (string, error) {
	if err := p.requireOwner(r.OwnerID); err != nil {
		return "", err
	}
	if r.ID == "" {
		id, err := newID()
		if err != nil {
			return "", err
		}
		r.ID = id
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	// A nil slice writes NULL, and the column's default never applies once it is named.
	if r.TeamIDs == nil {
		r.TeamIDs = []string{}
	}
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO runs (`+runColumns+`)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,
		         $20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,
		         COALESCE(NULLIF($35, ''), `+localOwnerOf("$3")+`), $36, $37, $38, $39, $40, $41, $42, $43, $44, $45, $46, $47, $48, $49, $50)`,
		r.ID, r.OwnerID, r.ConnectorID, r.WorkflowID, r.TriggerID, r.CommandID,
		r.ArgoNamespace, r.ArgoName, r.ArgoUID, r.ArgoInstanceID, r.Phase, r.Message,
		r.Progress, r.Nodes, r.Artifacts, r.Logs, r.StartedAt, r.FinishedAt, r.CreatedAt,
		r.Source, r.ActorID, r.Resources, r.RootCauseNode, r.RootCauseMessage, r.Params, r.Test,
		r.Manifest, r.Adopted, r.IRHash, r.TeamIDs, r.DispatchedAt, r.Placement,
		r.InputArtifacts, r.UploadArtifacts, r.LocalOwnerUserID, r.SharedAt, r.TraceID,
		r.TriggeredBy, r.Annotations, r.Outputs, r.GitSource, r.Archived, r.ParentRunID, r.StartFingerprint, r.AwaitingStep, r.Decisions,
		r.StopRequested, r.StoppedBy, r.Suspended, r.NodeStarts)
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

// localOwnerOf is the SQL for the owner of the connector named by param when it
// is somebody's machine, and the empty string otherwise.
func localOwnerOf(param string) string {
	return `COALESCE((SELECT owner_user_id FROM connectors WHERE id = ` + param + ` AND kind = 'local'), '')`
}

// The SQL forms of localPrivate and visibleTo in run.go.
const sqlNotLocalPrivate = `(local_owner_user_id = '' OR shared_at IS NOT NULL)`

// sqlNotWaiting is Run.Waiting() == "".
const sqlNotWaiting = `NOT (awaiting_step <> '' AND ` + sqlNotRejected + `)`

// sqlPhaseFilter is phaseFilterMatches over the phase column, for a text parameter.
func sqlPhaseFilter(param string) string {
	return `(` + param + ` = ''
	 OR (lower(` + param + `) = 'failed' AND upper(phase) IN ('FAILED', 'ERROR') AND ` + sqlNotRejected + `)
	 OR (lower(` + param + `) = 'rejected' AND upper(phase) IN ('PENDING', 'RUNNING', 'FAILED', 'ERROR') AND NOT (` + sqlNotRejected + `))
	 OR (lower(` + param + `) = 'running' AND upper(phase) IN ('RUNNING', 'PENDING') AND ` + sqlNotWaiting + `)
	 OR (lower(` + param + `) = 'approval' AND awaiting_step <> '' AND ` + sqlNotRejected + `)
	 OR (lower(` + param + `) NOT IN ('failed', 'rejected', 'running', 'approval') AND upper(phase) = upper(` + param + `)))`
}

// sqlRunFilter is RunFilter.matches over a runs row, for its parameters.
func sqlRunFilter(phase, connector, since, namespace, prefix, archived, workflow, until string) string {
	return sqlPhaseFilter(phase) + ` AND (` + connector + ` = '' OR connector_id = ` + connector + `)
	 AND (` + workflow + ` = '' OR workflow_id = ` + workflow + `)
	 AND (` + namespace + ` = '' OR argo_namespace = ` + namespace + `)
	 AND starts_with(argo_name, ` + prefix + `)
	 AND (` + archived + ` = '' OR (` + archived + ` = 'only') = archived)
	 AND created_at >= ` + since + `
	 AND (` + until + `::timestamptz IS NULL OR created_at < ` + until + `)`
}

// untilArg is RunFilter.Until for sqlRunFilter, NULL when it is zero.
func untilArg(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func sqlVisibleTo(viewerParam string) string {
	return `(local_owner_user_id = '' OR shared_at IS NOT NULL OR local_owner_user_id = ` + viewerParam + `)`
}

func (p *Postgres) SetRunManifest(id, ownerID, manifest, irHash string) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE runs SET manifest = $3, ir_hash = $4 WHERE id = $1 AND owner_id = $2`,
		id, ownerID, manifest, irHash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) GetRun(id, ownerID string) (Run, error) {
	if !textID(id) {
		return Run{}, ErrNotFound
	}
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+runColumns+` FROM runs WHERE id = $1 AND owner_id = $2`, id, ownerID)
	r, err := scanRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return r, err
}

// The narrowing is Postgres's rather than the caller's because the two lists are
// most of what the row weighs: filtering in Go would still detoast and ship them.
func (p *Postgres) GetRunForNodeLogs(id, ownerID, nodeID string) (Run, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+runNodeLogColumns+` FROM runs WHERE id = $1 AND owner_id = $2`, id, ownerID, nodeID)
	r, err := scanRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return r, err
}

func (p *Postgres) ListRuns(ownerID string) ([]Run, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runListColumns+` FROM runs WHERE owner_id = $1 ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRunListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Four columns and a DISTINCT, against the same rows ListRuns walks. The scan is
// still every run the owner has, but far less crosses the wire, sits in the pgx
// buffer or ends up in the slice the caller folds into a set.
func (p *Postgres) ListRunLocations(ownerID string) ([]RunLocation, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT DISTINCT argo_instance_id, argo_namespace, phase, adopted FROM runs
		 WHERE owner_id = $1`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunLocation{}
	for rows.Next() {
		var l RunLocation
		if err := rows.Scan(&l.ArgoInstanceID, &l.ArgoNamespace, &l.Phase, &l.Adopted); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sortRunLocations(out)
	return out, nil
}

func (p *Postgres) ListRunsPaged(ownerID, viewerID string, limit, offset int, includeTest bool, f RunFilter) ([]Run, error) {
	limit, offset = normRunPage(limit, offset)
	// includeTest false (the default) hides test runs from the real Executions
	// history.
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runListColumns+` FROM runs WHERE owner_id = $1 AND ($4 OR NOT test) AND NOT adopted
		   AND `+sqlVisibleTo("$5")+`
		   AND `+sqlRunFilter("$6", "$7", "$8", "$9", "$10", "$11", "$12", "$13")+`
		 ORDER BY created_at DESC LIMIT $2 OFFSET $3`, ownerID, limit, offset, includeTest, viewerID,
		f.Phase, f.ConnectorID, f.Since, f.Namespace, f.NamePrefix, f.Archived, f.WorkflowID, untilArg(f.Until))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRunListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) ListAdoptedRuns(ownerID, viewerID string, connectorIDs []string, limit, offset int, f RunFilter) ([]Run, error) {
	if connectorIDs == nil {
		connectorIDs = []string{}
	}
	limit, offset = normRunPage(limit, offset)
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runListColumns+` FROM runs
		 WHERE owner_id = $1 AND adopted
		   AND ((local_owner_user_id = '' AND connector_id = ANY($4))
		        OR (local_owner_user_id <> '' AND `+sqlVisibleTo("$5")+`))
		   AND `+sqlRunFilter("$6", "$7", "$8", "$9", "$10", "$11", "$12", "$13")+`
		 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
		ownerID, limit, offset, connectorIDs, viewerID, f.Phase, f.ConnectorID, f.Since, f.Namespace, f.NamePrefix, f.Archived, f.WorkflowID, untilArg(f.Until))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRunListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) ListRunsByWorkflow(ownerID, workflowID, phase string, includeTest bool, since time.Time, limit, offset int, adoptedFrom []string) ([]Run, error) {
	if adoptedFrom == nil {
		adoptedFrom = []string{}
	}
	limit, offset = normRunPage(limit, offset)
	// An empty phase ('') matches every row. The special filter "failed" matches
	// both terminal-failure phases (FAILED and ERROR), so the Executions "Failed"
	// tab shows an errored run too; any other set phase filters case-insensitively
	// on an exact match (mirrors phaseFilterMatches in the Memory store). includeTest
	// false (the default) also hides test runs.
	// The zero time predates every row, so an unset $7 is not a filter.
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runListColumns+` FROM runs
		 WHERE owner_id = $1 AND workflow_id = $2 AND ($6 OR NOT test)
		   AND (NOT adopted OR (local_owner_user_id = '' AND connector_id = ANY($8)))
		   AND `+sqlNotLocalPrivate+`
		   AND created_at >= $7
		   AND `+sqlPhaseFilter("$3")+`
		 ORDER BY created_at DESC
		 LIMIT $4 OFFSET $5`,
		ownerID, workflowID, phase, limit, offset, includeTest, since, adoptedFrom)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRunListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// The aggregates below keep queued runs out of every figure (see `aggregated` in
// run.go): a run that has not been dispatched has no outcome to average. Queued
// runs are counted separately into Queued so the figures account for every row
// the run list shows. That is why the exclusion is a FILTER on each aggregate and
// not a WHERE predicate: the queued rows have to reach the query to be counted.
func (p *Postgres) WorkflowMetrics(ownerID, workflowID string, since time.Time) (RunMetrics, error) {
	var m RunMetrics

	// Terminal-phase counts + success rate + runtime percentiles over successes, in
	// one pass. percentile_cont over the SUCCEEDED durations matches the Memory
	// store's linear-interpolated percentileCont, so both backends agree.
	// The failures get a median of their own, never mixed into the ones above.
	err := p.pool.QueryRow(context.Background(),
		`SELECT
		   count(*) FILTER (WHERE upper(phase) <> 'QUEUED'),
		   count(*) FILTER (WHERE upper(phase) = 'SUCCEEDED'),
		   count(*) FILTER (WHERE upper(phase) = 'FAILED' AND `+sqlNotRejected+`),
		   count(*) FILTER (WHERE upper(phase) = 'ERROR' AND `+sqlNotRejected+`),
		   COALESCE(avg(EXTRACT(EPOCH FROM finished_at - started_at))
		     FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		   COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		     FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		   COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		     FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		   count(*) FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL),
		   COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		     FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+` AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		   count(*) FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+` AND started_at IS NOT NULL AND finished_at IS NOT NULL),
		   count(*) FILTER (WHERE upper(phase) = 'QUEUED'),
		   count(*) FILTER (WHERE upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED','QUEUED') AND `+sqlNotWaiting+`),
		   count(*) FILTER (WHERE upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED','QUEUED') AND NOT (`+sqlNotWaiting+`))
		 FROM runs
		 WHERE owner_id = $1 AND workflow_id = $2 AND created_at >= $3 AND NOT test AND NOT adopted
		   AND (local_owner_user_id = '' OR shared_at IS NOT NULL)`,
		ownerID, workflowID, since).Scan(
		&m.Total, &m.Succeeded, &m.Failed, &m.Errored,
		&m.RuntimeAvgSec, &m.RuntimeP50Sec, &m.RuntimeP95Sec, &m.RuntimeSamples,
		&m.FailedRuntimeP50Sec, &m.FailedRuntimeSamples, &m.Queued, &m.Running, &m.NeedsApproval)
	if err != nil {
		return RunMetrics{}, err
	}
	if terminal := m.Succeeded + m.Failed + m.Errored; terminal > 0 {
		m.SuccessRate = float64(m.Succeeded) / float64(terminal)
	}

	// Runs-over-time: count + failure count bucketed by UTC day.
	m.Daily = []RunDayBucket{}
	dayRows, err := p.pool.Query(context.Background(),
		`SELECT date_trunc('day', created_at AT TIME ZONE 'UTC') AS day,
		        count(*),
		        count(*) FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+`)
		 FROM runs
		 WHERE owner_id = $1 AND workflow_id = $2 AND created_at >= $3 AND NOT test AND NOT adopted
		   AND (local_owner_user_id = '' OR shared_at IS NOT NULL)
		   AND upper(phase) <> 'QUEUED'
		 GROUP BY day ORDER BY day`,
		ownerID, workflowID, since)
	if err != nil {
		return RunMetrics{}, err
	}
	for dayRows.Next() {
		var b RunDayBucket
		if err := dayRows.Scan(&b.Day, &b.Count, &b.Failures); err != nil {
			dayRows.Close()
			return RunMetrics{}, err
		}
		m.Daily = append(m.Daily, b)
	}
	dayRows.Close()
	if err := dayRows.Err(); err != nil {
		return RunMetrics{}, err
	}

	// Trigger-source breakdown.
	m.Sources = []RunSourceCount{}
	srcRows, err := p.pool.Query(context.Background(),
		`SELECT source, count(*)
		 FROM runs
		 WHERE owner_id = $1 AND workflow_id = $2 AND created_at >= $3 AND NOT test AND NOT adopted
		   AND (local_owner_user_id = '' OR shared_at IS NOT NULL)
		   AND upper(phase) <> 'QUEUED'
		 GROUP BY source ORDER BY source`,
		ownerID, workflowID, since)
	if err != nil {
		return RunMetrics{}, err
	}
	for srcRows.Next() {
		var sc RunSourceCount
		if err := srcRows.Scan(&sc.Source, &sc.Count); err != nil {
			srcRows.Close()
			return RunMetrics{}, err
		}
		m.Sources = append(m.Sources, sc)
	}
	srcRows.Close()
	if err := srcRows.Err(); err != nil {
		return RunMetrics{}, err
	}
	return m, nil
}

func (p *Postgres) OwnerMetrics(ownerID string, since time.Time) (RunMetrics, error) {
	var m RunMetrics

	// Same aggregation as WorkflowMetrics, but across ALL of the owner's workflows
	// (no workflow_id predicate). Owner-scoped.
	err := p.pool.QueryRow(context.Background(),
		`SELECT
		   count(*) FILTER (WHERE upper(phase) <> 'QUEUED'),
		   count(*) FILTER (WHERE upper(phase) = 'SUCCEEDED'),
		   count(*) FILTER (WHERE upper(phase) = 'FAILED' AND `+sqlNotRejected+`),
		   count(*) FILTER (WHERE upper(phase) = 'ERROR' AND `+sqlNotRejected+`),
		   COALESCE(avg(EXTRACT(EPOCH FROM finished_at - started_at))
		     FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		   COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		     FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		   COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		     FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		   count(*) FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL),
		   COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		     FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+` AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		   count(*) FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+` AND started_at IS NOT NULL AND finished_at IS NOT NULL),
		   count(*) FILTER (WHERE upper(phase) = 'QUEUED'),
		   count(*) FILTER (WHERE upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED','QUEUED') AND `+sqlNotWaiting+`),
		   count(*) FILTER (WHERE upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED','QUEUED') AND NOT (`+sqlNotWaiting+`))
		 FROM runs
		 WHERE owner_id = $1 AND created_at >= $2 AND NOT test AND NOT adopted
		   AND (local_owner_user_id = '' OR shared_at IS NOT NULL)`,
		ownerID, since).Scan(
		&m.Total, &m.Succeeded, &m.Failed, &m.Errored,
		&m.RuntimeAvgSec, &m.RuntimeP50Sec, &m.RuntimeP95Sec, &m.RuntimeSamples,
		&m.FailedRuntimeP50Sec, &m.FailedRuntimeSamples, &m.Queued, &m.Running, &m.NeedsApproval)
	if err != nil {
		return RunMetrics{}, err
	}
	if terminal := m.Succeeded + m.Failed + m.Errored; terminal > 0 {
		m.SuccessRate = float64(m.Succeeded) / float64(terminal)
	}

	// Runs-over-time: count + failure count bucketed by UTC day.
	m.Daily = []RunDayBucket{}
	dayRows, err := p.pool.Query(context.Background(),
		`SELECT date_trunc('day', created_at AT TIME ZONE 'UTC') AS day,
		        count(*),
		        count(*) FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+`)
		 FROM runs
		 WHERE owner_id = $1 AND created_at >= $2 AND NOT test AND NOT adopted
		   AND (local_owner_user_id = '' OR shared_at IS NOT NULL)
		   AND upper(phase) <> 'QUEUED'
		 GROUP BY day ORDER BY day`,
		ownerID, since)
	if err != nil {
		return RunMetrics{}, err
	}
	for dayRows.Next() {
		var b RunDayBucket
		if err := dayRows.Scan(&b.Day, &b.Count, &b.Failures); err != nil {
			dayRows.Close()
			return RunMetrics{}, err
		}
		m.Daily = append(m.Daily, b)
	}
	dayRows.Close()
	if err := dayRows.Err(); err != nil {
		return RunMetrics{}, err
	}

	// Trigger-source breakdown.
	m.Sources = []RunSourceCount{}
	srcRows, err := p.pool.Query(context.Background(),
		`SELECT source, count(*)
		 FROM runs
		 WHERE owner_id = $1 AND created_at >= $2 AND NOT test AND NOT adopted
		   AND (local_owner_user_id = '' OR shared_at IS NOT NULL)
		   AND upper(phase) <> 'QUEUED'
		 GROUP BY source ORDER BY source`,
		ownerID, since)
	if err != nil {
		return RunMetrics{}, err
	}
	for srcRows.Next() {
		var sc RunSourceCount
		if err := srcRows.Scan(&sc.Source, &sc.Count); err != nil {
			srcRows.Close()
			return RunMetrics{}, err
		}
		m.Sources = append(m.Sources, sc)
	}
	srcRows.Close()
	if err := srcRows.Err(); err != nil {
		return RunMetrics{}, err
	}
	return m, nil
}

func (p *Postgres) WorkflowsHealth(ownerID string, since, mid time.Time) ([]WorkflowHealth, error) {
	// Percentiles are per workflow_id; pooling them would blur the workflows together.
	rows, err := p.pool.Query(context.Background(),
		`SELECT workflow_id,
		        count(*) FILTER (WHERE upper(phase) <> 'QUEUED'),
		        count(*) FILTER (WHERE upper(phase) = 'SUCCEEDED'),
		        count(*) FILTER (WHERE upper(phase) = 'FAILED' AND `+sqlNotRejected+`),
		        count(*) FILTER (WHERE upper(phase) = 'ERROR' AND `+sqlNotRejected+`),
		        count(*) FILTER (WHERE upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED','QUEUED') AND `+sqlNotWaiting+`),
		        count(*) FILTER (WHERE upper(phase) = 'QUEUED'),
		        count(*) FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL),
		        COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		          FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		        COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		          FILTER (WHERE upper(phase) = 'SUCCEEDED' AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		        COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at))
		          FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+` AND started_at IS NOT NULL AND finished_at IS NOT NULL), 0),
		        count(*) FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+` AND started_at IS NOT NULL AND finished_at IS NOT NULL),
		        count(*) FILTER (WHERE created_at >= $3 AND upper(phase) IN ('SUCCEEDED','FAILED','ERROR') AND `+sqlNotRejected+`),
		        count(*) FILTER (WHERE created_at >= $3 AND upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+`),
		        count(*) FILTER (WHERE created_at <  $3 AND upper(phase) IN ('SUCCEEDED','FAILED','ERROR') AND `+sqlNotRejected+`),
		        count(*) FILTER (WHERE created_at <  $3 AND upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+`),
		        max(created_at) FILTER (WHERE upper(phase) <> 'QUEUED'),
		        count(*) FILTER (WHERE NOT (`+sqlNotWaiting+`))
		 FROM runs
		 WHERE owner_id = $1 AND created_at >= $2 AND NOT test AND NOT adopted
		   AND (local_owner_user_id = '' OR shared_at IS NOT NULL)
		 GROUP BY workflow_id ORDER BY workflow_id`,
		ownerID, since, mid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []WorkflowHealth{}
	for rows.Next() {
		var h WorkflowHealth
		var last *time.Time
		if err := rows.Scan(&h.WorkflowID, &h.Total, &h.Succeeded, &h.Failed, &h.Errored,
			&h.Running, &h.Queued, &h.RuntimeSamples, &h.RuntimeP50Sec, &h.RuntimeP95Sec,
			&h.FailedRuntimeP50Sec, &h.FailedRuntimeSamples,
			&h.RecentTerminal, &h.RecentFailed, &h.PriorTerminal, &h.PriorFailed, &last, &h.NeedsApproval); err != nil {
			return nil, err
		}
		h.LastRunAt = last
		if terminal := h.Succeeded + h.Failed + h.Errored; terminal > 0 {
			h.SuccessRate = float64(h.Succeeded) / float64(terminal)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// WorkflowsRunSeries is the population behind WorkflowsHealth's Total, grouped by
// bucket as well as by workflow: one query for the whole table, not one per row.
// Same owner and same since, so it rides idx_runs_owner too. It drops the queued
// runs in the WHERE where the query above only keeps them out of Total: a row's
// buckets have to sum to the Total beside them, and a run that has not been sent
// anywhere has no time to be drawn at.
func (p *Postgres) WorkflowsRunSeries(ownerID string, since time.Time, bucket time.Duration, count int) ([]WorkflowRunSeries, error) {
	if count <= 0 || bucket <= 0 {
		return []WorkflowRunSeries{}, nil
	}
	rows, err := p.pool.Query(context.Background(),
		`SELECT workflow_id,
		        floor(EXTRACT(EPOCH FROM created_at - $2)::float8 / $3)::bigint AS bucket,
		        count(*),
		        count(*) FILTER (WHERE upper(phase) IN ('FAILED','ERROR') AND `+sqlNotRejected+`),
		        count(*) FILTER (WHERE upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED'))
		 FROM runs
		 WHERE owner_id = $1 AND created_at >= $2 AND NOT test AND NOT adopted
		   AND (local_owner_user_id = '' OR shared_at IS NOT NULL)
		   AND upper(phase) <> 'QUEUED'
		 GROUP BY workflow_id, bucket ORDER BY workflow_id, bucket`,
		ownerID, since, bucket.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	series := map[string][]RunBucket{}
	order := []string{}
	for rows.Next() {
		var id string
		var idx int64
		var b RunBucket
		if err := rows.Scan(&id, &idx, &b.Total, &b.Failed, &b.Running); err != nil {
			return nil, err
		}
		buckets, ok := series[id]
		if !ok {
			buckets = make([]RunBucket, count)
			series[id] = buckets
			order = append(order, id)
		}
		// A run created after the caller read its clock still belongs to the last bucket.
		if idx >= int64(count) {
			idx = int64(count - 1)
		}
		buckets[idx].Total += b.Total
		buckets[idx].Failed += b.Failed
		buckets[idx].Running += b.Running
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]WorkflowRunSeries, 0, len(order))
	for _, id := range order {
		out = append(out, WorkflowRunSeries{WorkflowID: id, Buckets: series[id]})
	}
	return out, nil
}

func (p *Postgres) PreviousSuccess(ownerID, workflowID string, before time.Time) (Run, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+runColumns+` FROM runs
		 WHERE owner_id = $1 AND workflow_id = $2 AND COALESCE(started_at, created_at) < $3 AND NOT test AND NOT adopted
		   AND upper(phase) = 'SUCCEEDED' AND `+sqlNotLocalPrivate+`
		 ORDER BY COALESCE(started_at, created_at) DESC, created_at DESC LIMIT 1`,
		ownerID, workflowID, before)
	r, err := scanRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return r, err
}

func (p *Postgres) StuckPendingRuns(before time.Time) ([]Run, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runColumns+` FROM runs
		 WHERE upper(phase) = 'PENDING' AND COALESCE(dispatched_at, created_at) <= $1 AND NOT adopted
		 ORDER BY created_at DESC`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) ListQueuedRuns() ([]Run, error) {
	// created_at then id, so two runs recorded in the same instant still have an order.
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runColumns+` FROM runs
		 WHERE upper(phase) = 'QUEUED'
		 ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) LatestTriggerRuns(ownerID string, triggerIDs []string) (map[string]string, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT DISTINCT ON (trigger_id) trigger_id, id FROM runs
		 WHERE trigger_id = ANY($2) AND trigger_id <> '' AND owner_id = $1
		 ORDER BY trigger_id, created_at DESC`,
		ownerID, triggerIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var trigger, run string
		if err := rows.Scan(&trigger, &run); err != nil {
			return nil, err
		}
		out[trigger] = run
	}
	return out, rows.Err()
}

func (p *Postgres) LiveTriggerRuns(ownerID, triggerID string) ([]Run, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runListColumns+` FROM runs
		 WHERE trigger_id = $2 AND trigger_id <> '' AND owner_id = $1
		   AND upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED')
		 ORDER BY created_at`,
		ownerID, triggerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRunListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) LiveWorkflowRuns(ownerID, workflowID string) ([]Run, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runListColumns+` FROM runs
		 WHERE workflow_id = $2 AND workflow_id <> '' AND owner_id = $1
		   AND upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED')
		 ORDER BY created_at`,
		ownerID, workflowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRunListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) CountUnschedulableRunsOnCluster(connectorID, argoInstanceID string) (int, error) {
	var n int
	// Containment holds however many stuck pods a run has, so this counts runs.
	err := p.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM runs
		 WHERE connector_id = $1 AND ($2 = '' OR argo_instance_id = $2)
		   AND upper(phase) NOT IN ('SUCCEEDED','FAILED','ERROR','SUPERSEDED','QUEUED')
		   AND nodes @> $3::jsonb`,
		connectorID, argoInstanceID,
		`[{"wait":{"kind":"`+NodeWaitUnschedulable+`"}}]`).Scan(&n)
	return n, err
}

// rfc3339Pattern is the set of timestamp strings this query will cast. Postgres
// has no try-cast, so one malformed node in one blob would error the whole
// aggregate; the regex is the guard. It admits exactly what Go's time.RFC3339 admits
// in podWaits, since anything looser would let Postgres measure a node the memory
// store skips.
const rfc3339Pattern = `^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`

// ClusterPodWait aggregates in SQL rather than shipping the blobs to Go, so an
// idle cluster costs one row back instead of every run it ever held.
//
// jsonb_array_elements errors on a blob that is not an array, and a run whose
// connector never reported nodes holds a null, so the CASE stands in an empty
// array rather than letting one such row fail the cluster's whole answer. The
// count comes from the same subquery as the median, after the skew filter, so
// Samples is exactly what the median was taken over.
func (p *Postgres) ClusterPodWait(connectorID, argoInstanceID string, since time.Time) (ClusterPodWait, error) {
	var (
		samples int
		seconds float64
	)
	err := p.pool.QueryRow(context.Background(),
		`SELECT count(*), COALESCE(percentile_disc(0.5) WITHIN GROUP (ORDER BY w), 0)
		 FROM (
		   SELECT EXTRACT(EPOCH FROM
		            (n->>'containerStartedAt')::timestamptz
		            - (n->>'startedAt')::timestamptz) AS w
		   FROM runs
		   CROSS JOIN LATERAL jsonb_array_elements(
		     CASE WHEN jsonb_typeof(nodes) = 'array' THEN nodes ELSE '[]'::jsonb END) AS n
		   WHERE connector_id = $1 AND ($2 = '' OR argo_instance_id = $2)
		     AND created_at >= $3
		     AND n->>'startedAt' ~ $4
		     AND n->>'containerStartedAt' ~ $4
		 ) s
		 WHERE w >= 0`,
		connectorID, argoInstanceID, since, rfc3339Pattern).Scan(&samples, &seconds)
	if err != nil {
		return ClusterPodWait{}, err
	}
	return ClusterPodWait{Typical: time.Duration(seconds * float64(time.Second)), Samples: samples}, nil
}

func (p *Postgres) LastRankedTargets(ownerID string) ([]RunTarget, error) {
	var raw []byte
	err := p.pool.QueryRow(context.Background(),
		`SELECT placement FROM runs
		 WHERE owner_id = $1 AND jsonb_array_length(COALESCE(placement->'ranked', '[]'::jsonb)) > 0
		 ORDER BY created_at DESC, id DESC
		 LIMIT 1`, ownerID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return DecodePlacement(raw).Ranked, nil
}

func (p *Postgres) ClaimQueuedRun(id, ownerID, commandID string, at time.Time, to RunDispatch) (Run, error) {
	// The phase predicate is the compare-and-swap: a second claimer updates no row.
	row := p.pool.QueryRow(context.Background(),
		`UPDATE runs SET phase = 'PENDING', command_id = $3, dispatched_at = $4,
		        connector_id = $5, argo_instance_id = $6, argo_namespace = $7, placement = $8
		 WHERE id = $1 AND owner_id = $2 AND upper(phase) = 'QUEUED'
		 RETURNING `+runColumns,
		id, ownerID, commandID, at, to.ConnectorID, to.ArgoInstanceID, to.Namespace, to.Placement)
	r, err := scanRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return r, err
}

func (p *Postgres) changeRunControl(set string, args ...any) error {
	tag, err := p.pool.Exec(context.Background(), `UPDATE runs SET `+set+` WHERE id = $1 AND owner_id = $2`, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) MarkRunStopRequested(id, ownerID, by string) error {
	return p.changeRunControl(`stop_requested = true, stopped_by = $3, suspended = false`, id, ownerID, by)
}

func (p *Postgres) ClearRunStop(id, ownerID string) error {
	return p.changeRunControl(`stop_requested = false, stopped_by = '', suspended = false`, id, ownerID)
}

func (p *Postgres) SetRunSuspended(id, ownerID string, suspended bool) error {
	return p.changeRunControl(`suspended = $3`, id, ownerID, suspended)
}

func (p *Postgres) RunStopRequested(id, ownerID string) (bool, error) {
	var requested bool
	err := p.pool.QueryRow(context.Background(),
		`SELECT stop_requested FROM runs WHERE id = $1 AND owner_id = $2`, id, ownerID).Scan(&requested)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	return requested, err
}

func (p *Postgres) DeleteQueuedRun(id, ownerID string) error {
	tag, err := p.pool.Exec(context.Background(),
		`DELETE FROM runs WHERE id = $1 AND owner_id = $2 AND upper(phase) = 'QUEUED'`,
		id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) SupersedeRun(id, ownerID, byRunID string, at time.Time) (Run, error) {
	row := p.pool.QueryRow(context.Background(),
		`UPDATE runs SET phase = $4, message = $5, finished_at = $3
		 WHERE id = $1 AND owner_id = $2 AND upper(phase) IN ('', 'PENDING', 'FAILED', 'ERROR')
		 RETURNING `+runColumns,
		id, ownerID, at, PhaseSuperseded, SupersededMessage(byRunID))
	r, err := scanRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return r, err
}

func (p *Postgres) UpdateRunStatus(u RunStatusUpdate) (Run, error) {
	r, err := p.patchRun(u)
	if !errors.Is(err, ErrNotFound) || !adoptable(u) {
		return r, err
	}
	id, err := newID()
	if err != nil {
		return Run{}, err
	}
	// Identity only, so the patch that follows sees a blank prior phase and a workflow first seen already failed still reads as the transition that mails.
	if _, err := p.pool.Exec(context.Background(),
		`INSERT INTO runs (id, owner_id, connector_id, argo_uid, adopted, archived, created_at, local_owner_user_id)
		 VALUES ($1, $2, $3, $4, true, $5, $6, `+localOwnerOf("$3")+`)
		 ON CONFLICT DO NOTHING`,
		id, u.OwnerID, u.ConnectorID, u.ArgoUID, u.Archived, adoptedAt(u)); err != nil {
		return Run{}, err
	}
	// A conflict means a concurrent report won the race; its row is the one to patch.
	r, err = p.patchRun(u)
	if err != nil || !r.Adopted || r.WorkflowID != "" {
		return r, err
	}
	// A child of a schedule we deployed belongs to that schedule's workflow.
	wf, err := p.linkScheduledRun(r.ID)
	if err != nil {
		return Run{}, err
	}
	r.WorkflowID = wf
	return r, nil
}

func (p *Postgres) patchRun(u RunStatusUpdate) (Run, error) {
	// Never match on empty correlation keys: an empty command_id AND empty
	// argo_uid would degenerate to `WHERE argo_uid = ''` and patch every unbound
	// run across all owners. Mirror the Memory guard (runMatches) and no-op.
	if u.CommandID == "" && u.ArgoUID == "" {
		return Run{}, ErrNotFound
	}
	matchCol, matchVal := "argo_uid", u.ArgoUID
	if u.CommandID != "" {
		matchCol, matchVal = "command_id", u.CommandID
	}
	// Read the pre-patch phase to detect the first transition into a terminal
	// failure and notify once. The connector reports for a run serially, so a
	// redelivered FAILED reads back an already-terminal prevPhase and does not re-fire. ErrNoRows
	// leaves prevPhase empty; the UPDATE below then returns ErrNotFound.
	var prevPhase, prevUID string
	var prevNodes []byte
	var prevStarts json.RawMessage
	var prev Run
	// Any other error would patch blind and lose the once-only edge, so the connector redelivers instead.
	if err := p.pool.QueryRow(context.Background(),
		`SELECT phase, argo_uid, nodes, finished_at, decisions, node_starts FROM runs WHERE `+matchCol+` = $1 AND owner_id = $2 AND connector_id = $3`,
		matchVal, u.OwnerID, u.ConnectorID).Scan(&prevPhase, &prevUID, &prevNodes, &prev.FinishedAt, &prev.Decisions, &prevStarts); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Run{}, err
	}
	prev.Phase = prevPhase
	if strings.EqualFold(prevPhase, PhaseSuperseded) {
		u.Phase, u.Message, u.FinishedAt = "", "", nil
	}
	var starts json.RawMessage
	if u.Nodes != nil {
		u.Nodes = carryPodTimes(prevNodes, u.Nodes)
		starts = addNodeStarts(prevStarts, u.Nodes)
	}
	// Non-empty exactly when this report overturns a terminal verdict, which is how $16 reads below.
	overturn := overturnedMessage(prevPhase, u.Phase)
	// True exactly when this report ends the run and brings no account of its own, which is how $17 reads below.
	ended := endsWithoutSaying(prevPhase, u.Phase, u.Message)
	// owner_id + connector_id scope the update to the reporting connector's owner
	// and its own connector_id, so a connector can only patch its own runs.
	// RETURNING the merged row gives the caller the full run to fan out live and
	// gives us the post-patch phase + nodes for root-cause denormalisation.
	row := p.pool.QueryRow(context.Background(),
		`UPDATE runs SET
		 phase = CASE WHEN $2 = '' THEN phase ELSE $2 END,
		 message = CASE WHEN $3 <> '' THEN $3 WHEN $16 <> '' THEN $16
		                WHEN $17 AND NOT starts_with(message, $18) THEN '' ELSE message END,
		 progress = CASE WHEN $4 = '' THEN progress ELSE $4 END,
		 argo_uid = CASE WHEN $5 = '' THEN argo_uid ELSE $5 END,
		 argo_name = CASE WHEN $6 = '' THEN argo_name ELSE $6 END,
		 argo_namespace = CASE WHEN $7 = '' THEN argo_namespace ELSE $7 END,
		 argo_instance_id = CASE WHEN $8 = '' THEN argo_instance_id ELSE $8 END,
		 nodes = COALESCE($9::jsonb, nodes),
		 artifacts = COALESCE($10::jsonb, artifacts),
		 logs = COALESCE($11::jsonb, logs),
		 outputs = COALESCE($20::jsonb, outputs),
		 started_at = LEAST($12::timestamptz, started_at),
		 finished_at = CASE WHEN $16 <> '' THEN $13::timestamptz ELSE COALESCE($13::timestamptz, finished_at) END,
		 root_cause_node = CASE WHEN $16 <> '' THEN '' ELSE root_cause_node END,
		 root_cause_message = CASE WHEN $16 <> '' THEN '' ELSE root_cause_message END,
		 node_starts = COALESCE($21::jsonb, node_starts),
		 trace_id = CASE WHEN $19 = '' THEN trace_id ELSE $19 END
		 WHERE `+matchCol+` = $1 AND owner_id = $14 AND connector_id = $15
		 RETURNING `+runColumns,
		matchVal, u.Phase, u.Message, u.Progress,
		u.SetArgoUID, u.SetArgoName, u.SetArgoNamespace, u.SetArgoInstance,
		u.Nodes, u.Artifacts, u.Logs, u.StartedAt, u.FinishedAt,
		u.OwnerID, u.ConnectorID, overturn, ended, overturnNote, u.TraceID, u.Outputs, starts)
	r, err := scanRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}

	// The watcher can report a Workflow before the submit that made it does, adopting a run we dispatched; the dispatch claiming the uid settles which row is true.
	if u.CommandID != "" && prevUID == "" && r.ArgoUID != "" {
		if _, err := p.pool.Exec(context.Background(),
			`DELETE FROM runs WHERE adopted AND owner_id = $1 AND connector_id = $2 AND argo_uid = $3 AND id <> $4`,
			u.OwnerID, u.ConnectorID, r.ArgoUID, r.ID); err != nil {
			return Run{}, err
		}
	}

	// Denormalise the root cause the first time the run lands on a terminal failure.
	if isTerminalFailure(r.Phase) && r.RootCauseNode == "" {
		node, msg := rootCauseFromNodes(r.Nodes)
		if node != "" {
			if _, err := p.pool.Exec(context.Background(),
				`UPDATE runs SET root_cause_node = $2, root_cause_message = $3
				 WHERE id = $1 AND root_cause_node = ''`, r.ID, node, msg); err != nil {
				return Run{}, err
			}
			r.RootCauseNode, r.RootCauseMessage = node, msg
		}
	}
	// The steps the run waits at for an approval follow from the merged nodes and phase, so they are set after the merge.
	if awaiting := awaitingFromNodes(r.Phase, r.Nodes); awaiting != r.AwaitingStep {
		if _, err := p.pool.Exec(context.Background(),
			`UPDATE runs SET awaiting_step = $2 WHERE id = $1`, r.ID, awaiting); err != nil {
			return Run{}, err
		}
		r.AwaitingStep = awaiting
	}
	// Claimed one step at a time, so two reports racing each other name a step once.
	for _, step := range awaitingSteps(r.Phase, r.Nodes) {
		tag, err := p.pool.Exec(context.Background(),
			`UPDATE runs SET approval_alerted = array_append(approval_alerted, $2)
			 WHERE id = $1 AND NOT ($2 = ANY(approval_alerted))`, r.ID, step.id)
		if err != nil {
			return Run{}, err
		}
		if tag.RowsAffected() == 1 {
			r.JustAwaiting = append(r.JustAwaiting, step.name)
		}
	}
	// Transient: true only on the first terminal-failure transition (see Run.JustFailed).
	r.JustFailed = isTerminalFailure(r.Phase) && !isTerminalFailure(prevPhase)
	r.JustTerminal = isTerminalPhase(r.Phase) && !isTerminalPhase(prevPhase)
	// The same $16 the UPDATE reads as its flag, so the row and the signal cannot disagree.
	r.JustOverturned = overturn != ""
	r.JustUnfailed = isTerminalFailure(prevPhase) && !isTerminalFailure(r.Phase) && !prev.failedByRejection()
	return r, nil
}

// RunWorkflowIDs is run id -> workflow id for those of ids that owner has.
func (p *Postgres) RunWorkflowIDs(ownerID string, ids []string) (map[string]string, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT id, workflow_id FROM runs WHERE owner_id = $1 AND id = ANY($2)`, ownerID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, workflowID string
		if err := rows.Scan(&id, &workflowID); err != nil {
			return nil, err
		}
		out[id] = workflowID
	}
	return out, rows.Err()
}

// LatestGitHubRunStarts asks for one row per repo; see GitHubRunStarts.
func (p *Postgres) LatestGitHubRunStarts(since time.Time) (map[string]time.Time, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT params->>'githubRepo', max(coalesce(started_at, created_at))
		   FROM runs
		  WHERE created_at >= $1 AND params->>'githubRepo' IS NOT NULL
		  GROUP BY 1`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var repo string
		var at time.Time
		if err := rows.Scan(&repo, &at); err != nil {
			return nil, err
		}
		out[repo] = at
	}
	return out, rows.Err()
}

func (p *Postgres) ShareRun(id, ownerID, userID string, at *time.Time) (Run, error) {
	row := p.pool.QueryRow(context.Background(),
		`UPDATE runs SET shared_at = $4
		 WHERE id = $1 AND owner_id = $2 AND local_owner_user_id <> '' AND local_owner_user_id = $3
		 RETURNING `+runColumns, id, ownerID, userID, at)
	r, err := scanRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return r, err
}
