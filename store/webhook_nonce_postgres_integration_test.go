//go:build pg_integration

// The spend-once contract against a real Postgres. Memory settles the race with a
// mutex over a map, so it cannot vouch for the ON CONFLICT target existing, for
// the WHERE re-reading the row a concurrent spend just wrote, or for two pools
// agreeing at all. The cases live untagged in webhook_nonce_test.go, so Memory
// runs them too. Needs docker:
//
//	go test -tags pg_integration ./store/ -run TestPostgresWebhookNonce -v
package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPostgresWebhookNonceContractIntegration(t *testing.T) {
	runWebhookNonceContract(t, startPostgres(t))
}

// One pool can settle a race through connection reuse in ways two containers will
// not, and two containers is the deployed shape.
func TestPostgresWebhookNonceSpendsOnceAcrossInstances(t *testing.T) {
	a := startPostgres(t)
	b, err := NewPostgres(context.Background(), a.databaseURL)
	if err != nil {
		t.Fatalf("open the second instance's store: %v", err)
	}
	defer b.Close()

	notAfter := time.Now().Add(5 * time.Minute)
	start := make(chan struct{})
	out := make(chan error, 2)
	for _, s := range []*Postgres{a, b} {
		go func(s *Postgres) {
			<-start
			out <- s.ConsumeWebhookNonce("trig-race\nsignature", notAfter)
		}(s)
	}
	close(start)

	accepted := 0
	for range 2 {
		switch err := <-out; {
		case err == nil:
			accepted++
		case errors.Is(err, ErrReplayedNonce):
		default:
			t.Fatalf("spend: %v", err)
		}
	}
	if accepted != 1 {
		t.Fatalf("two instances spending one nonce at the same instant accepted it %d times, want 1; "+
			"a delivery that both containers call fresh is the replay the row exists to stop", accepted)
	}
}
