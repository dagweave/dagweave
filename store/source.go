package store

import (
	"sort"
	"time"
)

// Source types. A source is a readable data source the connector may enumerate
// on an author's behalf. "postgres" reads DB rows; "s3" lists/reads objects.
const (
	SourceTypePostgres = "postgres"
	SourceTypeS3       = "s3"
)

// Source is a user's registered readable data source, owner-scoped exactly
// like Connector and additionally bound to the one connector that can reach it.
//
// Security invariant: a Source names no credential and no place one lives. The
// connector binds a source id to a Secret by an operator-applied label in its own
// namespace, so the operator alone decides what dagweave may read, and a field
// here naming a Secret would be a claim dagweave has no way to back.
type Source struct {
	ID          string
	OwnerID     string
	ConnectorID string // which connector can reach this source
	Name        string // human label ("prod orders DB")
	Type        string // SourceTypePostgres | SourceTypeS3
	CreatedAt   time.Time
}

// SourceStore persists source registrations, owner-scoped exactly like
// ConnectorStore. Like connectors there is no GlobalOwner fallback:
// a source belongs to exactly one owner. GetSourceByID is unscoped:
// it backs the read path, which resolves the source only after the
// REST layer has already proven ownership, the same by-id/owner split the
// connector store uses.
type SourceStore interface {
	// CreateSource inserts a source and returns its id. A blank s.ID is assigned;
	// a zero CreatedAt defaults to now.
	CreateSource(s Source) (string, error)
	// GetSource returns a source by id, owner-scoped. ErrNotFound if absent or
	// owned by someone else (a uniform miss that does not leak existence).
	GetSource(id, ownerID string) (Source, error)
	// ListSources returns the owner's sources, newest first.
	ListSources(ownerID string) ([]Source, error)
	// DeleteSource removes a source by id, owner-scoped. ErrNotFound if absent or
	// not the caller's.
	DeleteSource(id, ownerID string) error
	// GetSourceByID resolves a source id, unscoped, for the read path after
	// ownership has already been authorized at the REST layer.
	// ErrNotFound if absent.
	GetSourceByID(id string) (Source, error)
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ SourceStore = (*Memory)(nil)
	_ SourceStore = (*Postgres)(nil)
)

// --- Memory implementation ---

func (m *Memory) CreateSource(s Source) (string, error) {
	if err := m.requireOwner(s.OwnerID); err != nil {
		return "", err
	}
	if s.ID == "" {
		id, err := newID()
		if err != nil {
			return "", err
		}
		s.ID = id
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sources[s.ID] = s
	return s.ID, nil
}

func (m *Memory) GetSource(id, ownerID string) (Source, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sources[id]
	if !ok || s.OwnerID != ownerID {
		return Source{}, ErrNotFound
	}
	return s, nil
}

func (m *Memory) ListSources(ownerID string) ([]Source, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Source{}
	for _, s := range m.sources {
		if s.OwnerID == ownerID {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) DeleteSource(id, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sources[id]
	if !ok || s.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(m.sources, id)
	return nil
}

func (m *Memory) GetSourceByID(id string) (Source, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sources[id]
	if !ok {
		return Source{}, ErrNotFound
	}
	return s, nil
}
