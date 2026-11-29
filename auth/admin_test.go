package auth

import (
	"context"
	"testing"
	"time"
)

// TestAdminCountUsers verifies the user count across all teams.
func TestAdminCountUsers(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()
	mkUser(t, m, "a@example.com")
	mkUser(t, m, "b@example.com")

	n, err := m.CountUsers(ctx)
	if err != nil {
		t.Fatalf("CountUsers: %v", err)
	}
	if n != 2 {
		t.Errorf("CountUsers = %d, want 2", n)
	}
}

// TestAdminUserSignupsByDay verifies users are bucketed by UTC day, oldest first.
func TestAdminUserSignupsByDay(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()
	day1 := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 1, 11, 3, 0, 0, 0, time.UTC)

	// Two users on day1, one on day2 (inserted out of order).
	m.CreateUser(ctx, User{ID: "u1", Email: "u1@x.com", CreatedAt: day2})
	m.CreateUser(ctx, User{ID: "u2", Email: "u2@x.com", CreatedAt: day1})
	m.CreateUser(ctx, User{ID: "u3", Email: "u3@x.com", CreatedAt: day1.Add(6 * time.Hour)})

	series, err := m.UserSignupsByDay(ctx)
	if err != nil {
		t.Fatalf("UserSignupsByDay: %v", err)
	}
	if len(series) != 2 {
		t.Fatalf("series len = %d, want 2 (%+v)", len(series), series)
	}
	// Oldest first.
	if !series[0].Day.Equal(day1.Truncate(24*time.Hour)) || series[0].Count != 2 {
		t.Errorf("day1 bucket = %+v, want 2 on %v", series[0], day1.Truncate(24*time.Hour))
	}
	if series[1].Count != 1 {
		t.Errorf("day2 count = %d, want 1", series[1].Count)
	}
}

// TestAdminListTeamBriefs verifies briefs carry id/name/personal for every team.
func TestAdminListTeamBriefs(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()
	m.CreateTeam(ctx, Team{ID: "t1", Name: "alice@x.com", Personal: true})
	m.CreateTeam(ctx, Team{ID: "t2", Name: "Acme"})

	briefs, err := m.ListTeamBriefs(ctx)
	if err != nil {
		t.Fatalf("ListTeamBriefs: %v", err)
	}
	if len(briefs) != 2 {
		t.Fatalf("briefs len = %d, want 2", len(briefs))
	}
	byID := map[string]TeamBrief{}
	for _, b := range briefs {
		byID[b.ID] = b
	}
	if b := byID["t1"]; !b.Personal || b.Name != "alice@x.com" {
		t.Errorf("t1 brief = %+v", b)
	}
	if b := byID["t2"]; b.Personal {
		t.Errorf("t2 brief = %+v", b)
	}
}
