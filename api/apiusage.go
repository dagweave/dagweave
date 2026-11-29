// The write side of the per-token counters. requireAPIToken runs on every public
// API call, so it does not go near the database: it adds one to a map under a
// mutex, and a background loop folds the map into api_token_usage every few seconds.
// A hard kill loses at most one flush interval. These numbers draw a usage screen
// and are not exact. The same loop cuts the retention window, because the reapers
// in reaper.go only start when a run or connector store exists and this table has
// nothing to do with either.

package api

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// apiUsageFlushInterval is how long a count may sit in memory before it is durable.
const apiUsageFlushInterval = 10 * time.Second

// apiUsageSweepInterval is how often the retention cut runs, riding the flush loop.
const apiUsageSweepInterval = time.Hour

// apiUsageRetention is how far back the counters reach. Long enough to draw a
// month, short enough that this never becomes a second audit trail.
const apiUsageRetention = 31 * 24 * time.Hour

// apiUsagePendingMax bounds the unflushed map the way webhookLimiterMax bounds a limiter.
const apiUsagePendingMax = 4096

// APIUsageRecorder accumulates request counts in memory and flushes them as deltas.
type APIUsageRecorder struct {
	Store auth.APIUsageStore
	// Retention falls back to apiUsageRetention when zero; the sweep test is the only caller that sets it.
	Retention time.Duration

	mu      sync.Mutex
	pending map[auth.APIUsageKey]int64
	// dropped counts requests refused because pending was full, so a bound that
	// ever binds shows up in the log.
	dropped int64
}

func NewAPIUsageRecorder(store auth.APIUsageStore) *APIUsageRecorder {
	return &APIUsageRecorder{Store: store, pending: map[auth.APIUsageKey]int64{}}
}

// Record charges one request to its bucket. A nil recorder counts nothing, which
// is what an install with no usage ledger behind it gets.
func (r *APIUsageRecorder) Record(tokenID, endpoint, outcome string, at time.Time) {
	if r == nil || tokenID == "" {
		return
	}
	key := auth.APIUsageKey{
		TokenID:     tokenID,
		BucketStart: auth.APIUsageBucketStart(at),
		Endpoint:    endpoint,
		Outcome:     outcome,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[auth.APIUsageKey]int64{}
	}
	if _, known := r.pending[key]; !known && len(r.pending) >= apiUsagePendingMax {
		r.dropped++
		return
	}
	r.pending[key]++
}

// drain hands over everything pending in one step. Copying the map and clearing it
// afterwards would lose whatever landed in between, which is the whole defect
// TestAPIUsageRecorderKeepsEveryCount is pointed at.
func (r *APIUsageRecorder) drain() ([]auth.APIUsage, int64) {
	r.mu.Lock()
	pending, dropped := r.pending, r.dropped
	r.pending, r.dropped = map[auth.APIUsageKey]int64{}, 0
	r.mu.Unlock()

	out := make([]auth.APIUsage, 0, len(pending))
	for key, n := range pending {
		out = append(out, auth.APIUsage{APIUsageKey: key, Requests: n})
	}
	return out, dropped
}

// Flush writes the pending counts. A failed write drops them instead of putting
// them back: a statement that timed out may well have committed anyway, and these
// deltas add, so a retry that lands twice inflates a token's usage. Undercounting
// is the better error here.
func (r *APIUsageRecorder) Flush(ctx context.Context) error {
	deltas, dropped := r.drain()
	if dropped > 0 {
		log.Printf("api usage: dropped %d requests with the pending map full at %d keys", dropped, apiUsagePendingMax)
	}
	if len(deltas) == 0 {
		return nil
	}
	return r.Store.RecordAPIUsage(ctx, deltas)
}

// Run flushes on a tick until ctx is cancelled, sweeps expired buckets as it goes,
// and empties its hands on the way out.
func (r *APIUsageRecorder) Run(ctx context.Context) {
	ticker := time.NewTicker(apiUsageFlushInterval)
	defer ticker.Stop()
	var nextSweep time.Time
	for {
		select {
		case <-ctx.Done():
			if err := r.Flush(context.WithoutCancel(ctx)); err != nil {
				log.Printf("api usage: final flush: %v", err)
			}
			return
		case <-ticker.C:
			if err := r.Flush(ctx); err != nil {
				log.Printf("api usage: flush: %v", err)
			}
			if now := time.Now(); !now.Before(nextSweep) {
				nextSweep = now.Add(apiUsageSweepInterval)
				r.Sweep(ctx, now)
			}
		}
	}
}

// Sweep deletes buckets past the retention window.
func (r *APIUsageRecorder) Sweep(ctx context.Context, now time.Time) {
	retention := r.Retention
	if retention <= 0 {
		retention = apiUsageRetention
	}
	n, err := r.Store.PruneAPIUsage(ctx, now.Add(-retention))
	if err != nil {
		log.Printf("api usage: prune: %v", err)
		return
	}
	if n > 0 {
		log.Printf("api usage: pruned %d counter rows past retention", n)
	}
}

// apiUsageOutcome buckets a reply into the stored vocabulary. A 429 and a scope
// refusal get their own values rather than falling into a generic 4xx: those two
// are the reason anyone opens this screen when their script stops working.
func apiUsageOutcome(status int) string {
	switch {
	case status == http.StatusTooManyRequests:
		return auth.APIUsageRateLimited
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return auth.APIUsageDenied
	case status >= http.StatusInternalServerError:
		return auth.APIUsageServerError
	case status >= http.StatusBadRequest:
		return auth.APIUsageClientError
	default:
		return auth.APIUsageOK
	}
}

// statusWriter remembers the status of a reply it otherwise passes straight
// through. Unwrap keeps the writer's Flusher reachable: the log download flushes
// after every page, and without it the first page was the whole file.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(p)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// code is the status net/http will have sent, which for a handler that wrote nothing is 200.
func (s *statusWriter) code() int {
	if s.status == 0 {
		return http.StatusOK
	}
	return s.status
}
