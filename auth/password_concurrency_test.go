package auth

import (
	"testing"
	"time"
)

// TestArgon2ConcurrencyIsBounded: login and signup both reach argon2 before the
// caller has proven anything, and every derivation holds argonMemory for its
// duration. Unbounded, a burst of unauthenticated POSTs exhausts memory (at
// 64 MiB apiece, sixty-four in flight is four gigabytes). The bound has to be
// inside the derivation, because there are four ways in.
//
// The test occupies every slot, then asserts a derivation cannot start until one
// comes free.
func TestArgon2ConcurrencyIsBounded(t *testing.T) {
	sample, err := Hash("correct-horse-battery")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}

	for _, tc := range []struct {
		name string
		run  func()
	}{
		{"Hash", func() { _, _ = Hash("correct-horse-battery") }},
		{"Verify", func() { _, _ = Verify(sample, "correct-horse-battery") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := 0; i < HashConcurrency; i++ {
				hashSem <- struct{}{}
			}
			held := HashConcurrency
			defer func() {
				for i := 0; i < held; i++ {
					<-hashSem
				}
			}()

			done := make(chan struct{})
			go func() {
				tc.run()
				close(done)
			}()

			select {
			case <-done:
				t.Fatalf("%s derived a key with all %d slots taken: nothing caps how much argon2 memory an unauthenticated burst can pin", tc.name, HashConcurrency)
			case <-time.After(250 * time.Millisecond):
			}

			<-hashSem
			held--
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatalf("%s never finished after a slot came free", tc.name)
			}
		})
	}
}
