//go:build pg_integration

// The auth store's Postgres suite, and the container the rest of package auth's
// Postgres tests take their database from. It stands up its own Postgres, as
// store's pg_integration suite does, behind the same tag.
package auth

import (
	"context"
	"testing"
	"time"

	"github.com/dagweave/dagweave/internal/pgtest"
)

// startPostgres opens a PostgresStore on an empty database (db.Migrate applied),
// registering teardown with t.Cleanup. Where that database comes from is
// internal/pgtest: an address in the environment, or a container of its own.
func startPostgres(t *testing.T) *PostgresStore {
	t.Helper()
	st, err := NewPostgresStore(context.Background(), pgtest.Fresh(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

// The SQL half of the shared table in invite_scope_test.go, which is the only
// place the invite store's team scoping and pending rule are written down.
func TestPostgresInviteScope(t *testing.T) {
	runInviteScope(t, startPostgres(t))
}

// Accepting is one transaction: a membership write that fails leaves the invite pending, not spent on nobody.
func TestPostgresAcceptInviteIsAllOrNothing(t *testing.T) {
	st := startPostgres(t)
	ctx := context.Background()
	if err := st.CreateTeam(ctx, Team{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInvite(ctx, TeamInvite{ID: "i1", TeamID: "acme", Email: "ann@x.io", Role: RoleEditor,
		TokenHash: "h1", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := st.AcceptInvite(ctx, "h1", "no-such-user", time.Now()); err == nil {
		t.Fatal("accepting for a user that does not exist succeeded")
	}
	if _, err := st.InviteByHash(ctx, "h1"); err != nil {
		t.Fatalf("the failed accept spent the invite anyway (%v), so the link is dead and nobody joined", err)
	}
}

// The SQL half of the shared table in token_hash_scope_test.go, which is where the
// three hash-keyed lookups say what they actually guarantee without an owner.
func TestPostgresTokenHashScope(t *testing.T) {
	runTokenHashScope(t, startPostgres(t))
}

// The Postgres half of token_scope_edit_test.go.
func TestPostgresTokenScopeEdit(t *testing.T) {
	runTokenScopeEdit(t, startPostgres(t))
}

func TestPostgresUserRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := startPostgres(t)

	id, _ := NewUserID()
	email := "u-" + id + "@example.com"
	hash, _ := Hash("pw")
	u := User{ID: id, Email: email, PasswordHash: hash, CreatedAt: time.Now()}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	got, err := st.UserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	if got.ID != id || got.PasswordHash != hash {
		t.Fatalf("round trip mismatch: %+v", got)
	}

	// Duplicate email maps onto ErrEmailTaken.
	if err := st.CreateUser(ctx, User{ID: id + "x", Email: email, PasswordHash: hash, CreatedAt: time.Now()}); err != ErrEmailTaken {
		t.Fatalf("want ErrEmailTaken, got %v", err)
	}

	if _, err := st.UserByEmail(ctx, "missing@example.com"); err != ErrUserNotFound {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}

// TestPostgresLinkIdentity runs the OAuth link against a real database. The memory
// store refuses an overwrite in Go and Postgres in ON CONFLICT, and a divergence
// would let one GitHub account take over another's row.
func TestPostgresLinkIdentity(t *testing.T) {
	ctx := context.Background()
	st := startPostgres(t)

	id, _ := NewUserID()
	email := "gh-" + id + "@example.com"
	hash, _ := Hash("pw")
	if err := st.CreateUser(ctx, User{ID: id, Email: email, PasswordHash: hash, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st.UserByIdentity(ctx, ProviderGitHub, "ghid-"+id); err != ErrUserNotFound {
		t.Fatalf("the account starts out linked, so nothing below is about linking: %v", err)
	}

	linked, _, err := LinkOrCreateOAuthUser(ctx, st, ProviderGitHub, "ghid-"+id, email)
	if err != nil {
		t.Fatalf("LinkOrCreateOAuthUser: %v", err)
	}
	if linked.ID != id {
		t.Fatalf("the sign-in landed on %s rather than the account that owns the address", linked.ID)
	}
	if u, err := st.UserByIdentity(ctx, ProviderGitHub, "ghid-"+id); err != nil || u.ID != id {
		t.Fatalf("no link was written, so the next sign-in repeats this one: %+v, %v", u, err)
	}
	if !linked.EmailVerified {
		t.Fatal("the link left the address unconfirmed; a provider-verified link must confirm it")
	}
	got, err := st.UserByIdentity(ctx, ProviderGitHub, "ghid-"+id)
	if err != nil || got.ID != id {
		t.Fatalf("UserByIdentity after the link returned %+v, %v", got, err)
	}

	// A second identity on the same row is refused by ON CONFLICT, not by an error.
	if err := st.LinkIdentity(ctx, id, ProviderGitHub, "ghid-second-"+id); err != nil {
		t.Fatalf("re-linking an already-linked account must be a quiet no-op, got: %v", err)
	}
	after, err := st.UserByIdentity(ctx, ProviderGitHub, "ghid-"+id)
	if err != nil || after.ID != id {
		t.Fatalf("the second identity took the first one's place: %+v, %v", after, err)
	}
	if _, err := st.UserByIdentity(ctx, ProviderGitHub, "ghid-second-"+id); err != ErrUserNotFound {
		t.Fatalf("the second identity resolves to an account: %v", err)
	}
}

func TestPostgresSessionRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := startPostgres(t)

	id, _ := NewUserID()
	hash, _ := Hash("pw")
	if err := st.CreateUser(ctx, User{ID: id, Email: "s-" + id + "@example.com", PasswordHash: hash, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	s := NewSessions(st, time.Hour)
	token, err := s.Issue(ctx, id)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	uid, err := s.Verify(ctx, token)
	if err != nil || uid != id {
		t.Fatalf("Verify: uid=%q err=%v", uid, err)
	}
	if err := s.Revoke(ctx, token); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := s.Verify(ctx, token); err != ErrSessionNotFound {
		t.Fatalf("after revoke: want ErrSessionNotFound, got %v", err)
	}

	// A Google session has to read back as one, or an SSO team could never approve a machine.
	token, err = s.IssueVia(ctx, id, ProviderGoogle)
	if err != nil {
		t.Fatalf("IssueVia: %v", err)
	}
	sess, err := st.SessionByTokenHash(ctx, hashToken(token))
	if err != nil || sess.SignInProvider != ProviderGoogle {
		t.Fatalf("session provider = %q (err %v), want google", sess.SignInProvider, err)
	}
}

// The SQL half of the shared table in sso_scope_test.go, where a unique index, a
// CASE in an upsert and a CHECK stand in for what memory does in Go.
func TestPostgresSSOScope(t *testing.T) {
	runSSOScope(t, startPostgres(t))
}
