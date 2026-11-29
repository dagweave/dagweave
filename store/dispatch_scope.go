// A dispatch scope is one place a run may be sent: a connector, an Argo instance
// and a namespace. It exists so a grant has something to name. OpenFGA object ids
// cannot contain ':' or '#' and namespaces are user-controlled, so the triple
// gets a row and an id rather than being encoded into a string.
package store

import (
	"sort"
	"time"
)

// DispatchScope is one target, owner-scoped like every other resource. A row appears the first time someone grants on it.
type DispatchScope struct {
	ID             string
	OwnerID        string
	ConnectorID    string
	ArgoInstanceID string
	Namespace      string
	// Ephemeral means dagweave owns this namespace's lifecycle rather than finding it already there.
	Ephemeral bool
	// EphemeralMode is EphemeralNSPerGroup or EphemeralNSPerRun, and is empty
	// exactly when Ephemeral is false. Per-run treats Namespace as a base name and
	// mints one namespace under it per run, which is why the two travel together:
	// the scope a grant names is the base, not any namespace that ever existed.
	EphemeralMode string
	CreatedAt     time.Time
}

// DispatchScopeStore persists dispatch scopes, owner-scoped exactly like SourceStore. No GlobalOwner fallback.
type DispatchScopeStore interface {
	// Idempotent on the target, so granting twice reuses the id the first grant
	// named. A row that already exists keeps its ephemeral flags: turning a
	// namespace somebody's runs are using into a dagweave-managed one, by granting
	// on it, is not something a grant should be able to do.
	EnsureDispatchScope(sc DispatchScope) (DispatchScope, error)
	// SetDispatchScopeEphemeral is the only way to change them. Mode empty clears the flag.
	SetDispatchScopeEphemeral(id, ownerID, mode string) (DispatchScope, error)
	// The dispatch hot path. ErrNotFound when nobody has ever granted on the target.
	FindDispatchScope(ownerID, connectorID, argoInstanceID, namespace string) (DispatchScope, error)
	// ErrNotFound if absent or someone else's, a uniform miss that does not leak existence.
	GetDispatchScope(id, ownerID string) (DispatchScope, error)
	// ListDispatchScopes returns the owner's scopes, newest first.
	ListDispatchScopes(ownerID string) ([]DispatchScope, error)
	// Grants naming a deleted scope are the caller's to revoke; a dangling one stops matching anything.
	DeleteDispatchScope(id, ownerID string) error
}

// Both backends implement it, asserted here because a drift would not unmount anything: dispatchDecision reads a nil scope store as nothing to check and lets every dispatch through.
var (
	_ DispatchScopeStore = (*Memory)(nil)
	_ DispatchScopeStore = (*Postgres)(nil)
)

// --- Memory implementation ---

func (m *Memory) EnsureDispatchScope(sc DispatchScope) (DispatchScope, error) {
	if err := m.requireOwner(sc.OwnerID); err != nil {
		return DispatchScope{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.dispatchScopes {
		if sameDispatchTarget(existing, sc) {
			return existing, nil
		}
	}
	if sc.ID == "" {
		id, err := newID()
		if err != nil {
			return DispatchScope{}, err
		}
		sc.ID = id
	}
	if sc.CreatedAt.IsZero() {
		sc.CreatedAt = time.Now()
	}
	m.dispatchScopes[sc.ID] = sc
	return sc, nil
}

func (m *Memory) SetDispatchScopeEphemeral(id, ownerID, mode string) (DispatchScope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sc, ok := m.dispatchScopes[id]
	if !ok || sc.OwnerID != ownerID {
		return DispatchScope{}, ErrNotFound
	}
	sc.EphemeralMode = mode
	sc.Ephemeral = mode != ""
	m.dispatchScopes[id] = sc
	return sc, nil
}

func (m *Memory) FindDispatchScope(ownerID, connectorID, argoInstanceID, namespace string) (DispatchScope, error) {
	want := DispatchScope{OwnerID: ownerID, ConnectorID: connectorID, ArgoInstanceID: argoInstanceID, Namespace: namespace}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, sc := range m.dispatchScopes {
		if sameDispatchTarget(sc, want) {
			return sc, nil
		}
	}
	return DispatchScope{}, ErrNotFound
}

func (m *Memory) GetDispatchScope(id, ownerID string) (DispatchScope, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sc, ok := m.dispatchScopes[id]
	if !ok || sc.OwnerID != ownerID {
		return DispatchScope{}, ErrNotFound
	}
	return sc, nil
}

func (m *Memory) ListDispatchScopes(ownerID string) ([]DispatchScope, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []DispatchScope{}
	for _, sc := range m.dispatchScopes {
		if sc.OwnerID == ownerID {
			out = append(out, sc)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) DeleteDispatchScope(id, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sc, ok := m.dispatchScopes[id]
	if !ok || sc.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(m.dispatchScopes, id)
	return nil
}

// sameDispatchTarget compares the four columns the table is unique on.
func sameDispatchTarget(a, b DispatchScope) bool {
	return a.OwnerID == b.OwnerID && a.ConnectorID == b.ConnectorID &&
		a.ArgoInstanceID == b.ArgoInstanceID && a.Namespace == b.Namespace
}
