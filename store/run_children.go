package store

import (
	"context"
	"sort"
)

// SetRunParent records which run's step started this one.
func (m *Memory) SetRunParent(id, ownerID, parentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID {
		return ErrNotFound
	}
	r.ParentRunID = parentID
	m.runs[id] = r
	return nil
}

func (m *Memory) LinkRunParentByArgoUID(id, ownerID, connectorID, parentArgoUID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID || r.ParentRunID != "" {
		return nil
	}
	for _, p := range m.runs {
		if p.OwnerID == ownerID && p.ConnectorID == connectorID && p.ArgoUID == parentArgoUID && p.ID != id {
			r.ParentRunID = p.ID
			m.runs[id] = r
			return nil
		}
	}
	return nil
}

func (m *Memory) ListChildRuns(ownerID, viewerID, parentID string) ([]Run, error) {
	m.mu.RLock()
	out := []Run{}
	for _, r := range m.runs {
		if r.OwnerID == ownerID && r.ParentRunID == parentID && visibleTo(r, viewerID) {
			out = append(out, r)
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return runListRows(out), nil
}

func (p *Postgres) SetRunParent(id, ownerID, parentID string) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE runs SET parent_run_id = $3 WHERE id = $1 AND owner_id = $2`, id, ownerID, parentID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) LinkRunParentByArgoUID(id, ownerID, connectorID, parentArgoUID string) error {
	_, err := p.pool.Exec(context.Background(),
		`UPDATE runs c SET parent_run_id = p.id
		 FROM (SELECT id FROM runs WHERE owner_id = $2 AND connector_id = $3 AND argo_uid = $4 AND id <> $1 LIMIT 1) p
		 WHERE c.id = $1 AND c.owner_id = $2 AND c.parent_run_id = ''`, id, ownerID, connectorID, parentArgoUID)
	return err
}

func (p *Postgres) ListChildRuns(ownerID, viewerID, parentID string) ([]Run, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+runListColumns+` FROM runs
		 WHERE owner_id = $1 AND parent_run_id = $2 AND `+sqlVisibleTo("$3")+`
		 ORDER BY created_at`, ownerID, parentID, viewerID)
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
