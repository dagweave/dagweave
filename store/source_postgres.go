package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// sourceColumns is the fixed SELECT list, kept in one place so every read scans
// through scanSource in the same order.
const sourceColumns = `id, owner_id, connector_id, name, type, created_at`

// scanSource reads one source row in sourceColumns order.
func scanSource(row scannable) (Source, error) {
	var s Source
	if err := row.Scan(
		&s.ID, &s.OwnerID, &s.ConnectorID, &s.Name, &s.Type, &s.CreatedAt,
	); err != nil {
		return Source{}, err
	}
	return s, nil
}

func (p *Postgres) CreateSource(s Source) (string, error) {
	if err := p.requireOwner(s.OwnerID); err != nil {
		return "", err
	}
	if s.ID == "" {
		id, err := newID()
		if err != nil {
			return "", err
		}
		s.ID = id
	}
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO sources (id, owner_id, connector_id, name, type)
		 VALUES ($1, $2, $3, $4, $5)`,
		s.ID, s.OwnerID, s.ConnectorID, s.Name, s.Type)
	if err != nil {
		return "", err
	}
	return s.ID, nil
}

func (p *Postgres) GetSource(id, ownerID string) (Source, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+sourceColumns+` FROM sources WHERE id = $1 AND owner_id = $2`, id, ownerID)
	s, err := scanSource(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Source{}, ErrNotFound
	}
	return s, err
}

func (p *Postgres) ListSources(ownerID string) ([]Source, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+sourceColumns+` FROM sources WHERE owner_id = $1 ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Source{}
	for rows.Next() {
		s, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *Postgres) DeleteSource(id, ownerID string) error {
	tag, err := p.pool.Exec(context.Background(),
		`DELETE FROM sources WHERE id = $1 AND owner_id = $2`, id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) GetSourceByID(id string) (Source, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+sourceColumns+` FROM sources WHERE id = $1`, id)
	s, err := scanSource(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Source{}, ErrNotFound
	}
	return s, err
}
