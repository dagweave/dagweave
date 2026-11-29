package store

import (
	"sync"
	"testing"
	"time"
)

// augustStart is the period the log-usage tests record against.
var augustStart = time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

// scrapedAt is when a reading was taken, n scrapes into the sampler's run. The
// store orders readings by this rather than by the order they arrive, so a test
// that means "the later reading" has to say which one it means.
func scrapedAt(n int) time.Time { return augustStart.Add(time.Duration(n) * time.Minute) }

// The first reading of a team's counter only sets the base. Loki's counter runs from the
// distributor's start, so treating that first number as this month's traffic would count every
// byte the team ever sent.
func TestRecordLogBytesFirstReadingIsOnlyABase(t *testing.T) {
	m := NewMemory()

	won, err := m.RecordLogBytes("team-a", augustStart, 900_000_000, scrapedAt(1))
	if err != nil {
		t.Fatalf("RecordLogBytes: %v", err)
	}
	if !won {
		t.Fatal("the caller that established the base should report having moved the row")
	}

	u, err := m.GetLogUsage("team-a", augustStart)
	if err != nil {
		t.Fatalf("GetLogUsage: %v", err)
	}
	if u.Bytes != 0 {
		t.Fatalf("Bytes = %d, want 0 from a first reading", u.Bytes)
	}
	if u.LastCounter != 900_000_000 {
		t.Fatalf("LastCounter = %d, want the reading kept as the base", u.LastCounter)
	}
}

// Growth between readings is what is counted for the team.
func TestRecordLogBytesAddsTheGrowthBetweenReadings(t *testing.T) {
	m := NewMemory()
	for i, observed := range []uint64{5_000, 9_000, 9_500} {
		if _, err := m.RecordLogBytes("team-a", augustStart, observed, scrapedAt(i+1)); err != nil {
			t.Fatalf("RecordLogBytes(%d): %v", observed, err)
		}
	}
	u, _ := m.GetLogUsage("team-a", augustStart)
	if u.Bytes != 4_500 {
		t.Fatalf("Bytes = %d, want 4500 (9500 - 5000)", u.Bytes)
	}
	if u.LastCounter != 9_500 {
		t.Fatalf("LastCounter = %d, want 9500", u.LastCounter)
	}
}

// A counter that goes down means the distributor restarted and began counting again, so the new
// reading is the delta whole. Subtracting instead would wrap the unsigned counter to an enormous
// number.
func TestRecordLogBytesTreatsADropAsARestart(t *testing.T) {
	m := NewMemory()
	m.RecordLogBytes("team-a", augustStart, 5_000, scrapedAt(1)) // base
	m.RecordLogBytes("team-a", augustStart, 9_000, scrapedAt(2)) // +4000
	m.RecordLogBytes("team-a", augustStart, 1_200, scrapedAt(3)) // restart: +1200

	u, _ := m.GetLogUsage("team-a", augustStart)
	if u.Bytes != 5_200 {
		t.Fatalf("Bytes = %d, want 5200 (4000 before the restart plus 1200 after)", u.Bytes)
	}
	if u.LastCounter != 1_200 {
		t.Fatalf("LastCounter = %d, want the post-restart 1200", u.LastCounter)
	}
}

