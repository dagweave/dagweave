package store

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

func TestConnectorCreateAndGet(t *testing.T) {
	m := NewMemory()

	id, token, err := m.CreateConnector("alice", "prod-cluster")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if id == "" || token == "" {
		t.Fatalf("want non-empty id and token, got id=%q token=%q", id, token)
	}

	c, err := m.GetConnector(id, "alice")
	if err != nil {
		t.Fatalf("GetConnector: %v", err)
	}
	if c.Name != "prod-cluster" || c.Status != ConnectorStatusPending || c.Enrolled {
		t.Fatalf("unexpected connector: %+v", c)
	}
	// The plaintext token is not stored; only its hash.
	if c.EnrollmentTokenHash != HashToken(token) {
		t.Fatalf("stored hash does not match HashToken(token)")
	}
	if c.EnrollmentTokenHash == token {
		t.Fatalf("plaintext token must not be stored")
	}

	// Another owner cannot read it (ErrNotFound, not a leak).
	if _, err := m.GetConnector(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner Get: want ErrNotFound, got %v", err)
	}
}

func TestConnectorListAndDelete(t *testing.T) {
	m := NewMemory()
	id, _, _ := m.CreateConnector("alice", "one")
	m.CreateConnector("alice", "two")
	m.CreateConnector("bob", "other")

	list, err := m.ListConnectors("alice")
	if err != nil {
		t.Fatalf("ListConnectors: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("want 2 connectors for alice, got %d", len(list))
	}

	if err := m.DeleteConnector(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner Delete: want ErrNotFound, got %v", err)
	}
	if err := m.DeleteConnector(id, "alice"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	list, _ = m.ListConnectors("alice")
	if len(list) != 1 {
		t.Fatalf("want 1 connector after delete, got %d", len(list))
	}
}

func TestConnectorTokenHashLookup(t *testing.T) {
	m := NewMemory()
	id, token, _ := m.CreateConnector("alice", "c")

	c, err := m.GetConnectorByTokenHash(HashToken(token))
	if err != nil {
		t.Fatalf("GetConnectorByTokenHash: %v", err)
	}
	if c.ID != id {
		t.Fatalf("hash lookup returned id %q, want %q", c.ID, id)
	}
	if _, err := m.GetConnectorByTokenHash("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown hash: want ErrNotFound, got %v", err)
	}
}

func TestConnectorBindEnrollment(t *testing.T) {
	m := NewMemory()
	id, _, _ := m.CreateConnector("alice", "c")

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := m.BindEnrollment(id, pub, "cluster-1", "v1.2.3"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}

	c, err := m.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if !c.Enrolled || c.Status != ConnectorStatusOnline {
		t.Fatalf("want enrolled+online, got enrolled=%v status=%q", c.Enrolled, c.Status)
	}
	if !bytes.Equal(c.PublicKey, pub) || c.ClusterID != "cluster-1" || c.ConnectorVersion != "v1.2.3" {
		t.Fatalf("bind fields not persisted: %+v", c)
	}
	if c.EnrolledAt == nil || c.LastSeenAt == nil {
		t.Fatalf("want enrolled_at and last_seen_at set")
	}
}

// The bind spends the token, so the hash stops resolving and no second bind lands.
func TestConnectorBindSpendsTheToken(t *testing.T) {
	m := NewMemory()
	id, token, _ := m.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	if err := m.BindEnrollment(id, pub, "cluster-1", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	if _, err := m.GetConnectorByTokenHash(HashToken(token)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("token hash still resolves after bind: %v", err)
	}

	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := m.BindEnrollment(id, other, "cluster-2", "v2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second bind: want ErrNotFound, got %v", err)
	}
	c, _ := m.GetConnectorByID(id)
	if !bytes.Equal(c.PublicKey, pub) {
		t.Fatal("second bind overwrote the bound key")
	}
}

// A token nobody redeemed inside its window buys nothing afterwards.
func TestConnectorBindRefusesExpiredToken(t *testing.T) {
	m := NewMemory()
	m.EnrollmentTokenTTL = -time.Minute
	id, token, _ := m.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	// The token still resolves: Enroll needs to tell "expired" from "never existed".
	c, err := m.GetConnectorByTokenHash(HashToken(token))
	if err != nil || c.ID != id {
		t.Fatalf("lookup of an expired token = %+v (err %v), want the connector", c, err)
	}
	if !c.EnrollmentTokenExpired(time.Now()) {
		t.Fatalf("token expiring at %v should read as expired", c.EnrollmentExpiresAt)
	}

	if err := m.BindEnrollment(id, pub, "cluster-1", "v1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bind with an expired token: want ErrNotFound, got %v", err)
	}
	after, _ := m.GetConnectorByID(id)
	if after.Enrolled || after.PublicKey != nil {
		t.Fatalf("an expired token still bound the connector: %+v", after)
	}
}

