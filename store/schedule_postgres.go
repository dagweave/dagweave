package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// RecordSchedule implements ScheduleStore over Postgres. The upsert is on the
// cluster object's identity, so editing a schedule's cadence and re-deploying
// moves the projection rather than leaving the old number beside the new one.
func (p *Postgres) RecordSchedule(s InstalledSchedule) error {
	if err := p.requireOwner(s.OwnerID); err != nil {
		return err
	}
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO installed_schedules
		     (owner_id, argo_instance_id, namespace, name, connector_id, workflow_id, schedules, runs_per_month, timezone, suspended, installed_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now())
		 ON CONFLICT (owner_id, argo_instance_id, namespace, name) DO UPDATE
		 SET connector_id = EXCLUDED.connector_id,
		     workflow_id = EXCLUDED.workflow_id,
		     schedules = EXCLUDED.schedules,
		     runs_per_month = EXCLUDED.runs_per_month,
		     timezone = EXCLUDED.timezone,
		     suspended = EXCLUDED.suspended,
		     installed_at = now()`,
		s.OwnerID, s.ArgoInstanceID, s.Namespace, s.Name, s.ConnectorID, s.WorkflowID, s.Schedules, s.RunsPerMonth, s.Timezone, s.Suspended)
	return err
}

// ListSchedules implements ScheduleStore over Postgres, owner-scoped and ordered
// on the same key the Memory store sorts by.
func (p *Postgres) ListSchedules(ownerID string) ([]InstalledSchedule, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT owner_id, argo_instance_id, namespace, name, connector_id, workflow_id, schedules, runs_per_month, timezone, suspended, installed_at
		 FROM installed_schedules WHERE owner_id = $1
		 ORDER BY argo_instance_id, namespace, name`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InstalledSchedule{}
	for rows.Next() {
		var s InstalledSchedule
		if err := rows.Scan(&s.OwnerID, &s.ArgoInstanceID, &s.Namespace, &s.Name,
			&s.ConnectorID, &s.WorkflowID, &s.Schedules, &s.RunsPerMonth, &s.Timezone, &s.Suspended, &s.InstalledAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// DeleteSchedule implements ScheduleStore over Postgres.
func (p *Postgres) DeleteSchedule(ownerID, argoInstanceID, namespace, name string) error {
	tag, err := p.pool.Exec(context.Background(),
		`DELETE FROM installed_schedules
		 WHERE owner_id = $1 AND argo_instance_id = $2 AND namespace = $3 AND name = $4`,
		ownerID, argoInstanceID, namespace, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// linkScheduledRun gives an adopted run the workflow of the deployed schedule that
// started it, mirroring scheduleOwns, and returns that workflow id or "".
func (p *Postgres) linkScheduledRun(runID string) (string, error) {
	var wf string
	err := p.pool.QueryRow(context.Background(),
		`UPDATE runs r SET workflow_id = s.workflow_id
		   FROM installed_schedules s
		  WHERE r.id = $1 AND r.adopted AND r.workflow_id = '' AND r.argo_name <> ''
		    AND s.owner_id = r.owner_id AND s.namespace = r.argo_namespace
		    AND ((s.argo_instance_id <> '' AND s.argo_instance_id = r.argo_instance_id)
		         OR (s.argo_instance_id = '' AND s.connector_id = r.connector_id))
		    AND starts_with(r.argo_name, s.name || '-')
		    AND substr(r.argo_name, length(s.name) + 2) ~ '^[0-9]+$'
		 RETURNING s.workflow_id`, runID).Scan(&wf)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return wf, err
}
