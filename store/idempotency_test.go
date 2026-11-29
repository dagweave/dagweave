package store

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

func TestClaimIdempotentWriteIsWonOnceAndReplayedAfter(t *testing.T) {
	m := NewMemory()
	future := time.Now().Add(time.Hour)

	if _, won, err := m.ClaimIdempotentWrite("o1", "k", "hash", future); err != nil || !won {
		t.Fatalf("first claim = %v, %v; want won", won, err)
	}
	held, won, err := m.ClaimIdempotentWrite("o1", "k", "hash", future)
	if err != nil || won {
		t.Fatalf("second claim = %v, %v; want lost", won, err)
	}
	if held.Done {
		t.Fatal("the held record says done before any reply was stored")
	}

	if err := m.CompleteIdempotentWrite("o1", "k", 200, []byte(`{"runId":"r1"}`)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	held, won, err = m.ClaimIdempotentWrite("o1", "k", "hash", future)
	if err != nil || won {
		t.Fatalf("third claim = %v, %v; want lost", won, err)
	}
	if !held.Done || held.Status != 200 || string(held.Body) != `{"runId":"r1"}` {
		t.Fatalf("held = %+v, want the stored 200 reply", held)
	}
}

// Two teams choosing the same key are not each other's problem.
func TestIdempotentWritesAreOwnerScoped(t *testing.T) {
	m := NewMemory()
	future := time.Now().Add(time.Hour)
	if _, won, _ := m.ClaimIdempotentWrite("o1", "k", "hash", future); !won {
		t.Fatal("o1 lost an unclaimed key")
	}
	if _, won, _ := m.ClaimIdempotentWrite("o2", "k", "hash", future); !won {
		t.Fatal("o2 was blocked by o1's key")
	}
}

func TestReleasedAndExpiredKeysAreClaimableAgain(t *testing.T) {
	m := NewMemory()
	future := time.Now().Add(time.Hour)

	_, _, _ = m.ClaimIdempotentWrite("o1", "released", "hash", future)
	if err := m.ReleaseIdempotentWrite("o1", "released"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, won, _ := m.ClaimIdempotentWrite("o1", "released", "hash", future); !won {
		t.Fatal("a released key was still held")
	}

	_, _, _ = m.ClaimIdempotentWrite("o1", "stale", "hash", time.Now().Add(-time.Minute))
	if _, won, _ := m.ClaimIdempotentWrite("o1", "stale", "hash", future); !won {
		t.Fatal("an expired key was still held")
	}
}

func TestPruneIdempotentWritesDropsOnlyExpiredRecords(t *testing.T) {
	m := NewMemory()
	_, _, _ = m.ClaimIdempotentWrite("o1", "live", "hash", time.Now().Add(time.Hour))
	_, _, _ = m.ClaimIdempotentWrite("o1", "stale", "hash", time.Now().Add(-time.Minute))

	if err := m.PruneIdempotentWrites(); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if _, won, _ := m.ClaimIdempotentWrite("o1", "live", "hash", time.Now().Add(time.Hour)); won {
		t.Fatal("prune dropped a live record")
	}
	if err := m.CompleteIdempotentWrite("o1", "stale", 200, nil); err != ErrNotFound {
		t.Fatalf("completing a pruned key = %v, want ErrNotFound", err)
	}
}

// The cases below are written against the interface so Postgres can run them too; nothing here may hold for one backend and not the other.

// raceClaims fires racers claims at one key at once, reporting the winner count and what each loser was handed.
func raceClaims(t *testing.T, s IdempotencyStore, owner, key, hash string, expiresAt time.Time, racers int) (int, []IdempotentWrite) {
	t.Helper()
	held := make([]IdempotentWrite, racers)
	won := make([]bool, racers)
	errs := make([]error, racers)

	// The barrier makes the claims overlap: sequential claims never reach the conflict this settles.
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range racers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			held[i], won[i], errs[i] = s.ClaimIdempotentWrite(owner, key, hash, expiresAt)
		}(i)
	}
	close(start)
	wg.Wait()

	winners := 0
	var losers []IdempotentWrite
	for i := range racers {
		if errs[i] != nil {
			t.Fatalf("concurrent claim %d: %v", i, errs[i])
		}
		if won[i] {
			winners++
			continue
		}
		losers = append(losers, held[i])
	}
	return winners, losers
}

