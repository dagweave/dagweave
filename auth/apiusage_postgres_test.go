//go:build pg_integration

// The counters against a real Postgres. Memory does the same additions in Go under
// a mutex, which tests the rules and not the statement: the delta lives inside one
// INSERT ... ON CONFLICT DO UPDATE, and a version of it that read the row first would
// pass every sequential test in this file while losing counts when two replicas
// flush the same bucket.
package auth

import (
	"context"
	"sync"
	"testing"
	"time"
)

// seedUser and seedToken put a real owner behind the counter rows, since the read
// path joins api_tokens to find whose they are.
func seedUser(t *testing.T, p *PostgresStore, userID, email string) {
	t.Helper()
	pw, _ := Hash("pw")
	if err := p.CreateUser(context.Background(), User{ID: userID, Email: email, PasswordHash: pw, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("CreateUser %s: %v", userID, err)
	}
}

func seedToken(t *testing.T, p *PostgresStore, userID string) string {
	t.Helper()
	_, hash, err := NewAPIToken()
	if err != nil {
		t.Fatalf("NewAPIToken: %v", err)
	}
	id, err := p.CreateAPIToken(context.Background(), APIToken{UserID: userID, TokenHash: hash, CreatedAt: time.Now()})
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	return id
}

func TestPostgresAPIUsageContractIntegration(t *testing.T) {
	p := startPostgres(t)
	seedUser(t, p, "u-mine", "mine@example.test")
	seedUser(t, p, "u-theirs", "theirs@example.test")
	mine, sibling, theirs := seedToken(t, p, "u-mine"), seedToken(t, p, "u-mine"), seedToken(t, p, "u-theirs")
	usageContract(t, p, mine, sibling, theirs)
}

// TestPostgresAPIUsageLosesNothingUnderConcurrencyIntegration checks that two
// flushes landing on the same bucket at once lose no counts, which is the normal
// case since every replica flushes its own map. Reading the row, adding in Go and
// writing it back drops requests while a write-then-read test stays green.
func TestPostgresAPIUsageLosesNothingUnderConcurrencyIntegration(t *testing.T) {
	const flushers, perFlusher = 8, 40

	p := startPostgres(t)
	seedUser(t, p, "u-racer", "racer@example.test")
	id := seedToken(t, p, "u-racer")
	hour := time.Date(2026, time.August, 6, 11, 0, 0, 0, time.UTC)
	// Two buckets, so a statement that somehow serialises on one row is not what passes this.
	keys := []APIUsageKey{
		{id, hour, "GET /api/v1/runs", APIUsageOK},
		{id, hour, "GET /api/v1/runs", APIUsageRateLimited},
	}

	var wg sync.WaitGroup
	errs := make(chan error, flushers*perFlusher)
	wg.Add(flushers)
	for i := 0; i < flushers; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < perFlusher; j++ {
				deltas := make([]APIUsage, 0, len(keys))
				for _, k := range keys {
					deltas = append(deltas, APIUsage{APIUsageKey: k, Requests: 1})
				}
				if err := p.RecordAPIUsage(context.Background(), deltas); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("RecordAPIUsage: %v", err)
	}

	rows, err := p.APIUsageSince(context.Background(), "u-racer", hour)
	if err != nil {
		t.Fatalf("APIUsageSince: %v", err)
	}
	if len(rows) != len(keys) {
		t.Fatalf("got %d rows, want %d: %+v", len(rows), len(keys), rows)
	}
	want := int64(flushers * perFlusher)
	for _, r := range rows {
		if r.Requests != want {
			t.Errorf("%s/%s counted %d of %d requests; %d were added to the row and then overwritten",
				r.Endpoint, r.Outcome, r.Requests, want, want-r.Requests)
		}
	}
}

// A batch is built from a map, so a key cannot repeat inside one. Postgres refuses
// to touch a row twice in one statement, which is why the recorder hands over a map
// rather than a list of requests.
func TestPostgresAPIUsageRefusesADuplicateKeyInOneBatchIntegration(t *testing.T) {
	p := startPostgres(t)
	seedUser(t, p, "u-dup", "dup@example.test")
	id := seedToken(t, p, "u-dup")
	key := APIUsageKey{id, time.Date(2026, time.August, 6, 11, 0, 0, 0, time.UTC), "GET /api/v1/runs", APIUsageOK}

	err := p.RecordAPIUsage(context.Background(), []APIUsage{
		{APIUsageKey: key, Requests: 1},
		{APIUsageKey: key, Requests: 1},
	})
	if err == nil {
		t.Fatal("a batch with the same key twice was accepted, so the map contract is not load-bearing after all")
	}
}
