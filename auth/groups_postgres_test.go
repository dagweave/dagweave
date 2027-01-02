//go:build pg_integration

// The same group and tuple contracts against a live Postgres, plus a relation_tuples
// row written before subjects became parameters, which must still decide the same
// way. Takes its database from startPostgres, like the rest of the Postgres suite.
package auth

import (
	"context"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

func TestPostgresGroupStoreCRUD(t *testing.T) {
	st := startPostgres(t)
	groupStoreCRUD(t, st, st, st)
}

func TestPostgresDeleteGroupDropsGrants(t *testing.T) {
	st := startPostgres(t)
	groupDeleteDropsGrants(t, st, st, st)
}

func TestPostgresTupleSubjectKinds(t *testing.T) {
	tupleSubjectKinds(t, startPostgres(t))
}

func TestPostgresTupleRoleSubjects(t *testing.T) {
	tupleRoleSubjects(t, startPostgres(t))
}

// A legacy row is ('user', <id>) with an empty subject_relation.
func TestPostgresLegacyUserTupleStillReads(t *testing.T) {
	st := startPostgres(t)
	ctx := context.Background()
	obj := authz.Object{Type: "workflow", ID: "wf-legacy"}
	sub := authz.Subject{UserID: "u-legacy"}

	if _, err := st.pool.Exec(ctx,
		`INSERT INTO relation_tuples
		    (object_type, object_id, relation, subject_type, subject_id, subject_relation)
		 VALUES ($1, $2, 'editor', 'user', $3, '')
		 ON CONFLICT DO NOTHING`,
		obj.Type, obj.ID, sub.UserID); err != nil {
		t.Fatalf("insert legacy tuple: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(),
			`DELETE FROM relation_tuples WHERE object_type = $1 AND object_id = $2`, obj.Type, obj.ID)
	})

	if ok, err := st.Has(ctx, obj, "editor", sub); err != nil || !ok {
		t.Fatalf("Has on a legacy row = %v, %v; want true", ok, err)
	}
	grants, err := st.ListForObject(ctx, obj)
	if err != nil || len(grants) != 1 || grants[0].UserID != sub.UserID || grants[0].GroupID != "" {
		t.Fatalf("ListForObject on a legacy row = %+v, %v", grants, err)
	}
	pairs, err := st.ListForSubject(ctx, sub, "workflow")
	if err != nil || len(pairs) != 1 || pairs[0].ObjectID != obj.ID || pairs[0].Relation != "editor" {
		t.Fatalf("ListForSubject on a legacy row = %+v, %v", pairs, err)
	}
	// Revoking finds the legacy row, so nothing is stranded.
	if err := st.Delete(ctx, obj, "editor", sub); err != nil {
		t.Fatalf("Delete legacy tuple: %v", err)
	}
	if ok, _ := st.Has(ctx, obj, "editor", sub); ok {
		t.Fatal("legacy tuple survived Delete")
	}
}