// Two replicas answering one retry at the same instant is why this store exists, and only one may dispatch.
func idempotencyContractConcurrentClaim(t *testing.T, s IdempotencyStore) {
	const racers = 8
	winners, losers := raceClaims(t, s, "o-race", "fresh", "digest", time.Now().Add(time.Hour), racers)
	if winners != 1 {
		t.Fatalf("%d of %d concurrent claims won the same key, so %d writes would dispatch", winners, racers, winners)
	}
	for i, held := range losers {
		// Hand a loser the wrong hash and its caller answers 409 instead of the reply it is owed.
		if held.RequestHash != "digest" {
			t.Errorf("loser %d saw request hash %q, want the winner's %q", i, held.RequestHash, "digest")
		}
		if held.Done {
			t.Errorf("loser %d was told the winner had already replied", i)
		}
	}
}

// The same race one step in: the key exists but has lapsed, so the WHERE on the ON CONFLICT picks the winner.
func idempotencyContractConcurrentReclaim(t *testing.T, s IdempotencyStore) {
	const racers = 8
	if _, won, err := s.ClaimIdempotentWrite("o-rerace", "spent", "old", time.Now().Add(-time.Minute)); err != nil || !won {
		t.Fatalf("seeding the lapsed key = %v, %v; want won", won, err)
	}
	winners, losers := raceClaims(t, s, "o-rerace", "spent", "reclaim", time.Now().Add(time.Hour), racers)
	if winners != 1 {
		t.Fatalf("%d of %d concurrent reclaims of one lapsed key won it, want exactly 1", winners, racers)
	}
	for i, held := range losers {
		if held.RequestHash != "reclaim" {
			t.Errorf("loser %d saw request hash %q, so it read a row the winner had not written yet", i, held.RequestHash)
		}
	}
}

// Both directions of the expiry clause, on margins wide enough to swamp the skew between a host and a container on it.
func idempotencyContractExpiry(t *testing.T, s IdempotencyStore) {
	past := time.Now().Add(-time.Minute)
	future := time.Now().Add(time.Hour)

	if _, won, err := s.ClaimIdempotentWrite("o-exp", "lapsed", "first", past); err != nil || !won {
		t.Fatalf("first claim of the lapsed key = %v, %v; want won", won, err)
	}
	if _, won, err := s.ClaimIdempotentWrite("o-exp", "lapsed", "second", future); err != nil || !won {
		t.Fatalf("reclaiming a key past its expiry = %v, %v; want won", won, err)
	}
	// It is live now, so the next caller has to lose it.
	if _, won, err := s.ClaimIdempotentWrite("o-exp", "lapsed", "third", future); err != nil || won {
		t.Fatalf("claiming the freshly reclaimed key = %v, %v; want lost", won, err)
	}

	if _, won, err := s.ClaimIdempotentWrite("o-exp", "live", "first", future); err != nil || !won {
		t.Fatalf("first claim of the live key = %v, %v; want won", won, err)
	}
	if _, won, err := s.ClaimIdempotentWrite("o-exp", "live", "second", future); err != nil || won {
		t.Fatalf("claiming a key inside its expiry = %v, %v; want lost", won, err)
	}
}

