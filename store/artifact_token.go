// A document on the artifact origin cannot read the app's session cookie, so it
// cannot present one: the artifact URL has to carry its own authority. This is that
// authority, stored as a SHA-256 like sessions and enrollment tokens, naming one
// object of one run for minutes. It is a row rather than a map because dispatcher.go
// leases per replica, and an in-memory capability breaks when the iframe's request
// lands on a replica that did not mint it.

package store

import (
	"time"
)

// ArtifactToken is what a presented capability turns out to name.
type ArtifactToken struct {
	// The artifact origin holds no session, so this is the only thing the redeeming side can scope its GetRun to.
	OwnerID string
	RunID   string
	// Bucket and key rather than the artifact's name: two nodes of one workflow can both output a "main-logs", and a capability that cannot tell them apart is a capability for the run.
	Bucket    string
	Key       string
	ExpiresAt time.Time
}

// ArtifactTokenStore is the capability record behind an artifact URL. Its own
// Its own seam rather than another RunStore method because nothing here is
// owner-scoped in the request sense: the holder is whoever the URL reached, and the
// row says which team, run and object it grants.
type ArtifactTokenStore interface {
	// MintArtifactToken records a capability naming exactly one object of one run and returns the only copy of the token in the clear; proving the caller may read that run is the caller's job, not this one's.
	MintArtifactToken(ownerID, runID, bucket, key string, expiresAt time.Time) (string, error)
	// ArtifactTokenByHash resolves a presented token to the one object it names, ErrNotFound for one nobody minted and for one that has run out, so a stale URL is indistinguishable from a guessed one.
	ArtifactTokenByHash(hash string, now time.Time) (ArtifactToken, error)
	// PruneArtifactTokens bounds the table by the TTL rather than by how many artifacts anyone has looked at.
	PruneArtifactTokens(now time.Time) error
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a 503.
var (
	_ ArtifactTokenStore = (*Memory)(nil)
	_ ArtifactTokenStore = (*Postgres)(nil)
)

// Short, because the URL leaks through history and logs; it still leaves a PDF time to fetch its later pages a quarter of an hour after the click.
const ArtifactTokenTTL = 15 * time.Minute

// --- Memory implementation ---

func (m *Memory) MintArtifactToken(ownerID, runID, bucket, key string, expiresAt time.Time) (string, error) {
	if err := m.requireOwner(ownerID); err != nil {
		return "", err
	}
	// Same shape and entropy as an enrollment token, and unpadded because it rides in a URL.
	token, err := newEnrollmentToken()
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.artifactTokens[HashToken(token)] = ArtifactToken{
		OwnerID:   ownerID,
		RunID:     runID,
		Bucket:    bucket,
		Key:       key,
		ExpiresAt: expiresAt,
	}
	return token, nil
}

func (m *Memory) ArtifactTokenByHash(hash string, now time.Time) (ArtifactToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.artifactTokens[hash]
	if !ok || !now.Before(t.ExpiresAt) {
		return ArtifactToken{}, ErrNotFound
	}
	return t, nil
}

func (m *Memory) PruneArtifactTokens(now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for hash, t := range m.artifactTokens {
		if !now.Before(t.ExpiresAt) {
			delete(m.artifactTokens, hash)
		}
	}
	return nil
}
