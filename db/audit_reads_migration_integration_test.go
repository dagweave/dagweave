//go:build pg_integration

package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/dagweave/dagweave/db"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 0109 marks the old successful token-list and usage rows as reads and touches
// nothing else: not a failed attempt, not another action, not a row already a read.
// Run on rows that predate it, twice, which also proves it repeats safely. The
// append-only trigger it switches off for one statement must be back on afterwards.
func TestMigration0109MarksOnlySuccessfulViewsAsReads(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO audit_events (id, owner_id, action, outcome, is_read) VALUES
	   ('list-ok', 'acme', 'apitoken.list', 'success', false),
	   ('usage-ok', 'acme', 'apitoken.usage', 'success', false),
	   ('view-ok', 'acme', 'usage.view', 'success', false),
	   ('list-failed', 'acme', 'apitoken.list', 'failure', false),
	   ('list-denied', 'acme', 'apitoken.list', 'denied', false),
	   ('create-ok', 'acme', 'apitoken.create', 'success', false)`); err != nil {
		t.Fatalf("seed: %v", err)
	}

	body, err := os.ReadFile("migrations/0109_token_and_usage_views_are_reads_in_the_trail.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := pool.Exec(ctx, string(body)); err != nil {
			t.Fatalf("run 0109 (pass %d): %v", i+1, err)
		}
	}

	for id, wantRead := range map[string]bool{
		"list-ok": true, "usage-ok": true, "view-ok": true,
		"list-failed": false, "list-denied": false, "create-ok": false,
	} {
		var got bool
		if err := pool.QueryRow(ctx, `SELECT is_read FROM audit_events WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if got != wantRead {
			t.Errorf("%s: is_read = %v, want %v", id, got, wantRead)
		}
	}

	// The exception was for the migration only: an ordinary rewrite is refused again.
	if _, err := pool.Exec(ctx, `UPDATE audit_events SET is_read = true WHERE id = 'create-ok'`); err == nil {
		t.Fatal("audit_events accepted an UPDATE after 0109, so the append-only trigger was left off")
	}
	var enabled string
	if err := pool.QueryRow(ctx, `SELECT tgenabled FROM pg_trigger WHERE tgname = 'audit_events_no_rewrite'`).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled != "A" {
		t.Errorf("audit_events_no_rewrite tgenabled = %q, want A (ALWAYS)", enabled)
	}
}
