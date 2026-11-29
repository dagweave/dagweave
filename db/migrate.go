// Package db owns the schema. One ordered sequence of numbered SQL files,
// embedded in the binary, applied on boot under a Postgres advisory lock and
// recorded in schema_migrations with a checksum each. No migration library:
// the checksum is the one thing goose and golang-migrate do not give us, and a
// reformatted file that already ran in production is the failure this
// repo is exposed to.
package db

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Arbitrary, and it must never change: it is the whole of the mutual exclusion between replicas booting at once.
const advisoryLockID int64 = 9110253

// The ledger is not itself a migration, so it is the one table created outside them.
const createLedger = `CREATE TABLE IF NOT EXISTS schema_migrations (
    version    BIGINT      PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    checksum   TEXT        NOT NULL
)`

type migration struct {
	version  int
	name     string
	sql      string
	checksum string
}

// Migrate brings the database up to the version this binary carries. Calling it from more than one place, or process, is safe: the second caller blocks on the lock and then finds nothing pending.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	migrations, err := load()
	if err != nil {
		return err
	}

	// The lock is session-scoped, so everything below runs on this one connection.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockID); err != nil {
		return fmt.Errorf("take the migration lock: %w", err)
	}
	defer func() {
		// A cancelled ctx must not leave the lock held: the connection goes back to the pool alive, and the lock with it.
		if _, err := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, advisoryLockID); err != nil {
			log.Printf("db: releasing the migration lock failed: %v", err)
		}
	}()

	if _, err := conn.Exec(ctx, createLedger); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	applied, err := readApplied(ctx, conn)
	if err != nil {
		return err
	}
	if err := checkHistory(migrations, applied); err != nil {
		return err
	}

	for _, m := range migrations {
		if _, done := applied[m.version]; done {
			continue
		}
		if err := apply(ctx, conn, m); err != nil {
			return fmt.Errorf("apply %s: %w", m.name, err)
		}
		log.Printf("db: applied migration %s", m.name)
	}
	return nil
}

// checkHistory refuses the two shapes of corrupt history (an applied file whose checksum changed, and an unapplied migration older than the database's head), and starts against everything else including a database ahead of this binary.
func checkHistory(migrations []migration, applied map[int]string) error {
	dbMax := 0
	for v := range applied {
		if v > dbMax {
			dbMax = v
		}
	}
	for _, m := range migrations {
		sum, done := applied[m.version]
		if done && sum != m.checksum {
			return fmt.Errorf("refusing to start: %s was applied with checksum %s but this binary carries %s; "+
				"a migration that has run must never be edited, so restore the file from git. If nobody edited it, "+
				"two branches claimed version %d and renumbering one of them after it had already run looks "+
				"exactly like this", m.name, sum, m.checksum, m.version)
		}
		if !done && m.version < dbMax {
			return fmt.Errorf("refusing to start: migration %d (%s) is in this binary but the database never "+
				"applied it and is already at version %d; two branches wrote the same history and a human has "+
				"to unpick it", m.version, m.name, dbMax)
		}
	}
	if head := migrations[len(migrations)-1].version; dbMax > head {
		log.Printf("db: the database is at schema version %d and this binary knows up to %d; starting anyway", dbMax, head)
	}
	return nil
}

// apply runs one file and records it in the same transaction, so a version row can never claim work that rolled back.
func apply(ctx context.Context, conn *pgxpool.Conn, m migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// No arguments, so pgx sends this over the simple protocol and one file may hold many statements.
	if _, err := tx.Exec(ctx, m.sql); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)`, m.version, m.checksum); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func readApplied(ctx context.Context, conn *pgxpool.Conn) (map[int]string, error) {
	rows, err := conn.Query(ctx, `SELECT version, checksum FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	defer rows.Close()
	out := map[int]string{}
	for rows.Next() {
		var version int
		var checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return nil, err
		}
		out[version] = checksum
	}
	return out, rows.Err()
}

// load reads the embedded migrations in version order.
func load() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	out := make([]migration, 0, len(entries))
	seen := map[int]string{}
	for _, e := range entries {
		version, err := versionOf(e.Name())
		if err != nil {
			return nil, err
		}
		if other, dup := seen[version]; dup {
			return nil, fmt.Errorf("migrations %s and %s share version %d", other, e.Name(), version)
		}
		seen[version] = e.Name()
		body, err := fs.ReadFile(migrationFiles, path.Join("migrations", e.Name()))
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(body)
		out = append(out, migration{
			version:  version,
			name:     e.Name(),
			sql:      string(body),
			checksum: hex.EncodeToString(sum[:]),
		})
	}
	if len(out) == 0 {
		return nil, errors.New("no migrations are embedded, which cannot be right")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// versionOf reads the leading number off a name like 0002_drop_something.sql.
func versionOf(name string) (int, error) {
	digits, _, ok := strings.Cut(strings.TrimSuffix(name, ".sql"), "_")
	if !ok {
		return 0, fmt.Errorf("migration %q is not named <version>_<description>.sql", name)
	}
	version, err := strconv.Atoi(digits)
	if err != nil || version <= 0 {
		return 0, fmt.Errorf("migration %q does not start with a positive version number", name)
	}
	return version, nil
}
