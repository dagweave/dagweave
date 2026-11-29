// A service-account spec is a reviewed intention: the identity a group's runs
// should assume, held as a permission template id plus the answers to that
// template's form. It carries no PolicyRules and never touches a cluster.
// dagweave cannot render Kubernetes RBAC at all, so a compromised control plane
// can only pick a combination the operator already wrote into their Helm values.
// An approved spec is frozen; changing one forks to version+1 as a fresh draft,
// so nobody widens a spec after it was reviewed.
package store

import (
	"encoding/json"
	"errors"
	"sort"
	"time"
)

// The five states an sa_specs row moves through. Only draft is editable.
const (
	SASpecDraft    = "draft"
	SASpecPending  = "pending"
	SASpecApproved = "approved"
	SASpecRejected = "rejected"
	SASpecRevoked  = "revoked"
)

// Who a spec binds to. A team subject covers everyone in it, which is the shape a small team wants.
const (
	SASubjectUser  = "user"
	SASubjectGroup = "group"
	SASubjectTeam  = "team"
)

// ErrSASpecState means someone else decided first, or the spec froze while a form sat open. Maps to 409.
var ErrSASpecState = errors.New("the spec is not in the state that change expects")

// SASpec is one version of one named identity. Params holds the answers to the
// operator's template form, never rendered rules; see the file header.
type SASpec struct {
	ID      string
	OwnerID string
	Name    string
	Version int
	State   string
	// Names an entry in the menu the connector reports; the connector refuses an id its own menu lacks.
	TemplateID string
	Params     json.RawMessage
	// One of SASubjectUser/Group/Team; both empty on a spec nobody has bound yet.
	SubjectType  string
	SubjectID    string
	CreatedBy    string
	DecidedBy    string
	DecidedAt    *time.Time
	DecisionNote string
	CreatedAt    time.Time
	// The dispatch scopes this identity may be used on, from sa_spec_scopes.
	ScopeIDs []string
}

// SASpecStore persists service-account specs, owner-scoped like every other resource. No GlobalOwner fallback.
type SASpecStore interface {
	// CreateSASpec inserts a spec, minting the next version for (owner, name) when Version is zero.
	CreateSASpec(sp SASpec) (SASpec, error)
	// ErrNotFound if absent or someone else's, a uniform miss that does not leak existence.
	GetSASpec(id, ownerID string) (SASpec, error)
	// ListSASpecs returns the owner's specs, newest first.
	ListSASpecs(ownerID string) ([]SASpec, error)
	// UpdateSASpecDraft rewrites the editable fields. ErrSASpecState once the spec has left draft.
	UpdateSASpecDraft(sp SASpec) error
	// TransitionSASpec compare-and-sets state, so two approvers racing cannot both win.
	TransitionSASpec(id, ownerID, from, to, decidedBy, note string) (SASpec, error)
	// DeleteSASpec removes a spec and its scope rows.
	DeleteSASpec(id, ownerID string) error
	// ListApprovedSASpecs returns the approved specs usable on one dispatch scope, newest first.
	ListApprovedSASpecs(ownerID, scopeID string) ([]SASpec, error)
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ SASpecStore = (*Memory)(nil)
	_ SASpecStore = (*Postgres)(nil)
)

// --- Memory implementation ---

