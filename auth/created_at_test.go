package auth

import (
	"context"
	"testing"
	"time"
)

// Every caller builds a User without CreatedAt, and the Postgres insert names
// created_at explicitly, so a zero time must fall back to the column's DEFAULT now()
// instead of landing as year 1.
func TestACreatedUserIsDatedEvenWhenTheCallerDidNotDateIt(t *testing.T) {
	m := NewMemoryStore()
	before := time.Now().UTC().Add(-time.Second)

	// Exactly how api/auth.go's signup builds it: no CreatedAt.
	if err := m.CreateUser(context.Background(), User{ID: "u1", Email: "someone@example.test"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	got, err := m.UserByID(context.Background(), "u1")
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("CreatedAt is the zero time, so this user would land on 0001-01-01 in every count that groups by day")
	}
	if got.CreatedAt.Before(before) {
		t.Errorf("CreatedAt = %v, want a stamp from this test's run, not the past", got.CreatedAt)
	}
}

// A caller that does know when the user was made keeps its own answer: the
// backfill path and any import depend on it.
func TestACreatedAtTheCallerSuppliedIsLeftAlone(t *testing.T) {
	m := NewMemoryStore()
	want := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	if err := m.CreateUser(context.Background(), User{ID: "u2", Email: "dated@example.test", CreatedAt: want}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	got, err := m.UserByID(context.Background(), "u2")
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}
	if !got.CreatedAt.Equal(want) {
		t.Errorf("CreatedAt = %v, want %v unchanged", got.CreatedAt, want)
	}
}
