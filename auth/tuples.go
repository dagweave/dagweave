package auth

import (
	"context"

	"github.com/dagweave/dagweave/authz"
)

// This file backs authz.TupleStore with the relation_tuples table: the ReBAC
// store the embedded checker reads for explicit grants and role assignments.
// MemoryStore and PostgresStore both implement it, mirroring the Memory/Postgres
// twin pattern the rest of the auth store follows. subjectColumns picks the three
// subject columns, so callers pass only an authz.Subject.

// subjectTypeUser names one user; its subject_relation is always empty.
const subjectTypeUser = "user"

// subjectTypeGroup names a group userset; its subject_relation is always memberRelation.
const (
	subjectTypeGroup = "group"
	memberRelation   = "member"
)

// subjectTypeTeam names a team role; its subject_relation is the role's name.
const subjectTypeTeam = "team"

// subjectColumns projects a Subject onto the three tuple subject columns.
func subjectColumns(sub authz.Subject) (subjectType, subjectID, subjectRelation string) {
	if sub.IsGroup() {
		return subjectTypeGroup, sub.GroupID, memberRelation
	}
	if sub.IsRole() {
		return subjectTypeTeam, sub.TeamID, sub.Role.String()
	}
	return subjectTypeUser, sub.UserID, ""
}

// granteeFor is the inverse of subjectColumns, for reads.
func granteeFor(subjectType, subjectID, subjectRelation, relation string) authz.Grantee {
	switch subjectType {
	case subjectTypeGroup:
		return authz.Grantee{GroupID: subjectID, Relation: relation}
	case subjectTypeTeam:
		// A name nobody defined parses to RoleNone, which no check honours.
		role, _ := authz.ParseRole(subjectRelation)
		return authz.Grantee{TeamID: subjectID, Role: role, Relation: relation}
	}
	return authz.Grantee{UserID: subjectID, Relation: relation}
}

// tupleKey is the in-memory relation_tuples primary key.
type tupleKey struct {
	objectType  string
	objectID    string
	relation    string
	subjectType string
	subjectID   string
	subjectRel  string
}

func keyFor(obj authz.Object, relation string, sub authz.Subject) tupleKey {
	subjectType, subjectID, subjectRel := subjectColumns(sub)
	return tupleKey{
		objectType:  obj.Type,
		objectID:    obj.ID,
		relation:    relation,
		subjectType: subjectType,
		subjectID:   subjectID,
		subjectRel:  subjectRel,
	}
}

// --- Memory implementation ---

func (m *MemoryStore) Has(_ context.Context, obj authz.Object, relation string, sub authz.Subject) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tuples[keyFor(obj, relation, sub)], nil
}

func (m *MemoryStore) Put(_ context.Context, obj authz.Object, relation string, sub authz.Subject) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tuples[keyFor(obj, relation, sub)] = true
	return nil
}

func (m *MemoryStore) Delete(_ context.Context, obj authz.Object, relation string, sub authz.Subject) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tuples, keyFor(obj, relation, sub))
	return nil
}

func (m *MemoryStore) ListForSubject(_ context.Context, sub authz.Subject, objType string) ([]authz.ObjectRelation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	subjectType, subjectID, subjectRel := subjectColumns(sub)
	out := []authz.ObjectRelation{}
	for k := range m.tuples {
		if k.subjectType == subjectType && k.subjectID == subjectID && k.subjectRel == subjectRel && k.objectType == objType {
			out = append(out, authz.ObjectRelation{ObjectID: k.objectID, Relation: k.relation})
		}
	}
	return out, nil
}

func (m *MemoryStore) ListForObject(_ context.Context, obj authz.Object) ([]authz.Grantee, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []authz.Grantee{}
	for k := range m.tuples {
		if k.objectType == obj.Type && k.objectID == obj.ID {
			out = append(out, granteeFor(k.subjectType, k.subjectID, k.subjectRel, k.relation))
		}
	}
	return out, nil
}
