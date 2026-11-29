// The ledger of namespaces dagweave asked a connector to create. It is a ledger,
// not a source of truth: the cluster is the source of truth, and the labels the
// connector writes are what an operator reads when dagweave is unreachable.
//
// What the ledger is for is the case the labels cannot cover. An ownerReference
// cannot make a namespace the child of anything, so nothing in Kubernetes collects
// one on its own. If dagweave's delete never reaches the connector, this table is
// what re-enqueues it once the connector comes back.
package store

import (
	"sort"
	"time"
)

// The states a ledger row moves through. A row only leaves `deleting` when the
// connector says the namespace is actually gone, which for one held by a finalizer
// may be never.
const (
	// EphemeralNSCreating is a create that has been asked for and not acked.
	EphemeralNSCreating = "creating"
	// EphemeralNSReady is a namespace that exists.
	EphemeralNSReady = "ready"
	// EphemeralNSDeleting is a delete that has been asked for and has not finished.
	EphemeralNSDeleting = "deleting"
	// EphemeralNSDeleted is a namespace the connector confirmed is gone.
	EphemeralNSDeleted = "deleted"
)

// EphemeralNSPerGroup and EphemeralNSPerRun are the two lifetimes. Per-group needs
// nothing of Argo; per-run needs a cluster-scoped controller, because a namespaced
// one cannot watch a namespace that did not exist when it started.
const (
	EphemeralNSPerGroup = "group"
	EphemeralNSPerRun   = "run"
)

// Argo install scopes as a connector reports them. Unknown is the default and is
// treated exactly like namespaced: a per-run namespace is refused on both.
const (
	ArgoScopeCluster    = "cluster"
	ArgoScopeNamespaced = "namespaced"
	ArgoScopeUnknown    = ""
)

// EphemeralNamespace is one row of the ledger.
type EphemeralNamespace struct {
	ID             string
	OwnerID        string
	ConnectorID    string
	ArgoInstanceID string
	Name           string
	// Exactly one of RunID and GroupID is set, matching Mode.
	RunID     string
	GroupID   string
	Mode      string
	State     string
	ExpiresAt time.Time
	CreatedAt time.Time
	DeletedAt *time.Time
}

// EphemeralNamespaceStore persists the ledger, owner-scoped like every other resource.
type EphemeralNamespaceStore interface {
	// CreateEphemeralNamespace records the intent, before the connector is asked.
	// The row has to exist first: a create that acks into a crashed process is
	// still a namespace somebody has to delete.
	CreateEphemeralNamespace(ns EphemeralNamespace) (EphemeralNamespace, error)
	// SetEphemeralNamespaceState moves a row on. Deleted stamps deleted_at.
	SetEphemeralNamespaceState(id, ownerID, state string) error
	// GetEphemeralNamespaceByName resolves a namespace name within an owner. ErrNotFound if dagweave did not create it.
	GetEphemeralNamespaceByName(ownerID, name string) (EphemeralNamespace, error)
	// FindEphemeralNamespaceForRun resolves the namespace minted for one run. ErrNotFound when the run had no namespace of its own.
	FindEphemeralNamespaceForRun(ownerID, runID string) (EphemeralNamespace, error)
	// ListOpenEphemeralNamespaces returns every row not yet confirmed deleted,
	// across all owners, whose deadline is past `before`. It is the reconcile
	// sweep's whole input, so it is unscoped: a namespace nobody is
	// looking at is the one that leaks.
	ListOpenEphemeralNamespaces(before time.Time) ([]EphemeralNamespace, error)
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ EphemeralNamespaceStore = (*Memory)(nil)
	_ EphemeralNamespaceStore = (*Postgres)(nil)
)

// --- Memory implementation ---

func (m *Memory) CreateEphemeralNamespace(ns EphemeralNamespace) (EphemeralNamespace, error) {
	if err := m.requireOwner(ns.OwnerID); err != nil {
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
	if ns.CreatedAt.IsZero() {
		ns.CreatedAt = time.Now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ephemeralNamespaces[ns.ID] = ns
	return ns, nil
}

func (m *Memory) SetEphemeralNamespaceState(id, ownerID, state string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ns, ok := m.ephemeralNamespaces[id]
	if !ok || ns.OwnerID != ownerID {
		return ErrNotFound
	}
	ns.State = state
	if state == EphemeralNSDeleted && ns.DeletedAt == nil {
		now := time.Now()
		ns.DeletedAt = &now
	}
	m.ephemeralNamespaces[id] = ns
	return nil
}

func (m *Memory) GetEphemeralNamespaceByName(ownerID, name string) (EphemeralNamespace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ns := range m.ephemeralNamespaces {
		if ns.OwnerID == ownerID && ns.Name == name {
			return ns, nil
		}
	}
	return EphemeralNamespace{}, ErrNotFound
}

func (m *Memory) FindEphemeralNamespaceForRun(ownerID, runID string) (EphemeralNamespace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ns := range m.ephemeralNamespaces {
		if ns.OwnerID == ownerID && ns.RunID == runID && ns.RunID != "" {
			return ns, nil
		}
	}
	return EphemeralNamespace{}, ErrNotFound
}

func (m *Memory) ListOpenEphemeralNamespaces(before time.Time) ([]EphemeralNamespace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []EphemeralNamespace{}
	for _, ns := range m.ephemeralNamespaces {
		if ns.State == EphemeralNSDeleted || ns.ExpiresAt.IsZero() || ns.ExpiresAt.After(before) {
			continue
		}
		out = append(out, ns)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
