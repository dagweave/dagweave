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

// 0095 narrows every listing that reached the whole deployment to its own team's,
// leaves every other scope and the published flag alone, and repeats safely.
func TestAListingToEveryTeamNarrowsToItsOwn(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workflow_templates
		  (id, owner_id, base, version, name, content_hash, body, published, visibility) VALUES
		  ('t1', 'acme', 'wide', 1, 'wide-v1', 'h1', 'b', true, 'marketplace-deployment'),
		  ('t2', 'acme', 'withdrawn', 1, 'withdrawn-v1', 'h2', 'b', false, 'marketplace-deployment'),
		  ('t3', 'acme', 'own', 1, 'own-v1', 'h3', 'b', true, 'marketplace'),
		  ('t4', 'acme', 'shared', 1, 'shared-v1', 'h4', 'b', true, 'team'),
		  ('t5', 'acme', 'mine', 1, 'mine-v1', 'h5', 'b', false, 'private')`); err != nil {
		t.Fatalf("seed: %v", err)
	}

	body, err := os.ReadFile("migrations/0095_no_listing_reaches_every_team.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := pool.Exec(ctx, string(body)); err != nil {
			t.Fatalf("run 0095 (pass %d): %v", i+1, err)
		}
	}

	for name, want := range map[string]struct {
		visibility string
		published  bool
	}{
		"wide-v1":      {"marketplace", true},
		"withdrawn-v1": {"marketplace", false},
		"own-v1":       {"marketplace", true},
		"shared-v1":    {"team", true},
		"mine-v1":      {"private", false},
	} {
		var visibility string
		var published bool
		if err := pool.QueryRow(ctx, `SELECT visibility, published FROM workflow_templates WHERE name = $1`, name).Scan(&visibility, &published); err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if visibility != want.visibility || published != want.published {
			t.Errorf("%s: visibility %q published %v, want %q %v", name, visibility, published, want.visibility, want.published)
		}
	}
}
