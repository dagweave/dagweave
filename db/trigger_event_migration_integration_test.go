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

// An upgrade invents no event for a trigger that was there before it.
func TestTriggerEventMigrationApplies(t *testing.T) {
	ctx := context.Background()
	url := adoptedDatabase(t, pgtest.Start(t), "triggerevent")
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	migrateShortOf(t, pool, url, 119)
	if _, err := pool.Exec(ctx, `INSERT INTO triggers (id, owner_id, workflow_id, connector_id, namespace, type, enabled, created_at, updated_at)
		SELECT 'tr-old', id, 'wf', 'conn', 'argo', 's3', true, now(), now() FROM teams LIMIT 1`); err != nil {
		t.Fatalf("write an old trigger: %v", err)
	}
	const rows = `SELECT (to_jsonb(t) - 'last_event_at' - 'last_event_outcome' - 'last_event_detail')::text FROM triggers t ORDER BY 1`
	before := readStrings(t, ctx, url, rows)
	if len(before) == 0 {
		t.Fatal("the database holds no triggers, so this would prove nothing")
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if after := readStrings(t, ctx, url, rows); !slices.Equal(before, after) {
		t.Fatalf("the upgrade changed rows\nbefore: %q\nafter:  %q", before, after)
	}
	var invented int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM triggers WHERE last_event_at IS NOT NULL
		OR last_event_outcome <> '' OR last_event_detail <> ''`).Scan(&invented); err != nil || invented != 0 {
		t.Fatalf("the upgrade invented %d events, %v", invented, err)
	}
}
