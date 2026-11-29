package store

import (
	"errors"
	"testing"
	"time"
)

// runWebhookNonceContract is what both backends owe. It lives untagged so Memory
// runs it in the default suite and a case that is wrong about the contract fails
// there rather than only under docker.
func runWebhookNonceContract(t *testing.T, s WebhookNonceStore) {
	t.Helper()
	live := time.Now().Add(5 * time.Minute)

	t.Run("a nonce spends exactly once", func(t *testing.T) {
		if err := s.ConsumeWebhookNonce("trig-a\ndeadbeef", live); err != nil {
			t.Fatalf("first spend: %v", err)
		}
		err := s.ConsumeWebhookNonce("trig-a\ndeadbeef", live)
		if !errors.Is(err, ErrReplayedNonce) {
			t.Fatalf("second spend of one nonce = %v, want ErrReplayedNonce; a nonce that spends "+
				"twice is not a replay guard", err)
		}
	})

	t.Run("a different nonce is untouched by a spent one", func(t *testing.T) {
		if err := s.ConsumeWebhookNonce("trig-b\ncafe01", live); err != nil {
			t.Fatalf("spend b: %v", err)
		}
		if err := s.ConsumeWebhookNonce("trig-b\ncafe02", live); err != nil {
			t.Fatalf("a second, distinct signature for the same trigger = %v, want it accepted; "+
				"spending one delivery must not refuse the next one", err)
		}
	})

	t.Run("a nonce past its notAfter is spendable again", func(t *testing.T) {
		stale := time.Now().Add(-time.Minute)
		if err := s.ConsumeWebhookNonce("trig-c\nstale", stale); err != nil {
			t.Fatalf("spend at a notAfter already gone by: %v", err)
		}
		if err := s.ConsumeWebhookNonce("trig-c\nstale", live); err != nil {
			t.Fatalf("re-spending a nonce whose window has closed = %v, want it accepted; the "+
				"timestamp check refuses that delivery upstream and the row is only bookkeeping", err)
		}
	})

	t.Run("prune keeps a nonce whose window is still open", func(t *testing.T) {
		if err := s.ConsumeWebhookNonce("trig-d\nlive", live); err != nil {
			t.Fatalf("spend d: %v", err)
		}
		if err := s.PruneWebhookNonces(); err != nil {
			t.Fatalf("prune: %v", err)
		}
		err := s.ConsumeWebhookNonce("trig-d\nlive", live)
		if !errors.Is(err, ErrReplayedNonce) {
			t.Fatalf("after a prune, a nonce still inside its window = %v, want ErrReplayedNonce; "+
				"a sweep that takes live rows hands the attacker a replay window per tick", err)
		}
	})
}

func TestMemoryWebhookNonceContract(t *testing.T) {
	runWebhookNonceContract(t, NewMemory())
}
