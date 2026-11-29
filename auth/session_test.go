package auth

import (
	"context"
	"testing"
	"time"
)

func TestSessionIssueVerifyRevoke(t *testing.T) {
	ctx := context.Background()
	s := NewSessions(NewMemoryStore(), time.Hour)

	token, err := s.Issue(ctx, "user-1")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if token == "" {
		t.Fatal("empty token")
	}

	uid, err := s.Verify(ctx, token)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if uid != "user-1" {
		t.Fatalf("got user %q, want user-1", uid)
	}

	if err := s.Revoke(ctx, token); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := s.Verify(ctx, token); err != ErrSessionNotFound {
		t.Fatalf("after revoke: want ErrSessionNotFound, got %v", err)
	}
}

func TestSessionVerifyUnknown(t *testing.T) {
	s := NewSessions(NewMemoryStore(), time.Hour)
	if _, err := s.Verify(context.Background(), "nope"); err != ErrSessionNotFound {
		t.Fatalf("want ErrSessionNotFound, got %v", err)
	}
}

func TestSessionExpiry(t *testing.T) {
	ctx := context.Background()
	base := time.Now()
	s := NewSessions(NewMemoryStore(), time.Hour)
	s.now = func() time.Time { return base }

	token, err := s.Issue(ctx, "user-1")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	// Advance past expiry.
	s.now = func() time.Time { return base.Add(2 * time.Hour) }
	if _, err := s.Verify(ctx, token); err != ErrSessionExpired {
		t.Fatalf("want ErrSessionExpired, got %v", err)
	}
}

// TestSessionIdleTimeout: a session unused past the idle window expires even
// while still inside its absolute cap.
func TestSessionIdleTimeout(t *testing.T) {
	ctx := context.Background()
	base := time.Now()
	s := NewSessions(NewMemoryStore(), 0) // 30-day absolute, 14-day idle
	s.now = func() time.Time { return base }

	token, err := s.Issue(ctx, "u")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	// 15 days of inactivity: within the 30-day cap but past the 14-day idle window.
	s.now = func() time.Time { return base.Add(15 * 24 * time.Hour) }
	if _, err := s.Verify(ctx, token); err != ErrSessionExpired {
		t.Fatalf("idle session: want ErrSessionExpired, got %v", err)
	}
}

// TestSessionIdleRefreshedByActivity: use within the idle window resets the idle
// clock, so a regularly-used session survives well past a single idle window
// (bounded only by the absolute cap).
func TestSessionIdleRefreshedByActivity(t *testing.T) {
	ctx := context.Background()
	base := time.Now()
	s := NewSessions(NewMemoryStore(), 0)
	s.now = func() time.Time { return base }

	token, err := s.Issue(ctx, "u")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	// Active at day 10 (within the idle window) refreshes last_seen_at.
	s.now = func() time.Time { return base.Add(10 * 24 * time.Hour) }
	if _, err := s.Verify(ctx, token); err != nil {
		t.Fatalf("day 10 verify: %v", err)
	}
	// Day 20: only 10 days since the day-10 activity, so still inside the idle
	// window and the absolute cap; the refreshed clock keeps it alive.
	s.now = func() time.Time { return base.Add(20 * 24 * time.Hour) }
	if _, err := s.Verify(ctx, token); err != nil {
		t.Fatalf("day 20 verify should stay alive via the refreshed idle clock: %v", err)
	}
}

// TestSessionTouchThrottled: the activity write is throttled: last_seen_at only
// advances once the recorded value is older than sessionTouchInterval.
func TestSessionTouchThrottled(t *testing.T) {
	ctx := context.Background()
	base := time.Now()
	st := NewMemoryStore()
	s := NewSessions(st, 0)
	s.now = func() time.Time { return base }

	token, err := s.Issue(ctx, "u")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	hash := hashToken(token)

	// Within the throttle window: no write.
	s.now = func() time.Time { return base.Add(30 * time.Minute) }
	if _, err := s.Verify(ctx, token); err != nil {
		t.Fatalf("verify: %v", err)
	}
	sess, _ := st.SessionByTokenHash(ctx, hash)
	if !sess.LastSeenAt.Equal(base) {
		t.Fatalf("last_seen_at advanced within the throttle window: got %v, want %v", sess.LastSeenAt, base)
	}

	// Past the throttle window: written.
	later := base.Add(2 * time.Hour)
	s.now = func() time.Time { return later }
	if _, err := s.Verify(ctx, token); err != nil {
		t.Fatalf("verify: %v", err)
	}
	sess, _ = st.SessionByTokenHash(ctx, hash)
	if !sess.LastSeenAt.Equal(later) {
		t.Fatalf("last_seen_at did not advance past the throttle window: got %v, want %v", sess.LastSeenAt, later)
	}
}

func TestSessionTokensUnique(t *testing.T) {
	ctx := context.Background()
	s := NewSessions(NewMemoryStore(), time.Hour)
	a, _ := s.Issue(ctx, "u")
	b, _ := s.Issue(ctx, "u")
	if a == b {
		t.Fatal("issued tokens must be unique")
	}
}
