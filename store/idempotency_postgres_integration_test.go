//go:build pg_integration

// The idempotent-claim contract against a real Postgres. Memory settles the same
// race with a mutex over a map, so it cannot vouch for the ON CONFLICT target
// existing, for the WHERE re-checking the row a concurrent claim just wrote, or
// for DO UPDATE clearing the previous reply. The cases live untagged in
// idempotency_test.go, so Memory runs them too and a case that is wrong about the
// contract fails in the default suite rather than only here. Needs docker:
//
//	go test -tags pg_integration ./store/ -run TestPostgresIdempotent -v
package store

import (
	"context"
	"testing"
	"time"
)

func TestPostgresIdempotentWriteContractIntegration(t *testing.T) {
	runIdempotencyContract(t, startPostgres(t))
}

// One pool can settle a race through connection reuse in ways two replicas will not, and two replicas is the deployed shape.
func TestPostgresIdempotentClaimAcrossReplicas(t *testing.T) {
	a := startPostgres(t)
	b, err := NewPostgres(context.Background(), a.databaseURL)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer b.Close()

	type outcome struct {
		held IdempotentWrite
		won  bool
		err  error
	}
	start := make(chan struct{})
	out := make(chan outcome, 2)
	for _, s := range []*Postgres{a, b} {
		go func(s *Postgres) {
			<-start
			held, won, err := s.ClaimIdempotentWrite("acme", "replica-race", "digest", time.Now().Add(time.Hour))
			out <- outcome{held, won, err}
		}(s)
	}
	close(start)

	winners := 0
	for range 2 {
		got := <-out
		if got.err != nil {
			t.Fatalf("claim: %v", got.err)
		}
		if got.won {
			winners++
			continue
		}
		if got.held.RequestHash != "digest" || got.held.Done {
			t.Fatalf("the losing replica was handed %+v, want the winner's unfinished claim", got.held)
		}
	}
	if winners != 1 {
		t.Fatalf("%d of 2 replicas won the same key, so the trigger would fire %d times", winners, winners)
	}
}