func (m *Memory) CreateSASpec(sp SASpec) (SASpec, error) {
	if err := m.requireOwner(sp.OwnerID); err != nil {
		return SASpec{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if sp.ID == "" {
		id, err := newID()
		if err != nil {
			return SASpec{}, err
		}
		sp.ID = id
	}
	if sp.Version == 0 {
		sp.Version = m.nextSASpecVersionLocked(sp.OwnerID, sp.Name)
	}
	if sp.State == "" {
		sp.State = SASpecDraft
	}
	if sp.CreatedAt.IsZero() {
		sp.CreatedAt = time.Now()
	}
	for _, existing := range m.saSpecs {
		if existing.OwnerID == sp.OwnerID && existing.Name == sp.Name && existing.Version == sp.Version {
			return SASpec{}, errSASpecVersionExists
		}
	}
	m.saSpecs[sp.ID] = cloneSASpec(sp)
	return sp, nil
}

func (m *Memory) GetSASpec(id, ownerID string) (SASpec, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sp, ok := m.saSpecs[id]
	if !ok || sp.OwnerID != ownerID {
		return SASpec{}, ErrNotFound
	}
	return cloneSASpec(sp), nil
}

func (m *Memory) ListSASpecs(ownerID string) ([]SASpec, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []SASpec{}
	for _, sp := range m.saSpecs {
		if sp.OwnerID == ownerID {
			out = append(out, cloneSASpec(sp))
		}
	}
	sortSASpecs(out)
	return out, nil
}

func (m *Memory) UpdateSASpecDraft(sp SASpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.saSpecs[sp.ID]
	if !ok || cur.OwnerID != sp.OwnerID {
		return ErrNotFound
	}
	if cur.State != SASpecDraft {
		return ErrSASpecState
	}
	cur.Name = sp.Name
	cur.TemplateID = sp.TemplateID
	cur.Params = sp.Params
	cur.SubjectType = sp.SubjectType
	cur.SubjectID = sp.SubjectID
	cur.ScopeIDs = sp.ScopeIDs
	m.saSpecs[sp.ID] = cloneSASpec(cur)
	return nil
}

func (m *Memory) TransitionSASpec(id, ownerID, from, to, decidedBy, note string) (SASpec, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sp, ok := m.saSpecs[id]
	if !ok || sp.OwnerID != ownerID {
		return SASpec{}, ErrNotFound
	}
	if sp.State != from {
		return SASpec{}, ErrSASpecState
	}
	now := time.Now()
	sp.State = to
	sp.DecidedBy = decidedBy
	sp.DecidedAt = &now
	sp.DecisionNote = note
	m.saSpecs[id] = cloneSASpec(sp)
	return cloneSASpec(sp), nil
}

func (m *Memory) DeleteSASpec(id, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sp, ok := m.saSpecs[id]
	if !ok || sp.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(m.saSpecs, id)
	return nil
}

func (m *Memory) ListApprovedSASpecs(ownerID, scopeID string) ([]SASpec, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []SASpec{}
	for _, sp := range m.saSpecs {
		if sp.OwnerID != ownerID || sp.State != SASpecApproved {
			continue
		}
		for _, s := range sp.ScopeIDs {
			if s == scopeID {
				out = append(out, cloneSASpec(sp))
				break
			}
		}
	}
	sortSASpecs(out)
	return out, nil
}

// errSASpecVersionExists stands in for the UNIQUE (owner_id, name, version) constraint the memory store cannot run.
var errSASpecVersionExists = errors.New("that spec version already exists")

// nextSASpecVersionLocked returns one past the highest version this owner has under the name. Caller holds mu.
func (m *Memory) nextSASpecVersionLocked(ownerID, name string) int {
	next := 1
	for _, sp := range m.saSpecs {
		if sp.OwnerID == ownerID && sp.Name == name && sp.Version >= next {
			next = sp.Version + 1
		}
	}
	return next
}

// sortSASpecs puts the newest spec, and within a timestamp the highest version, first.
func sortSASpecs(specs []SASpec) {
	sort.Slice(specs, func(i, j int) bool {
		if specs[i].CreatedAt.Equal(specs[j].CreatedAt) {
			return specs[i].Version > specs[j].Version
		}
		return specs[i].CreatedAt.After(specs[j].CreatedAt)
	})
}

// cloneSASpec copies the reference fields, so a caller cannot reach back into the stored row through the value it got.
func cloneSASpec(sp SASpec) SASpec {
	if sp.Params != nil {
		sp.Params = append(json.RawMessage(nil), sp.Params...)
	}
	if sp.ScopeIDs != nil {
		sp.ScopeIDs = append([]string(nil), sp.ScopeIDs...)
	}
	return sp
}