// A token minted with the default TTL is redeemable now and dies within the day.
func TestConnectorTokenExpiryDefaults(t *testing.T) {
	m := NewMemory()
	id, _, _ := m.CreateConnector("alice", "c")

	c, _ := m.GetConnectorByID(id)
	if c.EnrollmentExpiresAt == nil {
		t.Fatal("a freshly minted token carries no expiry")
	}
	if c.EnrollmentTokenExpired(time.Now()) {
		t.Fatal("a freshly minted token already reads as expired")
	}
	if !c.EnrollmentTokenExpired(time.Now().Add(DefaultEnrollmentTokenTTL + time.Minute)) {
		t.Fatalf("token outlived DefaultEnrollmentTokenTTL: expires %v", c.EnrollmentExpiresAt)
	}
}

// The bound key resolves back to exactly one connector, which is what stops a second row claiming it.
func TestConnectorGetByPublicKey(t *testing.T) {
	m := NewMemory()
	id, _, _ := m.CreateConnector("alice", "c")
	pending, _, _ := m.CreateConnector("alice", "not-yet")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	if _, err := m.GetConnectorByPublicKey(pub); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unbound key: want ErrNotFound, got %v", err)
	}
	if err := m.BindEnrollment(id, pub, "cluster-1", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	c, err := m.GetConnectorByPublicKey(pub)
	if err != nil || c.ID != id {
		t.Fatalf("GetConnectorByPublicKey = %q (err %v), want %q", c.ID, err, id)
	}

	// A pending connector's key is empty, so an empty argument must not resolve to it.
	if got, err := m.GetConnectorByPublicKey(nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty key resolved to %q (err %v), want ErrNotFound; pending is %q", got.ID, err, pending)
	}
}

