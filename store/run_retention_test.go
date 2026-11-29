package store

import (
	"context"
	"testing"
	"time"
)

// One table over both stores: which runs PruneAdoptedRuns takes and which it keeps.
func runPruneAdoptedRuns(t *testing.T, s interface {
	RunStore
	AdoptedRunPruner
}) {
	t.Helper()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }

	cases := []struct {
		name     string
		adopted  bool
		phase    string
		created  time.Duration
		finished *time.Time
		gone     bool
	}{
		{"succeeded past 7 days", true, "SUCCEEDED", 9 * day, ago(8 * day), true},
		{"succeeded inside 7 days", true, "SUCCEEDED", 6 * day, ago(6 * day), false},
		{"succeeded, created long ago, finished recently", true, "SUCCEEDED", 9 * day, ago(day), false},
		{"succeeded, no finish recorded, created past 7 days", true, "Succeeded", 8 * day, nil, true},
		{"failed inside 30 days", true, "FAILED", 20 * day, ago(20 * day), false},
		{"failed past 30 days", true, "FAILED", 31 * day, ago(31 * day), true},
		{"error past 30 days", true, "ERROR", 31 * day, ago(31 * day), true},
		{"running for 40 days", true, "RUNNING", 40 * day, nil, false},
		{"dispatched, succeeded past 7 days", false, "SUCCEEDED", 9 * day, ago(8 * day), false},
		{"dispatched, failed past 30 days", false, "FAILED", 31 * day, ago(31 * day), false},
	}
	ids := make([]string, len(cases))
	for i, c := range cases {
		id, err := s.CreateRun(Run{
			OwnerID:     "alice",
			ConnectorID: "conn-1",
			ArgoUID:     string(rune('a' + i)),
			Phase:       c.phase,
			Adopted:     c.adopted,
			CreatedAt:   now.Add(-c.created),
			FinishedAt:  c.finished,
		})
		if err != nil {
			t.Fatalf("CreateRun %q: %v", c.name, err)
		}
		ids[i] = id
	}

	want := 0
	for _, c := range cases {
		if c.gone {
			want++
		}
	}
	n, err := s.PruneAdoptedRuns(context.Background(), now.Add(-7*day), now.Add(-30*day))
	if err != nil {
		t.Fatalf("PruneAdoptedRuns: %v", err)
	}
	if n != int64(want) {
		t.Errorf("PruneAdoptedRuns deleted %d, want %d", n, want)
	}
	for i, c := range cases {
		_, err := s.GetRun(ids[i], "alice")
		if gone := err == ErrNotFound; gone != c.gone {
			t.Errorf("%s: gone = %v (err %v), want %v", c.name, gone, err, c.gone)
		}
	}
}

func TestMemoryPruneAdoptedRuns(t *testing.T) {
	runPruneAdoptedRuns(t, NewMemory())
}