// Two replicas sample the same Loki, so they read the same counter. Exactly one of them may move
// the number, or one byte is counted twice.
func TestRecordLogBytesTwoReplicasOneWins(t *testing.T) {
	m := NewMemory()
	m.RecordLogBytes("team-a", augustStart, 5_000, scrapedAt(1)) // both replicas start from this base

	var wins int32
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won, err := m.RecordLogBytes("team-a", augustStart, 12_000, scrapedAt(2))
			if err != nil {
				t.Errorf("RecordLogBytes: %v", err)
				return
			}
			if won {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if wins != 1 {
		t.Fatalf("want exactly one replica to move the row, got %d", wins)
	}
	u, _ := m.GetLogUsage("team-a", augustStart)
	if u.Bytes != 7_000 {
		t.Fatalf("Bytes = %d, want 7000 counted once", u.Bytes)
	}

	// A third replica arriving late with the same reading changes nothing either.
	won, _ := m.RecordLogBytes("team-a", augustStart, 12_000, scrapedAt(3))
	if won {
		t.Fatal("a repeat of the stored reading should not claim the row")
	}
	u, _ = m.GetLogUsage("team-a", augustStart)
	if u.Bytes != 7_000 {
		t.Fatalf("Bytes = %d after a repeat sample, want 7000", u.Bytes)
	}
}

// The case two replicas hit that one process never can. A busy team's counter moves between the
// two scrapes, so the readings differ, and whichever reaches the row second is not necessarily the
// one that was taken second. The earlier reading arrives lower than what is stored, which is also
// what a restart looks like, and crediting it as one adds Loki's whole lifetime counter to the
// total.
func TestRecordLogBytesDropsAReadingOvertakenInFlight(t *testing.T) {
	m := NewMemory()
	m.RecordLogBytes("team-a", augustStart, 5_000, scrapedAt(1)) // base

	// Replica B read 30000 and stored it. Replica A read 21000 earlier and lands last.
	m.RecordLogBytes("team-a", augustStart, 30_000, scrapedAt(3))
	won, err := m.RecordLogBytes("team-a", augustStart, 21_000, scrapedAt(2))
	if err != nil {
		t.Fatalf("RecordLogBytes: %v", err)
	}
	u, _ := m.GetLogUsage("team-a", augustStart)
	if u.Bytes != 25_000 {
		t.Fatalf("Bytes = %d, want 25000 (30000 - 5000); the overtaken reading was counted as a restart, which counts Loki's whole lifetime counter against the tenant", u.Bytes)
	}
	if u.LastCounter != 30_000 {
		t.Fatalf("LastCounter = %d, want 30000; the row rewound and the next scrape re-counts the gap", u.LastCounter)
	}
	if won {
		t.Fatal("the overtaken reading claimed the row; it holds nothing the row does not already have")
	}

	// And the next reading adds only what has arrived since 30000.
	m.RecordLogBytes("team-a", augustStart, 31_000, scrapedAt(4))
	if u, _ = m.GetLogUsage("team-a", augustStart); u.Bytes != 26_000 {
		t.Fatalf("Bytes = %d after the next reading, want 26000", u.Bytes)
	}
}

// Teams and periods are separate ledgers; September must not inherit August.
func TestRecordLogBytesKeepsTeamsAndPeriodsApart(t *testing.T) {
	m := NewMemory()
	september := time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)

	m.RecordLogBytes("team-a", augustStart, 1_000, scrapedAt(1))
	m.RecordLogBytes("team-a", augustStart, 3_000, scrapedAt(2))
	m.RecordLogBytes("team-b", augustStart, 1_000, scrapedAt(1))
	m.RecordLogBytes("team-a", september, 8_000, scrapedAt(1))

	if u, _ := m.GetLogUsage("team-a", augustStart); u.Bytes != 2_000 {
		t.Fatalf("team-a August = %d, want 2000", u.Bytes)
	}
	if u, _ := m.GetLogUsage("team-b", augustStart); u.Bytes != 0 {
		t.Fatalf("team-b August = %d, want 0 from a single base reading", u.Bytes)
	}
	if u, _ := m.GetLogUsage("team-a", september); u.Bytes != 0 {
		t.Fatalf("team-a September = %d, want 0; a new period re-bases", u.Bytes)
	}
}

// The same instant named in two zones is one row, so a server whose TZ changes does
// not split a month's usage in half.
func TestRecordLogBytesNormalisesThePeriodToUTC(t *testing.T) {
	m := NewMemory()
	east := time.FixedZone("UTC+2", 2*60*60)

	m.RecordLogBytes("team-a", augustStart, 1_000, scrapedAt(1))
	m.RecordLogBytes("team-a", augustStart.In(east), 4_000, scrapedAt(2))

	if u, _ := m.GetLogUsage("team-a", augustStart); u.Bytes != 3_000 {
		t.Fatalf("Bytes = %d, want 3000 on one row", u.Bytes)
	}
}

// A team nobody has metered reads back as zero, not as an error.
func TestGetLogUsageUnknownTeamIsZero(t *testing.T) {
	m := NewMemory()
	u, err := m.GetLogUsage("nobody", augustStart)
	if err != nil {
		t.Fatalf("GetLogUsage: %v", err)
	}
	if u != (LogUsage{}) {
		t.Fatalf("GetLogUsage = %+v, want the zero value", u)
	}
}

// Never metered and metered at zero read the same in Bytes, and they are not the same claim.
// UpdatedAt is the difference, and anything about to show a number to a user needs it.
func TestGetLogUsageSeparatesNeverMeteredFromZero(t *testing.T) {
	m := NewMemory()
	m.RecordLogBytes("team-a", augustStart, 5_000, scrapedAt(1)) // base only, so a real zero

	metered, _ := m.GetLogUsage("team-a", augustStart)
	if metered.Bytes != 0 {
		t.Fatalf("Bytes = %d, want 0 after a base reading", metered.Bytes)
	}
	if metered.UpdatedAt.IsZero() {
		t.Fatal("a stored row has no UpdatedAt, so nothing can tell it from a team we have never seen")
	}

	if unseen, _ := m.GetLogUsage("team-b", augustStart); !unseen.UpdatedAt.IsZero() {
		t.Fatal("a team with no row came back looking metered")
	}
}

