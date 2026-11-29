package auth

import (
	"context"

	"github.com/dagweave/dagweave/authz"
)

// This file backs authz.TupleStore with the relation_tuples table: the ReBAC
// store the embedded checker reads for explicit grants and role assignments.
// MemoryStore and PostgresStore both implement it, mirroring the Memory/Postgres
// twin pattern the rest of the auth store follows. The subject type is always
// subjectTypeUser and subject_relation is always the empty direct-user value, so
// callers pass only an authz.Subject.

// subjectTypeUser is the only subject type written here; the six-column tuple PK
// keeps subject_type/subject_relation for a future OpenFGA port.
const subjectTypeUser = "user"

// subjectTypeGroup names a group userset; its subject_relation is always memberRelation.
const (
	subjectTypeGroup = "group"
	memberRelation   = "member"
)

// subjectColumns projects a Subject onto the three tuple subject columns.
func subjectColumns(sub authz.Subject) (subjectType, subjectID, subjectRelation string) {
	if sub.IsGroup() {
		return subjectTypeGroup, sub.GroupID, memberRelation
	}
	return subjectTypeUser, sub.UserID, ""
}

// granteeFor is the inverse of subjectColumns, for reads.
func granteeFor(subjectType, subjectID, relation string) authz.Grantee {
	if subjectType == subjectTypeGroup {
		return authz.Grantee{GroupID: subjectID, Relation: relation}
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
}

func keyFor(obj authz.Object, relation string, sub authz.Subject) tupleKey {
	subjectType, subjectID, _ := subjectColumns(sub)
	return tupleKey{
		objectType:  obj.Type,
		objectID:    obj.ID,
		relation:    relation,
		subjectType: subjectType,
		subjectID:   subjectID,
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
	subjectType, subjectID, _ := subjectColumns(sub)
	out := []authz.ObjectRelation{}
	for k := range m.tuples {
		if k.subjectType == subjectType && k.subjectID == subjectID && k.objectType == objType {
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
			out = append(out, granteeFor(k.subjectType, k.subjectID, k.relation))
		}
	}
	return out, nil
}
