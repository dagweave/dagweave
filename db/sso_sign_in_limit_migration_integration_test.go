//go:build pg_integration

package db_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/db"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The upgrade must not turn anybody away on the day: a membership that predates
// the column starts its clock when the migration runs, not when it was created,
// and a connection that predates it gets the default limit.
func TestMigrationStartsSignInClocks(t *testing.T) {
	ctx := context.Background()
	url := adoptedDatabase(t, pgtest.Start(t), "signinclocks")
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// So that the connection below predates it.
	migrateShortOf(t, pool, url, 111)
	if _, err := pool.Exec(ctx,
		`INSERT INTO sso_connections (team_id, hd_domain) SELECT id, 'acme.co.uk' FROM teams LIMIT 1`); err != nil {
		t.Fatalf("add a connection before the upgrade: %v", err)
	}

	now := func() (at time.Time) {
		if err := pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	before := now()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	after := now()

	var total, started, older int
	if err := pool.QueryRow(ctx,
		`SELECT count(*), count(*) FILTER (WHERE sso_signed_in_at BETWEEN $1 AND $2),
		        count(*) FILTER (WHERE created_at < $1) FROM team_members`, before, after).Scan(&total, &started, &older); err != nil {
		t.Fatalf("read the new column: %v", err)
	}
	if older == 0 {
		t.Fatal("no membership predates the upgrade, so this would prove nothing")
	}
	if started != total {
		t.Fatalf("%d of %d memberships started their clock at the upgrade, want all of them", started, total)
	}

	var connections, defaulted int
	if err := pool.QueryRow(ctx,
		`SELECT count(*), count(*) FILTER (WHERE sign_in_limit_days = 7) FROM sso_connections`).Scan(&connections, &defaulted); err != nil {
		t.Fatalf("read the limit: %v", err)
	}
	if connections == 0 || defaulted != connections {
		t.Fatalf("%d of %d existing connections got a limit of 7", defaulted, connections)
	}
	for _, days := range []int{-1, 31} {
		if _, err := pool.Exec(ctx, `UPDATE sso_connections SET sign_in_limit_days = $1`, days); err == nil {
			t.Errorf("the column accepted %d", days)
		}
	}
}

// migrateShortOf runs the migrations below version, recording each file as Migrate would, so that Migrate continues from there.
func migrateShortOf(t *testing.T, pool *pgxpool.Pool, url string, version int) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE public.schema_migrations (
		version BIGINT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now(), checksum TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		v, err := strconv.Atoi(strings.SplitN(filepath.Base(f), "_", 2)[0])
		if err != nil {
			t.Fatal(err)
		}
		if v >= version {
			continue
		}
		runFile(t, url, f)
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		if _, err := pool.Exec(ctx, `INSERT INTO public.schema_migrations (version, checksum) VALUES ($1, $2)`,
			v, hex.EncodeToString(sum[:])); err != nil {
			t.Fatal(err)
		}
	}
}
