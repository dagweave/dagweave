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

// An upgrade touches no membership and tells nobody anything about a team they left before it.
func TestRemovalNoticeMigrationApplies(t *testing.T) {
	ctx := context.Background()
	url := adoptedDatabase(t, pgtest.Start(t), "removalnotice")
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	migrateShortOf(t, pool, url, 117)

	const rows = `SELECT 'member ' || to_jsonb(m)::text FROM team_members m
		UNION ALL SELECT 'team ' || to_jsonb(x)::text FROM teams x
		UNION ALL SELECT 'user ' || to_jsonb(u)::text FROM users u
		ORDER BY 1`
	before := readStrings(t, ctx, url, rows)
	if len(before) == 0 {
		t.Fatal("the database holds no rows, so this would prove nothing")
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if after := readStrings(t, ctx, url, rows); !slices.Equal(before, after) {
		t.Fatalf("the upgrade changed rows\nbefore: %q\nafter:  %q", before, after)
	}
	var notices int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM removal_notices`).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("the upgrade wrote %d notices, %v", notices, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO removal_notices (id, user_id, team_name) VALUES ('n1', 'user-ada', 'Acme')`); err != nil {
		t.Fatalf("write a notice: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO removal_notices (id, user_id, team_name) VALUES ('n2', 'nobody', 'Acme')`); err == nil {
		t.Fatal("a notice for an account that does not exist was accepted")
	}
}
