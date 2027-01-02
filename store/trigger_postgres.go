package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// triggerColumns is the fixed SELECT list, kept in one place so every read scans
// through scanTrigger in the same order. secret_hash is included for the store's
// own use (webhook validation); the REST layer maps to a view that omits it.
const triggerColumns = `id, owner_id, workflow_id, connector_id, namespace,
	argo_instance_id, type, enabled, cron_spec, next_fire_at, last_fired_at,
	secret_hash, signing_key, created_at, updated_at, git_repo, git_branch, git_event, config,
	last_error, dispatch_scope_id, git_paths, concurrency_policy,
	last_event_at, last_event_outcome, last_event_detail`

func scanTrigger(row scannable) (Trigger, error) {
	var t Trigger
	// config and git_paths are nullable JSONB: scan the raw bytes, then decode. A SQL
	// NULL comes back as a nil slice, leaving the field zero (no config, no filter).
	var config, gitPaths []byte
	if err := row.Scan(
		&t.ID, &t.OwnerID, &t.WorkflowID, &t.ConnectorID, &t.Namespace,
		&t.ArgoInstanceID, &t.Type, &t.Enabled, &t.CronSpec, &t.NextFireAt, &t.LastFiredAt,
		&t.SecretHash, &t.SigningKey, &t.CreatedAt, &t.UpdatedAt, &t.GitRepo, &t.GitBranch, &t.GitEvent,
		&config, &t.LastError, &t.DispatchScopeID, &gitPaths, &t.ConcurrencyPolicy,
		&t.LastEventAt, &t.LastEventOutcome, &t.LastEventDetail,
	); err != nil {
		return Trigger{}, err
	}
	if len(config) > 0 {
		if err := json.Unmarshal(config, &t.Config); err != nil {
			return Trigger{}, err
		}
	}
	if len(gitPaths) > 0 {
		if err := json.Unmarshal(gitPaths, &t.GitPaths); err != nil {
			return Trigger{}, err
		}
	}
	return t, nil
}

// marshalGitPaths renders a path filter for the column, and nil (SQL NULL) for
// one that narrows nothing, so a trigger with no filter is indistinguishable from
// every trigger written before the column existed.
func marshalGitPaths(f GitPathFilter) ([]byte, error) {
	if f.Empty() {
		return nil, nil
	}
	return json.Marshal(f)
}

func (p *Postgres) CreateTrigger(t Trigger) (string, error) {
	if err := p.requireOwner(t.OwnerID); err != nil {
		return "", err
	}
	if t.ID == "" {
		id, err := newID()
		if err != nil {
			return "", err
		}
		t.ID = id
	}
	now := time.Now()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = now
	}
	// A nil/empty Config inserts SQL NULL (not the JSON literal "null"), keeping the
	// column empty for the typed-only trigger types.
	var config []byte
	if len(t.Config) > 0 {
		var err error
		if config, err = json.Marshal(t.Config); err != nil {
			return "", err
		}
	}
	gitPaths, err := marshalGitPaths(t.GitPaths)
	if err != nil {
		return "", err
	}
	if t.ConcurrencyPolicy == "" {
		t.ConcurrencyPolicy = ConcurrencyAllow
	}
	_, err = p.pool.Exec(context.Background(),
		`INSERT INTO triggers (`+triggerColumns+`)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23, NULL, '', '')`,
		t.ID, t.OwnerID, t.WorkflowID, t.ConnectorID, t.Namespace,
		t.ArgoInstanceID, t.Type, t.Enabled, t.CronSpec, t.NextFireAt, t.LastFiredAt,
		t.SecretHash, t.SigningKey, t.CreatedAt, t.UpdatedAt, t.GitRepo, t.GitBranch, t.GitEvent, config,
		t.LastError, t.DispatchScopeID, gitPaths, t.ConcurrencyPolicy)
	if err != nil {
		return "", err
	}
	return t.ID, nil
}

func (p *Postgres) GetTrigger(id, ownerID string) (Trigger, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+triggerColumns+` FROM triggers WHERE id = $1 AND owner_id = $2`, id, ownerID)
	t, err := scanTrigger(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Trigger{}, ErrNotFound
	}
	return t, err
}

