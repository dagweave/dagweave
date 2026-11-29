package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// saSpecColumns is the fixed SELECT list, so every read scans in one order.
const saSpecColumns = `id, owner_id, name, version, state, template_id, params, subject_type, subject_id,
	created_by, decided_by, decided_at, decision_note, created_at`

func scanSASpec(row scannable) (SASpec, error) {
	var sp SASpec
	err := row.Scan(&sp.ID, &sp.OwnerID, &sp.Name, &sp.Version, &sp.State, &sp.TemplateID, &sp.Params,
		&sp.SubjectType, &sp.SubjectID, &sp.CreatedBy, &sp.DecidedBy, &sp.DecidedAt, &sp.DecisionNote, &sp.CreatedAt)
	if err != nil {
		return SASpec{}, err
	}
	return sp, nil
}

func (p *Postgres) CreateSASpec(sp SASpec) (SASpec, error) {
	if err := p.requireOwner(sp.OwnerID); err != nil {
		return SASpec{}, err
	}
	if sp.ID == "" {
		id, err := newID()
		if err != nil {
			return SASpec{}, err
		}
		sp.ID = id
	}
	if sp.State == "" {
		sp.State = SASpecDraft
	}
	if sp.Params == nil {
		sp.Params = []byte("{}")
	}
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return SASpec{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// A fork picks its version inside the transaction that writes it, so two forks cannot land on the same number.
	if sp.Version == 0 {
		if err := tx.QueryRow(ctx,
			`SELECT COALESCE(MAX(version), 0) + 1 FROM sa_specs WHERE owner_id = $1 AND name = $2`,
			sp.OwnerID, sp.Name).Scan(&sp.Version); err != nil {
			return SASpec{}, err
		}
	}
	row := tx.QueryRow(ctx,
		`INSERT INTO sa_specs (id, owner_id, name, version, state, template_id, params, subject_type, subject_id, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 RETURNING `+saSpecColumns,
		sp.ID, sp.OwnerID, sp.Name, sp.Version, sp.State, sp.TemplateID, sp.Params, sp.SubjectType, sp.SubjectID, sp.CreatedBy)
	out, err := scanSASpec(row)
	if err != nil {
		return SASpec{}, err
	}
	if err := replaceSASpecScopes(ctx, tx, sp.ID, sp.ScopeIDs); err != nil {
		return SASpec{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SASpec{}, err
	}
	out.ScopeIDs = sp.ScopeIDs
	return out, nil
}

func (p *Postgres) GetSASpec(id, ownerID string) (SASpec, error) {
	ctx := context.Background()
	row := p.pool.QueryRow(ctx, `SELECT `+saSpecColumns+` FROM sa_specs WHERE id = $1 AND owner_id = $2`, id, ownerID)
	sp, err := scanSASpec(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return SASpec{}, ErrNotFound
	}
	if err != nil {
		return SASpec{}, err
	}
	sp.ScopeIDs, err = p.saSpecScopes(ctx, sp.ID)
	return sp, err
}

func (p *Postgres) ListSASpecs(ownerID string) ([]SASpec, error) {
	return p.querySASpecs(`SELECT `+saSpecColumns+` FROM sa_specs WHERE owner_id = $1
		ORDER BY created_at DESC, version DESC`, ownerID)
}

func (p *Postgres) ListApprovedSASpecs(ownerID, scopeID string) ([]SASpec, error) {
	return p.querySASpecs(`SELECT `+saSpecColumns+` FROM sa_specs s
		WHERE s.owner_id = $1 AND s.state = '`+SASpecApproved+`'
		  AND EXISTS (SELECT 1 FROM sa_spec_scopes sc WHERE sc.sa_spec_id = s.id AND sc.scope_id = $2)
		ORDER BY s.created_at DESC, s.version DESC`, ownerID, scopeID)
}

func (p *Postgres) UpdateSASpecDraft(sp SASpec) error {
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if sp.Params == nil {
		sp.Params = []byte("{}")
	}
	tag, err := tx.Exec(ctx,
		`UPDATE sa_specs SET name = $3, template_id = $4, params = $5, subject_type = $6, subject_id = $7
		 WHERE id = $1 AND owner_id = $2 AND state = '`+SASpecDraft+`'`,
		sp.ID, sp.OwnerID, sp.Name, sp.TemplateID, sp.Params, sp.SubjectType, sp.SubjectID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return p.missOrFrozen(ctx, sp.ID, sp.OwnerID)
	}
	if err := replaceSASpecScopes(ctx, tx, sp.ID, sp.ScopeIDs); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) TransitionSASpec(id, ownerID, from, to, decidedBy, note string) (SASpec, error) {
	ctx := context.Background()
	row := p.pool.QueryRow(ctx,
		`UPDATE sa_specs SET state = $4, decided_by = $5, decided_at = now(), decision_note = $6
		 WHERE id = $1 AND owner_id = $2 AND state = $3
		 RETURNING `+saSpecColumns,
		id, ownerID, from, to, decidedBy, note)
	sp, err := scanSASpec(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return SASpec{}, p.missOrFrozen(ctx, id, ownerID)
	}
	if err != nil {
		return SASpec{}, err
	}
	sp.ScopeIDs, err = p.saSpecScopes(ctx, sp.ID)
	return sp, err
}

func (p *Postgres) DeleteSASpec(id, ownerID string) error {
	// sa_spec_scopes cascades on the FK, so the join rows go with the spec.
	tag, err := p.pool.Exec(context.Background(), `DELETE FROM sa_specs WHERE id = $1 AND owner_id = $2`, id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// missOrFrozen separates a spec that is not there from one whose state moved under the caller.
func (p *Postgres) missOrFrozen(ctx context.Context, id, ownerID string) error {
	var n int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM sa_specs WHERE id = $1 AND owner_id = $2`, id, ownerID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return ErrSASpecState
}

func (p *Postgres) querySASpecs(sql string, args ...any) ([]SASpec, error) {
	ctx := context.Background()
	rows, err := p.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out := []SASpec{}
	for rows.Next() {
		sp, err := scanSASpec(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, sp)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].ScopeIDs, err = p.saSpecScopes(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (p *Postgres) saSpecScopes(ctx context.Context, specID string) ([]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT scope_id FROM sa_spec_scopes WHERE sa_spec_id = $1 ORDER BY scope_id`, specID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// replaceSASpecScopes rewrites the scope set wholesale; a draft edit sends the whole list, never a diff.
func replaceSASpecScopes(ctx context.Context, tx pgx.Tx, specID string, scopeIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM sa_spec_scopes WHERE sa_spec_id = $1`, specID); err != nil {
		return err
	}
	for _, id := range scopeIDs {
		if _, err := tx.Exec(ctx,
			`INSERT INTO sa_spec_scopes (sa_spec_id, scope_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
			specID, id); err != nil {
			return err
		}
	}
	return nil
}
