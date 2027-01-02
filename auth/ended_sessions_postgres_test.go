//go:build pg_integration

package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPostgresEndedSessions(t *testing.T) { runEndedSessions(t, startPostgres(t)) }

func TestPostgresEndedSessionsPruneAndSurviveAFailedWrite(t *testing.T) {
	st := startPostgres(t)
	ctx := context.Background()
	if _, err := st.pool.Exec(ctx, `INSERT INTO ended_sessions (token_hash, provider, organisation, ended_at)
		VALUES ('old', 'oidc', false, now() - interval '31 days')`); err != nil {
		t.Fatal(err)
	}
	if err := st.EndSessionsForSSO(ctx, "nobody", SSOEnding{}); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM ended_sessions`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("old rows left: %d %v", left, err)
	}

	if err := st.CreateUser(ctx, User{ID: "u1", Email: "u1@acme.test"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.CreateSession(ctx, Session{TokenHash: "live", UserID: "u1", CreatedAt: now, ExpiresAt: now.Add(time.Hour), LastSeenAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, `DROP TABLE ended_sessions`); err != nil {
		t.Fatal(err)
	}
	if err := st.EndSessionsForSSO(ctx, "u1", SSOEnding{Provider: ProviderOIDC}); err != nil {
		t.Fatalf("a failed record stopped the sign-out: %v", err)
	}
	if _, err := st.SessionByTokenHash(ctx, "live"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("the session survived: %v", err)
	}
}
