package auth

import (
	"context"
	"testing"
	"time"
)

// usageContract is the behaviour both stores owe, run against Memory here and
// usageContract is the behaviour both stores owe, run against Memory here and
// against Postgres in apiusage_postgres_test.go.
func usageContract(t *testing.T, s APIUsageStore, mine, sibling, theirs string) {
	t.Helper()
	ctx := context.Background()
	hour := time.Date(2026, time.August, 6, 11, 0, 0, 0, time.UTC)
	older := hour.Add(-72 * time.Hour)

	deltas := []APIUsage{
		{APIUsageKey{mine, hour, "GET /api/v1/runs", APIUsageOK}, 4},
		{APIUsageKey{mine, hour, "GET /api/v1/runs", APIUsageRateLimited}, 1},
		{APIUsageKey{mine, hour.Add(time.Hour), "GET /api/v1/runs", APIUsageOK}, 2},
		{APIUsageKey{mine, older, "GET /api/v1/runs", APIUsageOK}, 9},
		{APIUsageKey{theirs, hour, "GET /api/v1/runs", APIUsageOK}, 7},
		{APIUsageKey{sibling, hour, "GET /api/v1/audit", APIUsageDenied}, 3},
	}
	if err := s.RecordAPIUsage(ctx, deltas); err != nil {
		t.Fatalf("RecordAPIUsage: %v", err)
	}
	// A second call adds rather than replaces, which is why a flush may never be repeated.
	if err := s.RecordAPIUsage(ctx, deltas[:1]); err != nil {
		t.Fatalf("RecordAPIUsage again: %v", err)
	}

	rows, err := s.APIUsageSince(ctx, "u-mine", older)
	if err != nil {
		t.Fatalf("APIUsageSince: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("got %d rows, want the 5 belonging to u-mine's two tokens: %+v", len(rows), rows)
	}
	if !rows[0].BucketStart.Equal(older) {
		t.Errorf("first row is %v, want the oldest bucket first", rows[0].BucketStart)
	}
	for _, r := range rows {
		if r.TokenID == theirs {
			t.Fatalf("another user's token turned up in %+v", r)
		}
		if r.BucketStart.Equal(hour) && r.Outcome == APIUsageOK && r.Requests != 8 {
			t.Errorf("the repeated delta stored %d, want 4+4=8", r.Requests)
		}
	}

	// The window is a floor on the bucket, not on the row.
	recent, err := s.APIUsageSince(ctx, "u-mine", hour)
	if err != nil {
		t.Fatalf("APIUsageSince (narrow): %v", err)
	}
	if len(recent) != 4 {
		t.Fatalf("got %d rows from %v onwards, want 4: %+v", len(recent), hour, recent)
	}

	n, err := s.PruneAPIUsage(ctx, hour)
	if err != nil {
		t.Fatalf("PruneAPIUsage: %v", err)
	}
	if n != 1 {
		t.Fatalf("pruned %d rows, want the 1 older bucket", n)
	}
	left, _ := s.APIUsageSince(ctx, "u-mine", older)
	if len(left) != 4 {
		t.Fatalf("%d rows survived the prune, want 4: %+v", len(left), left)
	}
}

func TestMemoryAPIUsageContract(t *testing.T) {
	m := NewMemoryStore()
	mine, _ := mintInto(t, m, APIToken{UserID: "u-mine"})
	sibling, _ := mintInto(t, m, APIToken{UserID: "u-mine"})
	theirs, _ := mintInto(t, m, APIToken{UserID: "u-theirs"})
	usageContract(t, m, mine, sibling, theirs)
}

// A revoked token still has to report what it spent, or revoking one would erase
// the evidence of whatever made somebody revoke it.
func TestAPIUsageOutlivesRevocation(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	id, _ := mintInto(t, m, APIToken{UserID: "u1"})
	hour := APIUsageBucketStart(time.Now())

	if err := m.RecordAPIUsage(ctx, []APIUsage{{APIUsageKey{id, hour, "GET /api/v1/runs", APIUsageOK}, 5}}); err != nil {
		t.Fatalf("RecordAPIUsage: %v", err)
	}
	if err := m.RevokeAPIToken(ctx, id, "u1", time.Now()); err != nil {
		t.Fatalf("RevokeAPIToken: %v", err)
	}
	rows, err := m.APIUsageSince(ctx, "u1", hour)
	if err != nil || len(rows) != 1 || rows[0].Requests != 5 {
		t.Fatalf("after revoking: %+v, %v; want the 5 requests still there", rows, err)
	}
}
