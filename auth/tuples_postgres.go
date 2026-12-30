// Postgres relation_tuples implementation of authz.TupleStore. The schema is
// applied by NewPostgresStore (db/migrations). subjectColumns picks the three
// subject columns per call, so a user tuple writes ('user', <id>) with an empty
// subject_relation, a group tuple writes ('group', <id>, 'member') and a role grant
// writes ('team', <id>, <role>).
package auth

import (
	"context"

	"github.com/dagweave/dagweave/authz"
)

func (p *PostgresStore) Has(ctx context.Context, obj authz.Object, relation string, sub authz.Subject) (bool, error) {
	subjectType, subjectID, subjectRelation := subjectColumns(sub)
	var exists bool
	err := p.pool.QueryRow(ctx,
		`SELECT EXISTS(
		    SELECT 1 FROM relation_tuples
		    WHERE object_type = $1 AND object_id = $2 AND relation = $3
		      AND subject_type = $4 AND subject_id = $5 AND subject_relation = $6
		 )`,
		obj.Type, obj.ID, relation, subjectType, subjectID, subjectRelation).Scan(&exists)
	return exists, err
}

func (p *PostgresStore) Put(ctx context.Context, obj authz.Object, relation string, sub authz.Subject) error {
	subjectType, subjectID, subjectRelation := subjectColumns(sub)
	_, err := p.pool.Exec(ctx,
		`INSERT INTO relation_tuples
		    (object_type, object_id, relation, subject_type, subject_id, subject_relation)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT DO NOTHING`,
		obj.Type, obj.ID, relation, subjectType, subjectID, subjectRelation)
	return err
}

func (p *PostgresStore) Delete(ctx context.Context, obj authz.Object, relation string, sub authz.Subject) error {
	subjectType, subjectID, subjectRelation := subjectColumns(sub)
	_, err := p.pool.Exec(ctx,
		`DELETE FROM relation_tuples
		 WHERE object_type = $1 AND object_id = $2 AND relation = $3
		   AND subject_type = $4 AND subject_id = $5 AND subject_relation = $6`,
		obj.Type, obj.ID, relation, subjectType, subjectID, subjectRelation)
	return err
}

func (p *PostgresStore) ListForSubject(ctx context.Context, sub authz.Subject, objType string) ([]authz.ObjectRelation, error) {
	subjectType, subjectID, subjectRelation := subjectColumns(sub)
	rows, err := p.pool.Query(ctx,
		`SELECT object_id, relation FROM relation_tuples
		 WHERE subject_type = $1 AND subject_id = $2 AND object_type = $3
		   AND subject_relation = $4`,
		subjectType, subjectID, objType, subjectRelation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []authz.ObjectRelation{}
	for rows.Next() {
		var or authz.ObjectRelation
		if err := rows.Scan(&or.ObjectID, &or.Relation); err != nil {
			return nil, err
		}
		out = append(out, or)
	}
	return out, rows.Err()
}

// ListForObject returns user, group and role grants alike.
func (p *PostgresStore) ListForObject(ctx context.Context, obj authz.Object) ([]authz.Grantee, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT subject_type, subject_id, subject_relation, relation FROM relation_tuples
		 WHERE object_type = $1 AND object_id = $2`,
		obj.Type, obj.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []authz.Grantee{}
	for rows.Next() {
		var subjectType, subjectID, subjectRelation, relation string
		if err := rows.Scan(&subjectType, &subjectID, &subjectRelation, &relation); err != nil {
			return nil, err
		}
		out = append(out, granteeFor(subjectType, subjectID, subjectRelation, relation))
	}
	return out, rows.Err()
}

// Both stores satisfy authz.TupleStore.
var (
	_ authz.TupleStore = (*MemoryStore)(nil)
	_ authz.TupleStore = (*PostgresStore)(nil)
)