func (p *Postgres) ListTriggers(ownerID string) ([]Trigger, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+triggerColumns+` FROM triggers WHERE owner_id = $1 ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTriggerRows(rows)
}

func (p *Postgres) ListTriggersByWorkflow(workflowID, ownerID string) ([]Trigger, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+triggerColumns+` FROM triggers WHERE workflow_id = $1 AND owner_id = $2
		 ORDER BY created_at DESC`, workflowID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTriggerRows(rows)
}

func (p *Postgres) UpdateTrigger(t Trigger) error {
	// secret_hash is written verbatim so signing a trigger can blank it; the caller
	// reads the row first. signing_key keeps the old rule (empty means keep)
	// because signing is one-way. next_fire_at is verbatim too, and may be NULL.
	// git_paths is verbatim as well, so an edit that clears the filter can say so.
	gitPaths, err := marshalGitPaths(t.GitPaths)
	if err != nil {
		return err
	}
	if t.ConcurrencyPolicy == "" {
		t.ConcurrencyPolicy = ConcurrencyAllow
	}
	var config []byte
	if t.Config != nil {
		if config, err = json.Marshal(t.Config); err != nil {
			return err
		}
	}
	// Every right-hand side reads the row as it was, so the CASEs see the old config.
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE triggers SET
		 enabled = $3, namespace = $4, argo_instance_id = $5, cron_spec = $6,
		 next_fire_at = $7,
		 secret_hash = $8,
		 signing_key = CASE WHEN $9 = '' THEN signing_key ELSE $9 END,
		 dispatch_scope_id = $10,
		 git_paths = $11,
		 config = $12::jsonb,
		 last_event_at = CASE WHEN config IS DISTINCT FROM $12::jsonb THEN NULL ELSE last_event_at END,
		 last_event_outcome = CASE WHEN config IS DISTINCT FROM $12::jsonb THEN '' ELSE last_event_outcome END,
		 last_event_detail = CASE WHEN config IS DISTINCT FROM $12::jsonb THEN '' ELSE last_event_detail END,
		 updated_at = now()
		 WHERE id = $1 AND owner_id = $2`,
		t.ID, t.OwnerID, t.Enabled, t.Namespace, t.ArgoInstanceID, t.CronSpec,
		t.NextFireAt, t.SecretHash, t.SigningKey, t.DispatchScopeID, gitPaths, config)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteTrigger(id, ownerID string) error {
	tag, err := p.pool.Exec(context.Background(),
		`DELETE FROM triggers WHERE id = $1 AND owner_id = $2`, id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) GetTriggerByID(id string) (Trigger, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+triggerColumns+` FROM triggers WHERE id = $1`, id)
	t, err := scanTrigger(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Trigger{}, ErrNotFound
	}
	return t, err
}

// GithubTriggersFor selects one owner's enabled github triggers by (repo, event,
// branch), backed by idx_triggers_github. owner_id is the team that claimed the
// delivery's App installation, and it is the last thing standing between a
// delivery and somebody else's workflow: the shared App secret proves a delivery
// came from GitHub, not whose it is. An empty git_event is treated as 'push'
// (pre-git_event triggers). Branch semantics vary by event (mirrors
// gitBranchMatches): push matches the branch exactly or as a glob, pull_request
// matches the PR base branch (or any when the trigger branch is empty), tag
// ignores the branch. SQL cannot read the glob, so push selects every push
// trigger on the repo and gitBranchMatches narrows them.
func (p *Postgres) GithubTriggersFor(repoFullName, branch, event, ownerID string) ([]Trigger, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+triggerColumns+` FROM triggers
		 WHERE enabled AND type = $1 AND git_repo = $2 AND owner_id = $5
		   AND COALESCE(NULLIF(git_event, ''), 'push') = $3
		   AND (
		     $3 = 'tag'
		     OR ($3 = 'pull_request' AND (git_branch = '' OR git_branch = $4))
		     OR $3 = 'push'
		   )`,
		TriggerTypeGithub, repoFullName, event, branch, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all, err := scanTriggerRows(rows)
	if err != nil {
		return nil, err
	}
	out := []Trigger{}
	for _, t := range all {
		if gitBranchMatches(event, t.GitBranch, branch) {
			out = append(out, t)
		}
	}
	return out, nil
}

func (p *Postgres) DueCronTriggers(now time.Time) ([]Trigger, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+triggerColumns+` FROM triggers
		 WHERE enabled AND type = $1 AND next_fire_at IS NOT NULL AND next_fire_at <= $2`,
		TriggerTypeCron, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTriggerRows(rows)
}

// ClaimCronFire is a lock-free compare-and-swap: the UPDATE only matches while
// next_fire_at still equals expectedNext, so two schedulers racing the same
// window resolve to exactly one RowsAffected==1 winner.
func (p *Postgres) ClaimCronFire(id string, expectedNext, newNext, firedAt time.Time) (bool, error) {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE triggers SET next_fire_at = $3, last_fired_at = $4
		 WHERE id = $1 AND next_fire_at = $2`,
		id, expectedNext, newNext, firedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// One UPDATE, so a second scheduler wins the window and the lease together or neither.
func (p *Postgres) ClaimCronFireAlone(id string, expectedNext, newNext, firedAt, leaseUntil time.Time) (bool, error) {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE triggers SET next_fire_at = $3, last_fired_at = $4, firing_until = $5
		 WHERE id = $1 AND next_fire_at = $2 AND (firing_until IS NULL OR firing_until <= $4)`,
		id, expectedNext, newNext, firedAt, leaseUntil)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RecordTriggerFire stamps the outcome of a fire attempt: last_fired_at = firedAt
// and last_error = fireErr (empty clears a prior error). Unscoped, mirroring the
// fire paths that call it after dispatch.
func (p *Postgres) RecordTriggerFire(id string, firedAt time.Time, fireErr string) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE triggers SET last_fired_at = $2, last_error = $3, firing_until = NULL WHERE id = $1`,
		id, firedAt, fireErr)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func scanTriggerRows(rows pgx.Rows) ([]Trigger, error) {
	out := []Trigger{}
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) RecordTriggerEvent(id string, at time.Time, outcome, detail string) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE triggers SET last_event_at = $2, last_event_outcome = $3, last_event_detail = $4 WHERE id = $1`,
		id, at, outcome, detail)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
