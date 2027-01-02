package auth

import (
	"context"
	"time"
)

// SSOEnding is what the sign-in page needs to say why a session ended: the provider now required, and whether an organisation or a team requires it.
type SSOEnding struct {
	Provider     string
	Organisation bool
}

// EndedSessionStore ends sessions for a sign-on requirement and remembers which cookies it ended.
type EndedSessionStore interface {
	// EndSessionsForSSO ends every session of userID and records those that were still live. A failed record does not fail the call.
	EndSessionsForSSO(ctx context.Context, userID string, why SSOEnding) error
	// SSOEndedSession is ErrSessionNotFound for a cookie whose session a requirement did not end.
	SSOEndedSession(ctx context.Context, tokenHash string) (SSOEnding, error)
}

// live is a session that would still have been accepted at now.
func (s Session) live(now time.Time) bool {
	return now.Before(s.ExpiresAt) && now.Sub(s.LastSeenAt) < DefaultIdleTTL
}

type endedSession struct {
	why SSOEnding
	at  time.Time
}

func (m *MemoryStore) EndSessionsForSSO(_ context.Context, userID string, why SSOEnding) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if m.ended == nil {
		m.ended = map[string]endedSession{}
	}
	// No cookie outlives DefaultSessionTTL, so an older row can never be asked for.
	for h, e := range m.ended {
		if now.Sub(e.at) > DefaultSessionTTL {
			delete(m.ended, h)
		}
	}
	for h, s := range m.sessions {
		if s.UserID != userID {
			continue
		}
		if s.live(now) {
			m.ended[h] = endedSession{why: why, at: now}
		}
		delete(m.sessions, h)
	}
	return nil
}

func (m *MemoryStore) SSOEndedSession(_ context.Context, tokenHash string) (SSOEnding, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.ended[tokenHash]
	if !ok {
		return SSOEnding{}, ErrSessionNotFound
	}
	return e.why, nil
}