func TestConnectorTouchHeartbeat(t *testing.T) {
	m := NewMemory()
	id, _, _ := m.CreateConnector("alice", "c")

	served := []ServedInstance{{ArgoInstanceID: "argo-1", Namespace: "argo", Healthy: true}}
	if err := m.TouchHeartbeat(id, "v2", served, nil, ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	c, _ := m.GetConnectorByID(id)
	if c.ConnectorVersion != "v2" || len(c.ServedInstances) != 1 || c.LastSeenAt == nil {
		t.Fatalf("heartbeat not applied: %+v", c)
	}
	if c.ServedInstances[0].ArgoInstanceID != "argo-1" {
		t.Fatalf("served instance not stored: %+v", c.ServedInstances)
	}
}

func TestAGoodbyeOutranksALateBeatFromItsOwnSession(t *testing.T) {
	m := NewMemory()
	id, _, _ := m.CreateConnector("alice", "laptop")
	checkGoodbyeOutranksItsOwnSession(t, m, id)
}

// A late beat from the goodbye's own session is ignored, and a beat from a new session is the next run.
func checkGoodbyeOutranksItsOwnSession(t *testing.T, s ConnectorStore, id string) {
	t.Helper()
	served := []ServedInstance{{ArgoInstanceID: "local", Namespace: "argo", Healthy: true}}
	beat := func(session, status string) {
		t.Helper()
		if err := s.TouchHeartbeatInSession(id, session, "v1", served, nil, status); err != nil {
			t.Fatalf("TouchHeartbeatInSession(%q, %s): %v", session, status, err)
		}
	}
	stored := func() string {
		t.Helper()
		c, err := s.GetConnectorByID(id)
		if err != nil {
			t.Fatalf("GetConnectorByID: %v", err)
		}
		return c.Status
	}

	beat("run-1", ConnectorStatusOnline)
	beat("run-1", ConnectorStatusDisconnected)
	beat("run-1", ConnectorStatusOnline)
	if got := stored(); got != ConnectorStatusDisconnected {
		t.Errorf("a late beat from the goodbye's own session left the connector %q, want disconnected", got)
	}
	beat("run-2", ConnectorStatusOnline)
	if got := stored(); got != ConnectorStatusOnline {
		t.Errorf("a beat from the next run left the connector %q, want online", got)
	}
	beat("", ConnectorStatusDisconnected)
	beat("", ConnectorStatusOnline)
	if got := stored(); got != ConnectorStatusOnline {
		t.Errorf("a beat naming no session, after a goodbye naming none, left the connector %q, want online", got)
	}
	if err := s.TouchHeartbeatInSession("no-such-connector", "run-1", "v1", served, nil, ConnectorStatusOnline); !errors.Is(err, ErrNotFound) {
		t.Errorf("a beat for a connector that does not exist: err = %v, want ErrNotFound", err)
	}
}

func TestAGoodbyeLeavesAConnectorOnlineWhileAnotherRunIsBeating(t *testing.T) {
	m := NewMemory()
	id, _, _ := m.CreateConnector("alice", "laptop")
	if err := m.BindEnrollment(id, bytes.Repeat([]byte{0x05}, ed25519.PublicKeySize), "laptop", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	checkTwoRunsOnOneConnector(t, m, id)
}

// Two sessions on one connector: the first goodbye leaves it online, the second disconnects it, and the reaper's claim forgets both.
func checkTwoRunsOnOneConnector(t *testing.T, s ConnectorStore, id string) {
	t.Helper()
	beat := func(session, status string) {
		t.Helper()
		if err := s.TouchHeartbeatInSession(id, session, "v1", nil, nil, status); err != nil {
			t.Fatalf("TouchHeartbeatInSession(%q, %s): %v", session, status, err)
		}
	}
	stored := func() string {
		t.Helper()
		c, err := s.GetConnectorByID(id)
		if err != nil {
			t.Fatalf("GetConnectorByID: %v", err)
		}
		return c.Status
	}

	beat("run-a", ConnectorStatusOnline)
	beat("run-b", ConnectorStatusOnline)
	beat("run-a", ConnectorStatusDisconnected)
	if got := stored(); got != ConnectorStatusOnline {
		t.Errorf("run-a's goodbye left the connector %q while run-b was still beating, want online", got)
	}
	beat("run-a", ConnectorStatusOnline)
	beat("run-b", ConnectorStatusDisconnected)
	if got := stored(); got != ConnectorStatusDisconnected {
		t.Errorf("run-b's goodbye, after a late beat from run-a, left the connector %q, want disconnected", got)
	}

	beat("run-c", ConnectorStatusOnline)
	beat("run-d", ConnectorStatusOnline)
	claimed, err := s.MarkOfflineConnectors(time.Now().Add(time.Minute))
	if err != nil || len(claimed) != 1 {
		t.Fatalf("MarkOfflineConnectors claimed %d connectors (err %v), want 1", len(claimed), err)
	}
	beat("run-e", ConnectorStatusOnline)
	beat("run-e", ConnectorStatusDisconnected)
	if got := stored(); got != ConnectorStatusDisconnected {
		t.Errorf("a clean run after the reaper's claim left the connector %q, want disconnected", got)
	}
}

func TestConsumeAssertionJTIIsSingleUse(t *testing.T) {
	m := NewMemory()
	until := time.Now().Add(5 * time.Minute)

	if err := m.ConsumeAssertionJTI("jti-1", "conn-1", until); err != nil {
		t.Fatalf("first spend: %v", err)
	}
	if err := m.ConsumeAssertionJTI("jti-1", "conn-1", until); !errors.Is(err, ErrReplayedAssertion) {
		t.Fatalf("second spend: want ErrReplayedAssertion, got %v", err)
	}
	if err := m.ConsumeAssertionJTI("jti-2", "conn-1", until); err != nil {
		t.Fatalf("a different jti from the same connector: %v", err)
	}
}

// Pruning only reclaims jtis whose assertion has expired, so the window it
// reopens is one the expiry check already closes.
func TestPruneAssertionJTIsKeepsLiveEntries(t *testing.T) {
	m := NewMemory()
	if err := m.ConsumeAssertionJTI("live", "conn-1", time.Now().Add(5*time.Minute)); err != nil {
		t.Fatalf("spend live: %v", err)
	}
	if err := m.ConsumeAssertionJTI("dead", "conn-1", time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("spend dead: %v", err)
	}
	if err := m.PruneAssertionJTIs(); err != nil {
		t.Fatalf("PruneAssertionJTIs: %v", err)
	}
	if err := m.ConsumeAssertionJTI("live", "conn-1", time.Now().Add(5*time.Minute)); !errors.Is(err, ErrReplayedAssertion) {
		t.Fatalf("live jti was pruned: got %v", err)
	}
	if err := m.ConsumeAssertionJTI("dead", "conn-1", time.Now().Add(5*time.Minute)); err != nil {
		t.Fatalf("expired jti was not reclaimed: %v", err)
	}
}

func TestLocalGraceStartsOnce(t *testing.T) {
	m := NewMemory()
	id, _, err := m.CreateConnector("alice", "laptop")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	checkLocalGraceStartsOnce(t, m, id)
}

// The first sighting outside the gate starts the clock; later ones must not restart it.
func checkLocalGraceStartsOnce(t *testing.T, s ConnectorStore, id string) {
	t.Helper()
	first := time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)
	got, err := s.StartLocalGrace(id, first)
	if err != nil || !got.Equal(first) {
		t.Fatalf("first StartLocalGrace = %v,%v; want %v", got, err, first)
	}
	got, err = s.StartLocalGrace(id, time.Now())
	if err != nil || !got.Equal(first) {
		t.Fatalf("second StartLocalGrace = %v,%v; want the first start %v", got, err, first)
	}
	c, err := s.GetConnectorByID(id)
	if err != nil || c.LocalGraceFrom == nil || !c.LocalGraceFrom.Equal(first) {
		t.Fatalf("stored LocalGraceFrom = %v (err %v), want %v", c.LocalGraceFrom, err, first)
	}
	if _, err := s.StartLocalGrace("nope", first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("StartLocalGrace on a missing row: err = %v, want ErrNotFound", err)
	}
}

// seedConnectorContract is what a self-hosted install's boot relies on, run against each store.
func seedConnectorContract(t *testing.T, s interface {
	ConnectorStore
	ConnectorSeeder
}) {
	t.Helper()
	id, owner, created, err := s.SeedConnector("alice", "in-cluster", "operator-token")
	if err != nil || !created || id == "" || owner != "alice" {
		t.Fatalf("first SeedConnector = %q, %v, %v; want a new row", id, created, err)
	}
	again, _, created, err := s.SeedConnector("alice", "in-cluster", "operator-token")
	if err != nil || created || again != id {
		t.Fatalf("second SeedConnector = %q, %v, %v; want %q untouched, as a restart finds it", again, created, err, id)
	}
	c, err := s.GetConnectorByTokenHash(HashToken("operator-token"))
	if err != nil || c.ID != id || c.Status != ConnectorStatusPending || c.EnrollmentTokenExpired(time.Now()) {
		t.Fatalf("lookup by the operator's token = %+v (err %v), want the pending row %q", c, err, id)
	}
	if err := s.BindEnrollment(id, bytes.Repeat([]byte{0x07}, 32), "cluster-1", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	// Enrolment clears the hash, so the name is what keeps a restart from writing a second row.
	after, _, created, err := s.SeedConnector("alice", "in-cluster", "operator-token")
	if err != nil || created || after != id {
		t.Fatalf("SeedConnector after enrolment = %q, %v, %v; want %q untouched", after, created, err, id)
	}
	// A boot naming another admin finds the install's connector and who owns it.
	other, owner, created, err := s.SeedConnector("bob", "in-cluster", "operator-token")
	if err != nil || created || other != id || owner != "alice" {
		t.Fatalf("SeedConnector for a new admin = %q, %q, %v, %v; want %q owned by alice", other, owner, created, err, id)
	}
}

func TestMemorySeedConnector(t *testing.T) {
	seedConnectorContract(t, NewMemory())
}
