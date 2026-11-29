package store

import (
	"time"
)

// IdempotentWriteTTL is how long a spent key keeps replaying its reply. A client
// that retries a lost response does so within seconds; a day is generous enough
// that a queued retry still lands, and short enough that the record does not
// outlive anyone's memory of the request.
const IdempotentWriteTTL = 24 * time.Hour

// IdempotentWrite is one API write claimed under an idempotency key, and the
// reply it produced. RequestHash fingerprints the request that claimed the key,
// so the same key carrying a different request is caught rather than answered
// with someone else's run. Done is false between the claim and the reply, which
// is how a concurrent retry is told the first attempt is still in flight.
type IdempotentWrite struct {
	OwnerID     string
	Key         string
	RequestHash string
	Status      int
	Body        []byte
	Done        bool
	ExpiresAt   time.Time
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ IdempotencyStore = (*Memory)(nil)
	_ IdempotencyStore = (*Postgres)(nil)
)

// IdempotencyStore records what an owner's API write replied, so a client that
// retries a request whose response it never saw gets that same reply back
// instead of starting a second run. Keys are owner-scoped: two teams choosing
// the same key never collide.
type IdempotencyStore interface {
	// ClaimIdempotentWrite reserves key for ownerID and reports true when this
	// caller won it. On false it returns the record already held, whose Done says
	// whether the first attempt has replied yet.
	ClaimIdempotentWrite(ownerID, key, requestHash string, expiresAt time.Time) (IdempotentWrite, bool, error)
	// CompleteIdempotentWrite stores the reply the claimed write produced.
	CompleteIdempotentWrite(ownerID, key string, status int, body []byte) error
	// ReleaseIdempotentWrite drops a claim that produced nothing worth replaying, freeing the key for a real retry.
	ReleaseIdempotentWrite(ownerID, key string) error
	// PruneIdempotentWrites drops records past their expiry, bounding the table by TTL rather than by traffic.
	PruneIdempotentWrites() error
}

// idempotencyKey scopes a client-chosen key to the owner that chose it.
type idempotencyKey struct {
	ownerID string
	key     string
}

// --- Memory implementation ---

func (m *Memory) ClaimIdempotentWrite(ownerID, key, requestHash string, expiresAt time.Time) (IdempotentWrite, bool, error) {
	if err := m.requireOwner(ownerID); err != nil {
		return IdempotentWrite{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := idempotencyKey{ownerID: ownerID, key: key}
	// A record held past its expiry is stale bookkeeping, not a live claim.
	if held, ok := m.idempotentWrites[k]; ok && held.ExpiresAt.After(time.Now()) {
		return held, false, nil
	}
	rec := IdempotentWrite{OwnerID: ownerID, Key: key, RequestHash: requestHash, ExpiresAt: expiresAt}
	m.idempotentWrites[k] = rec
	return rec, true, nil
}

func (m *Memory) CompleteIdempotentWrite(ownerID, key string, status int, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := idempotencyKey{ownerID: ownerID, key: key}
	rec, ok := m.idempotentWrites[k]
	if !ok {
		return ErrNotFound
	}
	rec.Status = status
	rec.Body = body
	rec.Done = true
	m.idempotentWrites[k] = rec
	return nil
}

func (m *Memory) ReleaseIdempotentWrite(ownerID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.idempotentWrites, idempotencyKey{ownerID: ownerID, key: key})
	return nil
}

func (m *Memory) PruneIdempotentWrites() error {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, rec := range m.idempotentWrites {
		if !rec.ExpiresAt.After(now) {
			delete(m.idempotentWrites, k)
		}
	}
	return nil
}
