package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// countingUsageStore is the ledger without a database: it adds the deltas the way
// the ON CONFLICT branch does, so a test can weigh what came out of the recorder.
type countingUsageStore struct {
	mu     sync.Mutex
	rows   map[auth.APIUsageKey]int64
	writes int
	err    error
}

func newCountingUsageStore() *countingUsageStore {
	return &countingUsageStore{rows: map[auth.APIUsageKey]int64{}}
}

func (c *countingUsageStore) RecordAPIUsage(_ context.Context, deltas []auth.APIUsage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.writes++
	for _, d := range deltas {
		c.rows[d.APIUsageKey] += d.Requests
	}
	return nil
}

func (c *countingUsageStore) APIUsageSince(context.Context, string, time.Time) ([]auth.APIUsage, error) {
	return nil, nil
}

func (c *countingUsageStore) PruneAPIUsage(context.Context, time.Time) (int64, error) { return 0, nil }

func (c *countingUsageStore) total() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var n int64
	for _, v := range c.rows {
		n += v
	}
	return n
}

// TestAPIUsageRecorderKeepsEveryCount: writing a counter and reading it back cannot catch the real defect, a count that lands while the flusher is taking the map away. The implementation swaps the map under the lock; copying it, unlocking and clearing it afterwards makes this fail by thousands.
func TestAPIUsageRecorderKeepsEveryCount(t *testing.T) {
	const writers, perWriter = 16, 500

	r := NewAPIUsageRecorder(newCountingUsageStore())
	at := time.Date(2026, time.August, 6, 11, 30, 0, 0, time.UTC)

	var drained int64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			// Tight, so the drain overlaps the writers as hard as it can.
			deltas, _ := r.drain()
			for _, d := range deltas {
				drained += d.Requests
			}
		}
	}()

	var wg sync.WaitGroup
	wg.Add(writers)
	for i := 0; i < writers; i++ {
		go func(i int) {
			defer wg.Done()
			for j := 0; j < perWriter; j++ {
				// A handful of buckets, so writers collide on keys as well as on the map.
				r.Record("token-"+string(rune('a'+i%4)), "GET /api/v1/runs", auth.APIUsageOK, at)
			}
		}(i)
	}
	wg.Wait()
	close(stop)
	<-done

	last, _ := r.drain()
	for _, d := range last {
		drained += d.Requests
	}
	if want := int64(writers * perWriter); drained != want {
		t.Fatalf("drained %d of %d requests; %d were charged to a token and then lost between the map and the flush",
			drained, want, want-drained)
	}
}

// A flush that fails must not leave the counts behind to be sent again: these are deltas, so retrying a statement that actually committed inflates the number.
func TestAPIUsageFlushDropsWhatItCannotWrite(t *testing.T) {
	ledger := newCountingUsageStore()
	ledger.err = errors.New("connection reset")
	r := NewAPIUsageRecorder(ledger)
	at := time.Now()

	r.Record("token-a", "GET /api/v1/runs", auth.APIUsageOK, at)
	if err := r.Flush(context.Background()); err == nil {
		t.Fatal("Flush swallowed the store error")
	}

	ledger.err = nil
	if err := r.Flush(context.Background()); err != nil {
		t.Fatalf("second Flush: %v", err)
	}
	if got := ledger.total(); got != 0 {
		t.Fatalf("the failed flush left %d requests to be written twice", got)
	}
	if ledger.writes != 0 {
		t.Fatalf("the second flush sent %d statements with nothing pending", ledger.writes)
	}
}

// The bound is what stops a bug in the key turning the pending map into a leak.
// It has to bind on new keys only, or a busy token would stop being counted.
func TestAPIUsageRecorderBoundsItsPendingMap(t *testing.T) {
	r := NewAPIUsageRecorder(newCountingUsageStore())
	at := time.Date(2026, time.August, 6, 11, 0, 0, 0, time.UTC)

	for i := 0; i < apiUsagePendingMax+50; i++ {
		r.Record("token-"+strconv.Itoa(i), "GET /api/v1/runs", auth.APIUsageOK, at)
	}
	// A key already in the map is still counted once the bound has bitten.
	r.Record("token-0", "GET /api/v1/runs", auth.APIUsageOK, at)

	deltas, dropped := r.drain()
	if len(deltas) != apiUsagePendingMax {
		t.Fatalf("pending held %d keys, want it capped at %d", len(deltas), apiUsagePendingMax)
	}
	if dropped != 50 {
		t.Fatalf("dropped %d requests, want the 50 that arrived on new keys past the cap", dropped)
	}
	for _, d := range deltas {
		if d.TokenID == "token-0" && d.Requests != 2 {
			t.Fatalf("token-0 counted %d, want 2: a known key must survive the cap", d.Requests)
		}
	}
}

// Buckets are hourly and in UTC, so a request's zone cannot split one hour in two.
func TestAPIUsageBucketing(t *testing.T) {
	r := NewAPIUsageRecorder(newCountingUsageStore())
	utc := time.Date(2026, time.August, 6, 11, 59, 59, 0, time.UTC)
	elsewhere := utc.Add(-59 * time.Minute).In(time.FixedZone("UTC+5:30", 5*3600+1800))
	nextHour := utc.Add(time.Second)

	r.Record("token-a", "GET /api/v1/runs", auth.APIUsageOK, utc)
	r.Record("token-a", "GET /api/v1/runs", auth.APIUsageOK, elsewhere)
	r.Record("token-a", "GET /api/v1/runs", auth.APIUsageOK, nextHour)

	deltas, _ := r.drain()
	if len(deltas) != 2 {
		t.Fatalf("got %d buckets, want 2 (11:00 and 12:00)", len(deltas))
	}
	for _, d := range deltas {
		if !d.BucketStart.Equal(d.BucketStart.Truncate(time.Hour)) {
			t.Errorf("bucket %v is not on the hour", d.BucketStart)
		}
		want := int64(1)
		if d.BucketStart.Hour() == 11 {
			want = 2
		}
		if d.Requests != want {
			t.Errorf("bucket %v counted %d, want %d", d.BucketStart, d.Requests, want)
		}
	}
}

func TestAPIUsageOutcome(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusOK:                  auth.APIUsageOK,
		http.StatusCreated:             auth.APIUsageOK,
		http.StatusNoContent:           auth.APIUsageOK,
		http.StatusBadRequest:          auth.APIUsageClientError,
		http.StatusNotFound:            auth.APIUsageClientError,
		http.StatusConflict:            auth.APIUsageClientError,
		http.StatusUnauthorized:        auth.APIUsageDenied,
		http.StatusForbidden:           auth.APIUsageDenied,
		http.StatusTooManyRequests:     auth.APIUsageRateLimited,
		http.StatusInternalServerError: auth.APIUsageServerError,
		http.StatusBadGateway:          auth.APIUsageServerError,
	} {
		if got := apiUsageOutcome(status); got != want {
			t.Errorf("apiUsageOutcome(%d) = %q, want %q", status, got, want)
		}
	}
}