// A reclaim that leaves the old row's reply behind replays a previous run's body to a caller that never made it.
func idempotencyContractReclaimClearsTheOldReply(t *testing.T, s IdempotencyStore) {
	future := time.Now().Add(time.Hour)

	if _, won, err := s.ClaimIdempotentWrite("o-reset", "k", "old", time.Now().Add(-time.Minute)); err != nil || !won {
		t.Fatalf("first claim = %v, %v; want won", won, err)
	}
	if err := s.CompleteIdempotentWrite("o-reset", "k", 200, []byte(`{"runId":"old"}`)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if _, won, err := s.ClaimIdempotentWrite("o-reset", "k", "new", future); err != nil || !won {
		t.Fatalf("reclaiming a lapsed key that had answered = %v, %v; want won", won, err)
	}

	held, won, err := s.ClaimIdempotentWrite("o-reset", "k", "new", future)
	if err != nil || won {
		t.Fatalf("claiming behind the reclaim = %v, %v; want lost", won, err)
	}
	if held.Done || held.Status != 0 || len(held.Body) != 0 {
		t.Fatalf("the reclaim left the previous reply on the key: %+v", held)
	}
	if held.RequestHash != "new" {
		t.Fatalf("held request hash = %q, want the reclaiming caller's %q", held.RequestHash, "new")
	}
}

// Keys are the client's to choose, so two owners will eventually choose the same one.
func idempotencyContractOwnerScoped(t *testing.T, s IdempotencyStore) {
	future := time.Now().Add(time.Hour)

	if _, won, err := s.ClaimIdempotentWrite("tenant-a", "shared", "hash-a", future); err != nil || !won {
		t.Fatalf("tenant-a claim = %v, %v; want won", won, err)
	}
	if _, won, err := s.ClaimIdempotentWrite("tenant-b", "shared", "hash-b", future); err != nil || !won {
		t.Fatalf("tenant-b was blocked by tenant-a's key: %v, %v", won, err)
	}
	held, won, err := s.ClaimIdempotentWrite("tenant-a", "shared", "hash-a", future)
	if err != nil || won {
		t.Fatalf("tenant-a's second claim = %v, %v; want lost", won, err)
	}
	if held.RequestHash != "hash-a" {
		t.Fatalf("tenant-a was handed request hash %q, want its own hash-a", held.RequestHash)
	}

	// One owner replying must not answer the other's key.
	if err := s.CompleteIdempotentWrite("tenant-a", "shared", 200, []byte(`{"runId":"a"}`)); err != nil {
		t.Fatalf("complete tenant-a: %v", err)
	}
	heldB, _, err := s.ClaimIdempotentWrite("tenant-b", "shared", "hash-b", future)
	if err != nil {
		t.Fatalf("tenant-b claim after tenant-a replied: %v", err)
	}
	if heldB.Done {
		t.Fatal("tenant-b's key was answered by tenant-a's reply")
	}
}

// Losing is only useful if the loser gets the winner's answer back.
func idempotencyContractReplay(t *testing.T, s IdempotencyStore) {
	future := time.Now().Add(time.Hour)
	body := []byte(`{"runId":"r-42"}`)

	if _, won, err := s.ClaimIdempotentWrite("o-replay", "k", "digest", future); err != nil || !won {
		t.Fatalf("first claim = %v, %v; want won", won, err)
	}
	held, won, err := s.ClaimIdempotentWrite("o-replay", "k", "digest", future)
	if err != nil || won {
		t.Fatalf("second claim = %v, %v; want lost", won, err)
	}
	// Before the reply lands the retry is told to wait, not handed a blank answer.
	if held.Done {
		t.Fatal("the held record said done before any reply was stored")
	}

	if err := s.CompleteIdempotentWrite("o-replay", "k", 202, body); err != nil {
		t.Fatalf("complete: %v", err)
	}
	held, won, err = s.ClaimIdempotentWrite("o-replay", "k", "digest", future)
	if err != nil || won {
		t.Fatalf("claim after the reply = %v, %v; want lost", won, err)
	}
	if !held.Done || held.Status != 202 || !bytes.Equal(held.Body, body) {
		t.Fatalf("replay handed back %+v, want the stored 202 %s", held, body)
	}
	// ExpiresAt stays unasserted: Postgres rounds it to microseconds and Memory returns the caller's own time.Time.
	if held.OwnerID != "o-replay" || held.Key != "k" {
		t.Fatalf("replay identified the record as %q/%q, want o-replay/k", held.OwnerID, held.Key)
	}
}

var idempotencyContractCases = []struct {
	name string
	run  func(*testing.T, IdempotencyStore)
}{
	{"one winner among concurrent claims", idempotencyContractConcurrentClaim},
	{"one winner among concurrent reclaims", idempotencyContractConcurrentReclaim},
	{"lapsed keys reclaim and live ones hold", idempotencyContractExpiry},
	{"a reclaim clears the previous reply", idempotencyContractReclaimClearsTheOldReply},
	{"owners do not share a key", idempotencyContractOwnerScoped},
	{"the loser replays the stored reply", idempotencyContractReplay},
}

// Cases keep to their own owners and keys so they can share one store, which for Postgres means one container.
func runIdempotencyContract(t *testing.T, s IdempotencyStore) {
	t.Helper()
	for _, c := range idempotencyContractCases {
		t.Run(c.name, func(t *testing.T) { c.run(t, s) })
	}
}

func TestIdempotencyContractMemory(t *testing.T) {
	runIdempotencyContract(t, NewMemory())
}
