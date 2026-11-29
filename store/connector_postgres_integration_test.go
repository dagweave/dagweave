//go:build pg_integration

// Real-Postgres integration test for enrollment consumption. The memory store
// spends the token in Go, but the property that matters lives in one UPDATE: it
// clears the stored hash and it only matches a connector that is not enrolled yet.
// Only a real database proves both, so this is gated behind the pg_integration
// build tag (needs docker) and excluded from `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresEnrollmentIsSingleUseIntegration -v
package store

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

// Expiry and the one-key-one-connector rule both live in SQL (a time predicate on the redemption UPDATE, and a unique index), so only a real database proves either.
func TestPostgresEnrollmentLifecycleIntegration(t *testing.T) {
	p := startPostgres(t)

	p.EnrollmentTokenTTL = -time.Minute
	stale, staleToken, err := p.CreateConnector("alice", "stale")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	p.EnrollmentTokenTTL = 0

	// Still resolvable: Enroll has to tell an expired token from one that never existed.
	c, err := p.GetConnectorByTokenHash(HashToken(staleToken))
	if err != nil || c.ID != stale {
		t.Fatalf("lookup of an expired token = %+v (err %v), want the connector", c, err)
	}
	if c.EnrollmentExpiresAt == nil || !c.EnrollmentTokenExpired(time.Now()) {
		t.Fatalf("stored expiry %v does not read as expired", c.EnrollmentExpiresAt)
	}
	if err := p.BindEnrollment(stale, bytes.Repeat([]byte{0x03}, 32), "cluster-1", "v1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bind with an expired token: err = %v, want ErrNotFound", err)
	}

	key := bytes.Repeat([]byte{0x04}, 32)
	first, _, err := p.CreateConnector("alice", "first")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := p.BindEnrollment(first, key, "cluster-2", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	if got, err := p.GetConnectorByPublicKey(key); err != nil || got.ID != first {
		t.Fatalf("GetConnectorByPublicKey = %q (err %v), want %q", got.ID, err, first)
	}

	// The reinstall shape: a live token, and a key the database already calls someone else.
	second, _, err := p.CreateConnector("alice", "second")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := p.BindEnrollment(second, key, "cluster-3", "v1"); err == nil {
		t.Fatal("a second connector bound a key the first already holds")
	}
}

func TestPostgresEnrollmentIsSingleUseIntegration(t *testing.T) {
	p := startPostgres(t)

	id, token, err := p.CreateConnector("alice", "c")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if c, err := p.GetConnectorByTokenHash(HashToken(token)); err != nil || c.ID != id {
		t.Fatalf("pre-bind lookup = %+v (err %v), want the connector", c, err)
	}

	key := bytes.Repeat([]byte{0x01}, 32)
	if err := p.BindEnrollment(id, key, "cluster-1", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}

	// Spent: the token buys nothing on a second presentation.
	if _, err := p.GetConnectorByTokenHash(HashToken(token)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("post-bind lookup: err = %v, want ErrNotFound", err)
	}
	other := bytes.Repeat([]byte{0x02}, 32)
	if err := p.BindEnrollment(id, other, "cluster-2", "v2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second bind: err = %v, want ErrNotFound", err)
	}

	c, err := p.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if !bytes.Equal(c.PublicKey, key) {
		t.Fatal("the second bind overwrote the bound key")
	}
	if !c.Enrolled || c.EnrollmentTokenHash != "" {
		t.Fatalf("after bind: enrolled=%v hash=%q, want enrolled with no hash", c.Enrolled, c.EnrollmentTokenHash)
	}
}

// The check and the write share one UPDATE, so only a real database proves the predicate and the missing-row fallback.
func TestPostgresAGoodbyeOutranksALateBeatFromItsOwnSessionIntegration(t *testing.T) {
	p := startPostgres(t)
	id, _, err := p.CreateConnector("alice", "laptop")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	checkGoodbyeOutranksItsOwnSession(t, p, id)
}

// The sessions are read and written under a row lock, and the reaper's claim clears them in its own UPDATE.
func TestPostgresAGoodbyeLeavesAConnectorOnlineWhileAnotherRunIsBeatingIntegration(t *testing.T) {
	p := startPostgres(t)
	id, _, err := p.CreateConnector("alice", "laptop")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := p.BindEnrollment(id, bytes.Repeat([]byte{0x05}, 32), "laptop", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	checkTwoRunsOnOneConnector(t, p, id)
}

// COALESCE is what keeps the first start, so only a real database proves it.
func TestPostgresLocalGraceStartsOnceIntegration(t *testing.T) {
	p := startPostgres(t)
	id, _, err := p.CreateConnector("alice", "laptop")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	checkLocalGraceStartsOnce(t, p, id)
}

// Jtis live in Postgres so two API replicas share one replay table: whichever sees a
// captured assertion second must lose the insert. Only a real database proves the
// primary key does that.
func TestPostgresAssertionJTIIsSingleUseIntegration(t *testing.T) {
	p := startPostgres(t)
	until := time.Now().Add(5 * time.Minute)

	if err := p.ConsumeAssertionJTI("jti-pg-1", "conn-1", until); err != nil {
		t.Fatalf("first spend: %v", err)
	}
	if err := p.ConsumeAssertionJTI("jti-pg-1", "conn-1", until); !errors.Is(err, ErrReplayedAssertion) {
		t.Fatalf("replayed spend: err = %v, want ErrReplayedAssertion", err)
	}
	if err := p.ConsumeAssertionJTI("jti-pg-2", "conn-1", until); err != nil {
		t.Fatalf("a different jti: %v", err)
	}

	// An expired row is reclaimable; the assertion behind it is rejected on exp anyway.
	if err := p.ConsumeAssertionJTI("jti-pg-3", "conn-1", time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("spend soon-stale: %v", err)
	}
	if err := p.ConsumeAssertionJTI("jti-pg-3", "conn-1", until); err != nil {
		t.Fatalf("stale jti was not reclaimable: %v", err)
	}
	if err := p.PruneAssertionJTIs(); err != nil {
		t.Fatalf("PruneAssertionJTIs: %v", err)
	}
	if err := p.ConsumeAssertionJTI("jti-pg-1", "conn-1", until); !errors.Is(err, ErrReplayedAssertion) {
		t.Fatalf("prune dropped a live jti: err = %v, want ErrReplayedAssertion", err)
	}
}

// The idempotence rests on the advisory lock and the owner-and-name read in one transaction, so it wants a real database too.
func TestPostgresSeedConnectorIntegration(t *testing.T) {
	seedConnectorContract(t, startPostgres(t))
}
