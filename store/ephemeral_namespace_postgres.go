package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ephemeralNamespaceColumns is the fixed SELECT list, so every read scans in one order.
const ephemeralNamespaceColumns = `id, owner_id, connector_id, argo_instance_id, name,
	run_id, group_id, mode, state, expires_at, created_at, deleted_at`

func scanEphemeralNamespace(row scannable) (EphemeralNamespace, error) {
	var ns EphemeralNamespace
	err := row.Scan(&ns.ID, &ns.OwnerID, &ns.ConnectorID, &ns.ArgoInstanceID, &ns.Name,
		&ns.RunID, &ns.GroupID, &ns.Mode, &ns.State, &ns.ExpiresAt, &ns.CreatedAt, &ns.DeletedAt)
	if err != nil {
		return EphemeralNamespace{}, err
	}
	return ns, nil
}

func (p *Postgres) CreateEphemeralNamespace(ns EphemeralNamespace) (EphemeralNamespace, error) {
	if err := p.requireOwner(ns.OwnerID); err != nil {
		return EphemeralNamespace{}, err
	}
	if ns.ID == "" {
		id, err := newID()
		if err != nil {
			return EphemeralNamespace{}, err
		}
		ns.ID = id
	}
	if ns.State == "" {
		ns.State = EphemeralNSCreating
	}
	row := p.pool.QueryRow(context.Background(),
		`INSERT INTO ephemeral_namespaces
		   (id, owner_id, connector_id, argo_instance_id, name, run_id, group_id, mode, state, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 RETURNING `+ephemeralNamespaceColumns,
		ns.ID, ns.OwnerID, ns.ConnectorID, ns.ArgoInstanceID, ns.Name,
		ns.RunID, ns.GroupID, ns.Mode, ns.State, ns.ExpiresAt)
	return scanEphemeralNamespace(row)
}

func (p *Postgres) SetEphemeralNamespaceState(id, ownerID, state string) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE ephemeral_namespaces
		 SET state = $3, deleted_at = CASE WHEN $3 = 'deleted' THEN COALESCE(deleted_at, now()) ELSE deleted_at END
		 WHERE id = $1 AND owner_id = $2`, id, ownerID, state)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) GetEphemeralNamespaceByName(ownerID, name string) (EphemeralNamespace, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+ephemeralNamespaceColumns+` FROM ephemeral_namespaces
		 WHERE owner_id = $1 AND name = $2 ORDER BY created_at DESC LIMIT 1`, ownerID, name)
	ns, err := scanEphemeralNamespace(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return EphemeralNamespace{}, ErrNotFound
	}
	return ns, err
}

func (p *Postgres) FindEphemeralNamespaceForRun(ownerID, runID string) (EphemeralNamespace, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+ephemeralNamespaceColumns+` FROM ephemeral_namespaces
		 WHERE owner_id = $1 AND run_id = $2 AND run_id <> ''`, ownerID, runID)
	ns, err := scanEphemeralNamespace(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return EphemeralNamespace{}, ErrNotFound
	}
	return ns, err
}

// ListOpenEphemeralNamespaces is unscoped: the sweep runs for every
// owner at once, and a namespace nobody is looking at is exactly the one that leaks.
func (p *Postgres) ListOpenEphemeralNamespaces(before time.Time) ([]EphemeralNamespace, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+ephemeralNamespaceColumns+` FROM ephemeral_namespaces
		 WHERE state <> 'deleted' AND expires_at < $1 ORDER BY created_at`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EphemeralNamespace{}
	for rows.Next() {
		ns, err := scanEphemeralNamespace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ns)
	}
	return out, rows.Err()
}
