package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// dispatchScopeColumns is the fixed SELECT list, so every read scans in one order.
const dispatchScopeColumns = `id, owner_id, connector_id, argo_instance_id, namespace, ephemeral, ephemeral_mode, created_at`

func scanDispatchScope(row scannable) (DispatchScope, error) {
	var sc DispatchScope
	err := row.Scan(&sc.ID, &sc.OwnerID, &sc.ConnectorID, &sc.ArgoInstanceID, &sc.Namespace,
		&sc.Ephemeral, &sc.EphemeralMode, &sc.CreatedAt)
	if err != nil {
		return DispatchScope{}, err
	}
	return sc, nil
}

// EnsureDispatchScope inserts the target or returns the row already standing for it.
func (p *Postgres) EnsureDispatchScope(sc DispatchScope) (DispatchScope, error) {
	if err := p.requireOwner(sc.OwnerID); err != nil {
		return DispatchScope{}, err
	}
	if sc.ID == "" {
		id, err := newID()
		if err != nil {
			return DispatchScope{}, err
		}
		sc.ID = id
	}
	// DO UPDATE rather than DO NOTHING so the RETURNING clause yields the existing row on a conflict.
	row := p.pool.QueryRow(context.Background(),
		`INSERT INTO dispatch_scopes (id, owner_id, connector_id, argo_instance_id, namespace)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (owner_id, connector_id, argo_instance_id, namespace)
		 DO UPDATE SET owner_id = EXCLUDED.owner_id
		 RETURNING `+dispatchScopeColumns,
		sc.ID, sc.OwnerID, sc.ConnectorID, sc.ArgoInstanceID, sc.Namespace)
	return scanDispatchScope(row)
}

// SetDispatchScopeEphemeral flips the flag and the mode together, so a row can
// never claim one without the other.
func (p *Postgres) SetDispatchScopeEphemeral(id, ownerID, mode string) (DispatchScope, error) {
	row := p.pool.QueryRow(context.Background(),
		`UPDATE dispatch_scopes SET ephemeral_mode = $3, ephemeral = ($3 <> '')
		 WHERE id = $1 AND owner_id = $2
		 RETURNING `+dispatchScopeColumns, id, ownerID, mode)
	sc, err := scanDispatchScope(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return DispatchScope{}, ErrNotFound
	}
	return sc, err
}

func (p *Postgres) FindDispatchScope(ownerID, connectorID, argoInstanceID, namespace string) (DispatchScope, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+dispatchScopeColumns+` FROM dispatch_scopes
		 WHERE owner_id = $1 AND connector_id = $2 AND argo_instance_id = $3 AND namespace = $4`,
		ownerID, connectorID, argoInstanceID, namespace)
	sc, err := scanDispatchScope(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return DispatchScope{}, ErrNotFound
	}
	return sc, err
}

func (p *Postgres) GetDispatchScope(id, ownerID string) (DispatchScope, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+dispatchScopeColumns+` FROM dispatch_scopes WHERE id = $1 AND owner_id = $2`, id, ownerID)
	sc, err := scanDispatchScope(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return DispatchScope{}, ErrNotFound
	}
	return sc, err
}

func (p *Postgres) ListDispatchScopes(ownerID string) ([]DispatchScope, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+dispatchScopeColumns+` FROM dispatch_scopes WHERE owner_id = $1 ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DispatchScope{}
	for rows.Next() {
		sc, err := scanDispatchScope(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

func (p *Postgres) DeleteDispatchScope(id, ownerID string) error {
	tag, err := p.pool.Exec(context.Background(),
		`DELETE FROM dispatch_scopes WHERE id = $1 AND owner_id = $2`, id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
