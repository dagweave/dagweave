//go:build pg_integration

package db_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/dagweave/dagweave/db"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 0094 spends the trial of every team that has already connected a cluster or taken
// a higher tier, and leaves every other team able to have one. It is
// run twice more against rows that predate it, which also proves it repeats safely.
func TestTeamsThatConnectedOrPaidHaveSpentTheirTrial(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO teams (id, name, plan, personal) VALUES
		   ('new', 'New', 'free', false),
		   ('dev', 'Dev', 'starter', false),
		   ('pro', 'Pro', 'pro', false),
		   ('biz', 'Biz', 'business', false),
		   ('cluster', 'Cluster', 'free', false),
		   ('pending', 'Pending', 'free', false),
		   ('laptop', 'Laptop', 'starter', false),
		   ('paid-pro', 'Paid Pro', 'free', false),
		   ('paid-dev', 'Paid Dev', 'free', false)`,
		`INSERT INTO teams (id, name, plan, personal, business_trial_ends_at) VALUES
		   ('trialling', 'Trialling', 'free', false, '2030-01-01T00:00:00Z')`,
		`INSERT INTO connectors (id, owner_id, name, enrollment_token_hash, enrolled, kind) VALUES
		   ('c1', 'cluster', 'prod', 'h1', true, 'cluster'),
		   ('c2', 'pending', 'prod', 'h2', false, 'cluster'),
		   ('c3', 'laptop', 'mac', 'h3', true, 'local')`,
		`INSERT INTO audit_events (id, owner_id, action, outcome, details) VALUES
		   ('a1', 'paid-pro', 'billing.plan.changed', 'success', '{"plan": "pro", "from": "free"}'),
		   ('a2', 'paid-pro', 'billing.plan.changed', 'success', '{"plan": "free", "from": "pro"}'),
		   ('a3', 'paid-dev', 'billing.plan.changed', 'success', '{"plan": "starter", "from": "free"}')`,
		`UPDATE teams SET business_trial_ends_at = NULL WHERE id <> 'trialling'`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	body, err := os.ReadFile("migrations/0094_a_first_cluster_starts_a_business_trial.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := pool.Exec(ctx, string(body)); err != nil {
			t.Fatalf("run 0094 (pass %d): %v", i+1, err)
		}
	}

	trialling := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for id, spent := range map[string]bool{
		"new": false, "dev": false, "pending": false, "laptop": false, "paid-dev": false,
		"pro": true, "biz": true, "cluster": true, "paid-pro": true,
	} {
		var ends *time.Time
		if err := pool.QueryRow(ctx, `SELECT business_trial_ends_at FROM teams WHERE id = $1`, id).Scan(&ends); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if (ends != nil) != spent {
			t.Errorf("%s: business_trial_ends_at = %v, want spent %v", id, ends, spent)
		}
	}
	var ends time.Time
	if err := pool.QueryRow(ctx, `SELECT business_trial_ends_at FROM teams WHERE id = 'trialling'`).Scan(&ends); err != nil {
		t.Fatal(err)
	}
	if !ends.Equal(trialling) {
		t.Errorf("a running trial was rewritten to %v, want %v", ends, trialling)
	}
}
