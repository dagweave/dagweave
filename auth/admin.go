package auth

import (
	"context"
	"sort"
	"time"
)

// DayCount is one UTC day's count in a signups-over-time series. Day is truncated
// to midnight UTC so the Memory and Postgres backends bucket identically.
type DayCount struct {
	Day   time.Time
	Count int
}

// TeamBrief is the minimal team row the superadmin rollup joins against per-owner
// workflow/run counts. It carries no secrets. Name is the team name ("Alice's team"
// for a personal one). Personal distinguishes a per-user personal team from a
// multi-user team in the dashboard.
type TeamBrief struct {
	ID       string
	Name     string
	Personal bool
}

// AdminStore is the cross-team aggregate read seam backing the superadmin stats
// dashboard. Unlike every other query in this package, these methods read across all
// teams and ignore owner scoping, so they are only called behind the api
// requireSuperadmin gate. Both MemoryStore and PostgresStore implement it; the api
// layer type-asserts the configured store to it. Returns are aggregates (counts and
// a bounded brief list), never sessions, password hashes, or tokens.
type AdminStore interface {
	// CountUsers returns the total number of registered users.
	CountUsers(ctx context.Context) (int, error)
	// UserSignupsByDay returns the count of users created per UTC day, oldest first.
	UserSignupsByDay(ctx context.Context) ([]DayCount, error)
	// ListTeamBriefs returns one brief per team (id, name, personal). The caller derives
	// total teams from it and caps its own top-N response. The store returns the full set
	// because the totals are over every team.
	ListTeamBriefs(ctx context.Context) ([]TeamBrief, error)
}

// --- Memory implementation ---

func (m *MemoryStore) CountUsers(_ context.Context) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.users), nil
}

func (m *MemoryStore) UserSignupsByDay(_ context.Context) ([]DayCount, error) {
	m.mu.RLock()
	byDay := map[time.Time]int{}
	for _, u := range m.users {
		day := u.CreatedAt.UTC().Truncate(24 * time.Hour)
		byDay[day]++
	}
	m.mu.RUnlock()
	out := make([]DayCount, 0, len(byDay))
	for d, n := range byDay {
		out = append(out, DayCount{Day: d, Count: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Before(out[j].Day) })
	return out, nil
}

func (m *MemoryStore) ListTeamBriefs(_ context.Context) ([]TeamBrief, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TeamBrief, 0, len(m.teams))
	for _, t := range m.teams {
		out = append(out, TeamBrief{
			ID: t.ID, Name: t.Name, Personal: t.Personal,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
