package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

type endedStore interface {
	Store
	EndedSessionStore
}

// runEndedSessions is shared by both stores.
func runEndedSessions(t *testing.T, st endedStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	for _, id := range []string{"u1", "u2"} {
		if err := st.CreateUser(ctx, User{ID: id, Email: id + "@acme.test"}); err != nil {
			t.Fatal(err)
		}
	}
	add := func(hash, user string, expires, seen time.Time) {
		t.Helper()
		if err := st.CreateSession(ctx, Session{TokenHash: hash, UserID: user, CreatedAt: seen, ExpiresAt: expires, LastSeenAt: seen}); err != nil {
			t.Fatal(err)
		}
	}
	add("live", "u1", now.Add(time.Hour), now)
	add("expired", "u1", now.Add(-time.Hour), now.Add(-2*time.Hour))
	add("idle", "u1", now.Add(time.Hour), now.Add(-DefaultIdleTTL-time.Hour))
	add("loggedout", "u1", now.Add(time.Hour), now)
	add("other", "u2", now.Add(time.Hour), now)
	if err := st.DeleteSession(ctx, "loggedout"); err != nil {
		t.Fatal(err)
	}

	why := SSOEnding{Provider: ProviderOIDC, Organisation: true}
	if err := st.EndSessionsForSSO(ctx, "u1", why); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{"live", "expired", "idle", "loggedout"} {
		if _, err := st.SessionByTokenHash(ctx, hash); !errors.Is(err, ErrSessionNotFound) {
			t.Errorf("session %s survived: %v", hash, err)
		}
	}
	if _, err := st.SessionByTokenHash(ctx, "other"); err != nil {
		t.Errorf("another user's session: %v", err)
	}
	got, err := st.SSOEndedSession(ctx, "live")
	if err != nil || got != why {
		t.Errorf("the live session: %+v %v, want %+v", got, err, why)
	}
	for _, hash := range []string{"expired", "idle", "loggedout", "other", "unknown"} {
		if _, err := st.SSOEndedSession(ctx, hash); !errors.Is(err, ErrSessionNotFound) {
			t.Errorf("%s is recorded as ended by sign-on: %v", hash, err)
		}
	}
}

func TestMemoryEndedSessions(t *testing.T) { runEndedSessions(t, NewMemoryStore()) }

// A row older than any cookie can be is dropped, so the table doesn't grow for ever.
func TestMemoryEndedSessionsArePruned(t *testing.T) {
	st := NewMemoryStore()
	ctx := context.Background()
	st.ended = map[string]endedSession{"old": {at: time.Now().Add(-DefaultSessionTTL - time.Hour)}}
	if err := st.EndSessionsForSSO(ctx, "nobody", SSOEnding{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.ended["old"]; ok {
		t.Fatal("the old row is still there")
	}
}