// The base timestamp is where Bytes starts counting, so it is written once and
// left alone. A team that enrolled on the 15th has to keep saying the 15th.
func TestRecordLogBytesPinsWhenMeasuringBegan(t *testing.T) {
	m := NewMemory()
	m.RecordLogBytes("team-a", augustStart, 1_000, scrapedAt(1))

	base, _ := m.GetLogUsage("team-a", augustStart)
	if base.MeasuredFrom.IsZero() {
		t.Fatal("the base reading recorded no start, so the figure cannot be dated")
	}

	m.RecordLogBytes("team-a", augustStart, 6_000, scrapedAt(2))
	after, _ := m.GetLogUsage("team-a", augustStart)
	if !after.MeasuredFrom.Equal(base.MeasuredFrom) {
		t.Fatalf("MeasuredFrom moved from %v to %v; later samples must not redate the period",
			base.MeasuredFrom, after.MeasuredFrom)
	}

	// A new period re-bases, so it gets its own start.
	september := time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)
	m.RecordLogBytes("team-a", september, 6_000, scrapedAt(3))
	if next, _ := m.GetLogUsage("team-a", september); next.MeasuredFrom.Before(base.MeasuredFrom) {
		t.Fatalf("September dated %v, before August's %v", next.MeasuredFrom, base.MeasuredFrom)
	}
}

// The admin console asks for every team at once instead of once per team. A team with no row stays
// out of the map, so unmetered and zero stay apart here too.
func TestLogBytesByTeamCoversOnePeriod(t *testing.T) {
	m := NewMemory()
	september := time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)

	m.RecordLogBytes("team-a", augustStart, 1_000, scrapedAt(1))
	m.RecordLogBytes("team-a", augustStart, 9_000, scrapedAt(2))
	m.RecordLogBytes("team-b", augustStart, 500, scrapedAt(1)) // base only, so a real zero
	m.RecordLogBytes("team-c", september, 1_000, scrapedAt(1))
	m.RecordLogBytes("team-c", september, 4_000, scrapedAt(2))

	got, err := m.LogBytesByTeam(augustStart)
	if err != nil {
		t.Fatalf("LogBytesByTeam: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("LogBytesByTeam = %v, want only August's two teams", got)
	}
	if got["team-a"] != 8_000 {
		t.Errorf("team-a = %d, want 8000", got["team-a"])
	}
	if b, ok := got["team-b"]; !ok || b != 0 {
		t.Errorf("team-b = %d present=%v, want a present zero", b, ok)
	}
	if _, ok := got["team-c"]; ok {
		t.Error("September's team leaked into August's map")
	}
}

// The claim is what stops a team's month being reported twice when several API replicas each run
// the sampler. Only the first caller may have it, and a row that was never metered has nothing to
// claim.
func TestClaimLogUsageReportGoesToOneCaller(t *testing.T) {
	m := NewMemory()
	m.RecordLogBytes("team-a", augustStart, 1_000, scrapedAt(1))
	m.RecordLogBytes("team-a", augustStart, 9_000, scrapedAt(2))

	first, err := m.ClaimLogUsageReport("team-a", augustStart)
	if err != nil {
		t.Fatalf("ClaimLogUsageReport: %v", err)
	}
	if !first {
		t.Fatal("the first claim lost, so nobody would ever be told about this month")
	}
	for i := 0; i < 3; i++ {
		again, err := m.ClaimLogUsageReport("team-a", augustStart)
		if err != nil {
			t.Fatalf("ClaimLogUsageReport #%d: %v", i+2, err)
		}
		if again {
			t.Fatalf("claim #%d also won; staff hear once per replica", i+2)
		}
	}

	// A team with no row for the period has nothing to claim and no error either.
	if got, err := m.ClaimLogUsageReport("team-none", augustStart); err != nil || got {
		t.Fatalf("claim on an unmetered team = %v,%v; want false,nil", got, err)
	}
}

// What a team keeps is worked out from its own rows, newest first, from the
// period asked for on. Another team's rows and older periods stay out.
func TestLogUsageSinceIsOneTeamNewestFirst(t *testing.T) {
	m := NewMemory()
	july := time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)
	september := time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)

	m.RecordLogBytes("team-a", july, 1_000, scrapedAt(1))
	m.RecordLogBytes("team-a", augustStart, 1_000, scrapedAt(1))
	m.RecordLogBytes("team-a", augustStart, 9_000, scrapedAt(2))
	m.RecordLogBytes("team-a", september, 1_000, scrapedAt(3))
	m.RecordLogBytes("team-b", augustStart, 2_000, scrapedAt(1))

	got, err := m.LogUsageSince("team-a", augustStart)
	if err != nil {
		t.Fatalf("LogUsageSince: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d rows, want August's and September's: %+v", len(got), got)
	}
	if !got[0].PeriodStart.Equal(september) || !got[1].PeriodStart.Equal(augustStart) || got[1].Bytes != 8_000 {
		t.Errorf("rows = %+v, want September then August with 8000 bytes", got)
	}
}
