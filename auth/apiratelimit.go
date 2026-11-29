// The /api/v1 budget's counter, the one limiter in the app that has to outlive a
// single process. Every other one is a map behind a mutex and stays that way: a
// per-process bucket only loosens a defence by the replica count, but this one is a
// quota, and per-process copies would give each replica its own. The grain is a
// fixed window per key, and a charge is one statement: read-then-write would let two
// instances read the same count and both store the same total.

package auth

import (
	"context"
	"time"
)

// APIRateCount is one key's usage inside its current fixed window.
type APIRateCount struct {
	WindowStart time.Time
	// Requests counts refused requests as well as served ones, so it may pass the
	// caller's limit. Nothing reads it except to subtract it from that limit and
	// clamp at zero, and both stores answer the same way, so the extra costs nothing.
	Requests int64
}

// APIRateStore is the shared fixed-window counter behind the public-API budget.
// It is a seam of its own beside APIUsageStore: that one is a ledger a screen
// draws and may lose a flush, this one decides a request and may not.
type APIRateStore interface {
	// ChargeAPIRate adds one to every key and reports what each now holds. A key
	// whose window opened window or longer before now starts a fresh one at now.
	// Keys must be distinct: Postgres refuses to touch a row twice in one statement.
	ChargeAPIRate(ctx context.Context, keys []string, window time.Duration, now time.Time) (map[string]APIRateCount, error)
	// PeekAPIRate reads the same counts without spending any of them, so the usage
	// screen is not itself one of the requests it is reporting on.
	PeekAPIRate(ctx context.Context, keys []string, window time.Duration, now time.Time) (map[string]APIRateCount, error)
}

// --- Memory implementation ---

func (m *MemoryStore) ChargeAPIRate(_ context.Context, keys []string, window time.Duration, now time.Time) (map[string]APIRateCount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.apiRates == nil {
		m.apiRates = map[string]APIRateCount{}
	}
	out := make(map[string]APIRateCount, len(keys))
	for _, k := range keys {
		c, ok := m.apiRates[k]
		if !ok || now.Sub(c.WindowStart) >= window {
			c = APIRateCount{WindowStart: now}
		}
		c.Requests++
		m.apiRates[k] = c
		out[k] = c
	}
	return out, nil
}

func (m *MemoryStore) PeekAPIRate(_ context.Context, keys []string, window time.Duration, now time.Time) (map[string]APIRateCount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]APIRateCount, len(keys))
	for _, k := range keys {
		c, ok := m.apiRates[k]
		if !ok || now.Sub(c.WindowStart) >= window {
			c = APIRateCount{WindowStart: now}
		}
		out[k] = c
	}
	return out, nil
}
