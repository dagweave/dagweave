package auth

import (
	"context"
	"testing"
	"time"
)

// apiRateContract is what both stores owe, run against each so the memory one
// cannot drift into being a nicer counter than the one production charges.
func apiRateContract(t *testing.T, s APIRateStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	const window = time.Minute
	keys := []string{"team:t", "user:u"}

	t.Run("an unspent key reads as an empty window", func(t *testing.T) {
		got, err := s.PeekAPIRate(ctx, []string{"team:never-seen"}, window, now)
		if err != nil {
			t.Fatalf("peek: %v", err)
		}
		c := got["team:never-seen"]
		if c.Requests != 0 {
			t.Fatalf("a key nobody has charged holds %d requests, want 0", c.Requests)
		}
		if c.WindowStart.IsZero() {
			t.Fatal("a key nobody has charged came back with a zero window start, so its reset header would be 1970")
		}
	})

	t.Run("charging counts every key and peeking counts none", func(t *testing.T) {
		for i := 1; i <= 3; i++ {
			got, err := s.ChargeAPIRate(ctx, keys, window, now)
			if err != nil {
				t.Fatalf("charge #%d: %v", i, err)
			}
			for _, k := range keys {
				if got[k].Requests != int64(i) {
					t.Fatalf("after %d charges %s holds %d, want %d", i, k, got[k].Requests, i)
				}
			}
		}
		for i := 0; i < 3; i++ {
			got, err := s.PeekAPIRate(ctx, keys, window, now)
			if err != nil {
				t.Fatalf("peek: %v", err)
			}
			if got["team:t"].Requests != 3 {
				t.Fatalf("peek #%d reports %d requests, want the 3 that were charged; peeking is spending", i+1, got["team:t"].Requests)
			}
		}
	})

	t.Run("a whole window later the count starts again", func(t *testing.T) {
		later := now.Add(window)
		got, err := s.ChargeAPIRate(ctx, keys, window, later)
		if err != nil {
			t.Fatalf("charge in the next window: %v", err)
		}
		if got["team:t"].Requests != 1 {
			t.Fatalf("the first charge of a new window holds %d, want 1", got["team:t"].Requests)
		}
		// To the second, which is all X-RateLimit-Reset carries; timestamptz keeps microseconds.
		if got := got["team:t"].WindowStart.Unix(); got != later.Unix() {
			t.Fatalf("the new window opened at unix %d, want %d", got, later.Unix())
		}
	})

	t.Run("a refused request still counts", func(t *testing.T) {
		key := []string{"user:over"}
		var last int64
		for i := 0; i < 5; i++ {
			got, err := s.ChargeAPIRate(ctx, key, window, now)
			if err != nil {
				t.Fatalf("charge: %v", err)
			}
			last = got["user:over"].Requests
		}
		if last != 5 {
			t.Fatalf("five charges left the count at %d, want 5; a count that stops climbing cannot say how far past a limit a caller is", last)
		}
	})
}

func TestMemoryAPIRateContract(t *testing.T) {
	apiRateContract(t, NewMemoryStore())
}
