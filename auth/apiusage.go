// Per-token API request counters, the half of token usage that outlives the
// process. last_used_at says whether a token was used at all and the limiter says
// how much budget is left this minute; neither says what one token did yesterday.
// The grain is a row per token per hour per endpoint per outcome. Every write is a
// delta added to whatever is already stored, never a value assigned, so two replicas
// can flush the same bucket and get the sum. That means a flush must never be
// repeated: whoever holds the pending counts hands them over exactly once.

package auth

import (
	"context"
	"sort"
	"time"
)

// APIUsageBucketWindow is the grain a counter row is kept at. Hours roll up into
// days and months; days do not split back into hours.
const APIUsageBucketWindow = time.Hour

// The outcome vocabulary. It is a primary-key column and a legend on a screen, so
// it is closed: five values, and a status code that fits none of them is ok.
const (
	APIUsageOK          = "ok"
	APIUsageDenied      = "denied"
	APIUsageRateLimited = "rate_limited"
	APIUsageClientError = "client_error"
	APIUsageServerError = "server_error"
)

// APIUsageKey identifies one counter row.
type APIUsageKey struct {
	TokenID string
	// BucketStart is the hour the request landed in, UTC.
	BucketStart time.Time
	// Endpoint is the route pattern and never the path: "GET /api/v1/runs/{id}".
	// A path would put a run id in a primary key and the table would grow per run.
	Endpoint string
	Outcome  string
}

// APIUsage is one counter row, or the delta to fold into one.
type APIUsage struct {
	APIUsageKey
	Requests int64
}

// APIUsageBucketStart truncates t to the hour its counter is keyed on.
func APIUsageBucketStart(t time.Time) time.Time {
	return t.UTC().Truncate(APIUsageBucketWindow)
}

// APIUsageStore persists the counters, a seam of its own beside APITokenStore so
// the flusher gets the three methods it needs and no way to mint or revoke.
type APIUsageStore interface {
	// RecordAPIUsage adds each delta to its row, creating it first if it is new.
	// One key may appear once per call: Postgres refuses to touch a row twice in
	// one statement, and a batch built from a map cannot.
	RecordAPIUsage(ctx context.Context, deltas []APIUsage) error
	// APIUsageSince returns every counter row for userID's tokens from since
	// onwards, oldest bucket first. Revoked tokens still report what they spent.
	APIUsageSince(ctx context.Context, userID string, since time.Time) ([]APIUsage, error)
	// PruneAPIUsage drops buckets that began before cutoff and says how many went.
	PruneAPIUsage(ctx context.Context, cutoff time.Time) (int64, error)
}

// --- Memory implementation ---

func (m *MemoryStore) RecordAPIUsage(_ context.Context, deltas []APIUsage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.apiUsage == nil {
		m.apiUsage = map[APIUsageKey]int64{}
	}
	for _, d := range deltas {
		key := d.APIUsageKey
		key.BucketStart = key.BucketStart.UTC()
		m.apiUsage[key] += d.Requests
	}
	return nil
}

func (m *MemoryStore) APIUsageSince(_ context.Context, userID string, since time.Time) ([]APIUsage, error) {
	since = since.UTC()
	m.mu.RLock()
	defer m.mu.RUnlock()
	mine := map[string]bool{}
	for _, t := range m.apiTokens {
		if t.UserID == userID {
			mine[t.ID] = true
		}
	}
	out := []APIUsage{}
	for key, n := range m.apiUsage {
		if mine[key.TokenID] && !key.BucketStart.Before(since) {
			out = append(out, APIUsage{APIUsageKey: key, Requests: n})
		}
	}
	sort.Slice(out, func(i, j int) bool { return lessAPIUsage(out[i].APIUsageKey, out[j].APIUsageKey) })
	return out, nil
}

func (m *MemoryStore) PruneAPIUsage(_ context.Context, cutoff time.Time) (int64, error) {
	cutoff = cutoff.UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for key := range m.apiUsage {
		if key.BucketStart.Before(cutoff) {
			delete(m.apiUsage, key)
			n++
		}
	}
	return n, nil
}

// lessAPIUsage orders rows the way Postgres is asked to: oldest bucket first, then
// by the rest of the key, so the two implementations return one order.
func lessAPIUsage(a, b APIUsageKey) bool {
	switch {
	case !a.BucketStart.Equal(b.BucketStart):
		return a.BucketStart.Before(b.BucketStart)
	case a.TokenID != b.TokenID:
		return a.TokenID < b.TokenID
	case a.Endpoint != b.Endpoint:
		return a.Endpoint < b.Endpoint
	default:
		return a.Outcome < b.Outcome
	}
}
