//go:build pg_integration

package db_test

import (
	"context"
	"slices"
	"testing"

	"github.com/dagweave/dagweave/db"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// An upgrade drops the grants a deleted group left behind, and no other grant.
func TestDeletedGroupGrantsMigration(t *testing.T) {
	ctx := context.Background()
	url := adoptedDatabase(t, pgtest.Start(t), "deletedgroup")
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	migrateShortOf(t, pool, url, 122)

	if _, err := pool.Exec(ctx, `
		INSERT INTO teams (id, name) VALUES ('team-drop', 'Drop');
		INSERT INTO groups (id, team_id, name) VALUES ('g-live', 'team-drop', 'live');
		INSERT INTO relation_tuples (object_type, object_id, relation, subject_type, subject_id, subject_relation) VALUES
			('workflow', 'wf-drop', 'runner', 'group', 'g-live', 'member'),
			('workflow', 'wf-drop', 'runner', 'group', 'g-gone', 'member'),
			('connector', 'c-drop', 'dispatcher', 'group', 'g-gone', 'member'),
			('workflow', 'wf-drop', 'runner', 'user', 'g-gone', '')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := readStrings(t, ctx, url, `SELECT object_id || ' ' || subject_type || ' ' || subject_id
		FROM relation_tuples WHERE object_id IN ('wf-drop', 'c-drop') ORDER BY 1`)
	if want := []string{"wf-drop group g-live", "wf-drop user g-gone"}; !slices.Equal(got, want) {
		t.Fatalf("grants after the upgrade = %q, want %q", got, want)
	}
}
