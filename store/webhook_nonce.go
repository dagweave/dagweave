// A signed webhook may be delivered once inside its timestamp window, and "once"
// has to mean once to dagweave rather than once to whichever container answered.
// The record is a row, spent on the primary key the way ConsumeAssertionJTI spends
// a connector's bearer jti, so a replay that lands on another instance still
// meets the spent nonce.

package store

import (
	"errors"
	"time"
)

// ErrReplayedNonce says some instance already spent this nonce and it has not
// aged out yet, which makes the request carrying it a replay.
var ErrReplayedNonce = errors.New("webhook nonce already spent")

// WebhookNonceStore is the spend-once record behind signed webhooks and the GitHub
// App receiver's delivery-id dedup. It is a seam of its own beside TriggerStore
// because every method there is owner-scoped and a nonce has no owner to scope to:
// a receiver authenticates a delivery, not a session. Both handlers upgrade their
// trigger store to this. Callers namespace their own keys, so the two cannot collide.
type WebhookNonceStore interface {
	// ConsumeWebhookNonce spends nonce until notAfter, returning ErrReplayedNonce
	// if any instance already spent it. Call it only once the signature verifies:
	// a nonce recorded before that is a row an attacker holding no key can write.
	ConsumeWebhookNonce(nonce string, notAfter time.Time) error
	// PruneWebhookNonces drops nonces past their notAfter, bounding the table by
	// the signing window rather than by traffic.
	PruneWebhookNonces() error
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a 503 in production.
var (
	_ WebhookNonceStore = (*Memory)(nil)
	_ WebhookNonceStore = (*Postgres)(nil)
)

// --- Memory implementation ---

func (m *Memory) ConsumeWebhookNonce(nonce string, notAfter time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Held past its notAfter is stale bookkeeping: that timestamp cannot pass the freshness check any more.
	if until, ok := m.webhookNonces[nonce]; ok && until.After(time.Now()) {
		return ErrReplayedNonce
	}
	m.webhookNonces[nonce] = notAfter
	return nil
}

func (m *Memory) PruneWebhookNonces() error {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for nonce, until := range m.webhookNonces {
		if !until.After(now) {
			delete(m.webhookNonces, nonce)
		}
	}
	return nil
}
