//go:build pg_integration

package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/dagweave/dagweave/db"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The 0078 CHECK refuses an invite naming a role nobody defined when it is written.
func TestAnInviteNamingNoRoleIsRefusedAtTheWrite(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO teams (id, name, plan, personal) VALUES ('acme', 'Acme', 'free', false)`); err != nil {
		t.Fatalf("put a team in: %v", err)
	}

	insert := `INSERT INTO team_invites (id, team_id, email, role, token_hash, created_at, expires_at)
	           VALUES ($1, 'acme', 'ann@x.io', $2, $1, now(), now() + interval '1 day')`
	if _, err := pool.Exec(ctx, insert, "i-editor", "editor"); err != nil {
		t.Fatalf("an invite naming editor was refused: %v", err)
	}
	_, err = pool.Exec(ctx, insert, "i-member", "member")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("an invite naming member was written (err %v), want the check violation 23514", err)
	}
}
