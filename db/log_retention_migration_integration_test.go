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

// A retention staff set by override becomes the team's own setting, so the team
// can see it and change it, and the override that would have capped it goes.
// Teams without one keep NULL, which reads as the default year and is never
// written back, and a team that already chose keeps its choice. 0093 has already
// run on this database, so it is run twice more against rows that predate it,
// which also proves it is safe to repeat.
func TestARetentionOverrideBecomesTheTeamsOwnSetting(t *testing.T) {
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
		`INSERT INTO teams (id, name, plan, personal, quota_overrides) VALUES
		   ('light', 'Light', 'business', false, '{"log_retention_hours": 240}'),
		   ('mixed', 'Mixed', 'pro', false, '{"log_retention_hours": 720, "log_gb_stored": 300}'),
		   ('plain', 'Plain', 'pro', false, NULL),
		   ('other', 'Other', 'pro', false, '{"log_gb_month": 7}')`,
		`INSERT INTO teams (id, name, plan, personal, quota_overrides, log_retention_hours) VALUES
		   ('chose', 'Chose', 'pro', false, '{"log_retention_hours": 240}', 48)`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	body, err := os.ReadFile("migrations/0093_a_team_chooses_how_long_its_logs_stay.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := pool.Exec(ctx, string(body)); err != nil {
			t.Fatalf("run 0093 (pass %d): %v", i+1, err)
		}
	}

	want := map[string]struct {
		hours     *int
		overrides string
	}{
		"light": {ptr(240), ""},
		"mixed": {ptr(720), `{"log_gb_stored": 300}`},
		"plain": {nil, ""},
		"other": {nil, `{"log_gb_month": 7}`},
		"chose": {ptr(48), `{"log_retention_hours": 240}`},
	}
	for id, w := range want {
		var hours *int
		var overrides *string
		if err := pool.QueryRow(ctx, `SELECT log_retention_hours, quota_overrides::text FROM teams WHERE id = $1`, id).Scan(&hours, &overrides); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if (hours == nil) != (w.hours == nil) || (hours != nil && *hours != *w.hours) {
			t.Errorf("%s: log_retention_hours = %v, want %v", id, orNil(hours), orNil(w.hours))
		}
		if got := orEmpty(overrides); got != w.overrides {
			t.Errorf("%s: quota_overrides = %q, want %q", id, got, w.overrides)
		}
	}
}

func ptr(n int) *int { return &n }

func orNil(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func orEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
