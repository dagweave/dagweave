//go:build pg_integration

package db_test

import (
	"context"
	"testing"

	"github.com/dagweave/dagweave/db"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The snapshot's memberships were written before the column existed. Every one of
// them has to come out still getting alerts, and so does a row written since that
// does not name the column.
func TestMigrationAddsAlertMute(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, adoptedDatabase(t, pgtest.Start(t), "alertmute"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var before int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM team_members`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before == 0 {
		t.Fatal("the snapshot holds no memberships, so this would prove nothing")
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO team_members (team_id, user_id, role) VALUES ('user-ada', 'user-grace', 'viewer')`); err != nil {
		t.Fatalf("add a member without naming the column: %v", err)
	}

	var total, unmuted int
	if err := pool.QueryRow(ctx,
		`SELECT count(*), count(*) FILTER (WHERE NOT mute_alerts) FROM team_members`).Scan(&total, &unmuted); err != nil {
		t.Fatalf("read the new column: %v", err)
	}
	if total < before+1 || unmuted != total {
		t.Fatalf("%d of %d memberships read as not muted (%d before the migration), want all of them", unmuted, total, before)
	}
	if _, err := pool.Exec(ctx, `UPDATE team_members SET mute_alerts = NULL`); err == nil {
		t.Fatal("mute_alerts accepted a NULL, which is neither muted nor not")
	}
}
