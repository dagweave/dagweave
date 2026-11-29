//go:build pg_integration

// Real-Postgres round-trip for the log-usage ledger. Memory does the same sums in Go
// under a mutex, which tests the rules but not the statement that actually runs: the
// delta, the restart branch and the repeat check all sit inside one INSERT ... ON
// CONFLICT DO UPDATE, where a wrong CASE or a dropped WHERE bills someone twice.
//
// Gated behind the pg_integration build tag (needs docker), excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresLogUsage -v
//
// It reuses startPostgres from postgres_integration_test.go (same package).
package store

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestPostgresLogUsageIntegration(t *testing.T) {
	p := startPostgres(t)
	period := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

	// A first reading only sets the base: Loki's counter predates the month.
	if _, err := p.RecordLogBytes("team-a", period, 5_000, scrapedAt(1)); err != nil {
		t.Fatalf("RecordLogBytes (base): %v", err)
	}
	u, err := p.GetLogUsage("team-a", period)
	if err != nil {
		t.Fatalf("GetLogUsage: %v", err)
	}
	if u.Bytes != 0 || u.LastCounter != 5_000 {
		t.Fatalf("after the base reading: Bytes=%d LastCounter=%d, want 0 and 5000", u.Bytes, u.LastCounter)
	}

	// Growth between readings is the billable number.
	if _, err := p.RecordLogBytes("team-a", period, 9_000, scrapedAt(2)); err != nil {
		t.Fatalf("RecordLogBytes (growth): %v", err)
	}
	if u, _ = p.GetLogUsage("team-a", period); u.Bytes != 4_000 {
		t.Fatalf("Bytes = %d, want 4000", u.Bytes)
	}

	// A drop is a distributor restart, not eighteen exabytes of logs.
	if _, err := p.RecordLogBytes("team-a", period, 1_200, scrapedAt(3)); err != nil {
		t.Fatalf("RecordLogBytes (restart): %v", err)
	}
	if u, _ = p.GetLogUsage("team-a", period); u.Bytes != 5_200 {
		t.Fatalf("Bytes = %d after a restart, want 5200", u.Bytes)
	}

	// Re-reading the stored counter must not claim the row or move the number.
	won, err := p.RecordLogBytes("team-a", period, 1_200, scrapedAt(4))
	if err != nil {
		t.Fatalf("RecordLogBytes (repeat): %v", err)
	}
	if won {
		t.Fatal("a repeat of the stored reading claimed the row")
	}
	if u, _ = p.GetLogUsage("team-a", period); u.Bytes != 5_200 {
		t.Fatalf("Bytes = %d after a repeat sample, want 5200", u.Bytes)
	}

	// Replicas really race here, which is why the read and the swap are one statement.
	var wins int32
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won, err := p.RecordLogBytes("team-a", period, 8_200, scrapedAt(5))
			if err != nil {
				t.Errorf("RecordLogBytes (race): %v", err)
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
	if u, _ = p.GetLogUsage("team-a", period); u.Bytes != 12_200 {
		t.Fatalf("Bytes = %d, want 12200 with the 7000 of growth counted once", u.Bytes)
	}

	// One team's ledger is not another's, and an unmetered team reads back as zero.
	if _, err := p.RecordLogBytes("team-b", period, 400_000, scrapedAt(1)); err != nil {
		t.Fatalf("RecordLogBytes (team-b): %v", err)
	}
	if u, _ = p.GetLogUsage("team-a", period); u.Bytes != 12_200 {
		t.Fatalf("team-a Bytes = %d after metering team-b, want 12200", u.Bytes)
	}
	if u, _ = p.GetLogUsage("team-c", period); u != (LogUsage{}) {
		t.Fatalf("GetLogUsage(team-c) = %+v, want the zero value", u)
	}

	// TIMESTAMPTZ compares instants, so another zone is the same row, not a second bill.
	east := period.In(time.FixedZone("UTC+2", 2*60*60))
	if _, err := p.RecordLogBytes("team-a", east, 13_200, scrapedAt(6)); err != nil {
		t.Fatalf("RecordLogBytes (other zone): %v", err)
	}
	if u, _ = p.GetLogUsage("team-a", period); u.Bytes != 17_200 {
		t.Fatalf("Bytes = %d, want 17200 on the one row", u.Bytes)
	}
}

// Two instances scrape one Loki and write this row independently, so a reading can
// reach it after a later one. In the counter alone that is indistinguishable from a
// distributor restart, and the CASE would credit the whole lifetime counter. The
// WHERE on counter_read_at is what tells them apart, and only the real statement
// runs it: the memory store reaches the same answer under a mutex.
//
// The null case at the end is a row written before the column existed, which has no
// read time to be ordered against and must not be stranded by the new clause.
func TestPostgresLogUsageOvertakenReadingIntegration(t *testing.T) {
	p := startPostgres(t)
	period := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

	if _, err := p.RecordLogBytes("team-race", period, 5_000, scrapedAt(1)); err != nil {
		t.Fatalf("RecordLogBytes (base): %v", err)
	}
	if _, err := p.RecordLogBytes("team-race", period, 30_000, scrapedAt(3)); err != nil {
		t.Fatalf("RecordLogBytes (fresher reading): %v", err)
	}

	won, err := p.RecordLogBytes("team-race", period, 21_000, scrapedAt(2))
	if err != nil {
		t.Fatalf("RecordLogBytes (overtaken reading): %v", err)
	}
	u, _ := p.GetLogUsage("team-race", period)
	if u.Bytes != 25_000 {
		t.Fatalf("Bytes = %d, want 25000 (30000 - 5000); the overtaken reading was counted as a restart, which counts Loki's whole lifetime counter against the tenant", u.Bytes)
	}
	if u.LastCounter != 30_000 {
		t.Fatalf("LastCounter = %d, want 30000; the row rewound and the next scrape re-counts the gap", u.LastCounter)
	}
	if won {
		t.Fatal("the overtaken reading claimed the row")
	}

	// A genuine restart still lands: it is lower and it was read later.
	if _, err := p.RecordLogBytes("team-race", period, 1_200, scrapedAt(4)); err != nil {
		t.Fatalf("RecordLogBytes (restart): %v", err)
	}
	if u, _ = p.GetLogUsage("team-race", period); u.Bytes != 26_200 {
		t.Fatalf("Bytes = %d after a real restart, want 26200", u.Bytes)
	}

	if _, err := p.pool.Exec(context.Background(),
		`UPDATE log_usage SET counter_read_at = NULL WHERE team_id = $1`, "team-race"); err != nil {
		t.Fatalf("null out counter_read_at: %v", err)
	}
	if legacy, _ := p.GetLogUsage("team-race", period); !legacy.CounterReadAt.IsZero() {
		t.Fatalf("a NULL counter_read_at scanned as %v", legacy.CounterReadAt)
	}
	if _, err := p.RecordLogBytes("team-race", period, 3_200, scrapedAt(5)); err != nil {
		t.Fatalf("RecordLogBytes (after the upgrade): %v", err)
	}
	if u, _ = p.GetLogUsage("team-race", period); u.Bytes != 28_200 {
		t.Fatalf("Bytes = %d, want 28200; a row with no read time stopped metering", u.Bytes)
	}
}

// measured_from is set by the INSERT and must survive every later sample, because
// it is the only thing that says whether a month's figure covers the whole month.
// The ON CONFLICT branch never names the column, and this is what proves it. The
// null case is a row written before the column existed: it reads back with no
// start rather than a fabricated one.
func TestPostgresLogUsageMeasuredFromIntegration(t *testing.T) {
	p := startPostgres(t)
	period := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

	if _, err := p.RecordLogBytes("team-m", period, 100, scrapedAt(1)); err != nil {
		t.Fatalf("RecordLogBytes (base): %v", err)
	}
	base, err := p.GetLogUsage("team-m", period)
	if err != nil {
		t.Fatalf("GetLogUsage: %v", err)
	}
	if base.MeasuredFrom.IsZero() {
		t.Fatal("the INSERT left measured_from null, so the figure cannot be dated")
	}

	if _, err := p.RecordLogBytes("team-m", period, 900, scrapedAt(2)); err != nil {
		t.Fatalf("RecordLogBytes (growth): %v", err)
	}
	after, _ := p.GetLogUsage("team-m", period)
	if !after.MeasuredFrom.Equal(base.MeasuredFrom) {
		t.Fatalf("measured_from moved from %v to %v; the update branch is touching it",
			base.MeasuredFrom, after.MeasuredFrom)
	}

	if _, err := p.pool.Exec(context.Background(),
		`UPDATE log_usage SET measured_from = NULL WHERE team_id = $1`, "team-m"); err != nil {
		t.Fatalf("null out measured_from: %v", err)
	}
	if legacy, _ := p.GetLogUsage("team-m", period); !legacy.MeasuredFrom.IsZero() {
		t.Fatalf("a NULL measured_from scanned as %v", legacy.MeasuredFrom)
	}
}

// The admin console reads one period across every team in a single query, and a
// team with no row for that period must be absent rather than present at zero.
func TestPostgresLogBytesByTeamIntegration(t *testing.T) {
	p := startPostgres(t)
	august := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)
	september := time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)

	p.RecordLogBytes("team-a", august, 1_000, scrapedAt(1))
	p.RecordLogBytes("team-a", august, 9_000, scrapedAt(2))
	p.RecordLogBytes("team-b", august, 500, scrapedAt(1))
	p.RecordLogBytes("team-c", september, 1_000, scrapedAt(1))
	p.RecordLogBytes("team-c", september, 4_000, scrapedAt(2))

	got, err := p.LogBytesByTeam(august)
	if err != nil {
		t.Fatalf("LogBytesByTeam: %v", err)
	}
	if got["team-a"] != 8_000 {
		t.Errorf("team-a = %d, want 8000", got["team-a"])
	}
	if b, ok := got["team-b"]; !ok || b != 0 {
		t.Errorf("team-b = %d present=%v, want a present zero", b, ok)
	}
	if _, ok := got["team-c"]; ok {
		t.Error("September's team came back in August's map")
	}
}

// The claim is a compare-and-swap in one UPDATE, and it is what stops two API
// replicas alerting staff twice about one team's month. Memory does the same thing
// under a mutex, which does not exercise the WHERE ... IS NULL that actually runs.
func TestPostgresLogUsageReportClaimIntegration(t *testing.T) {
	p := startPostgres(t)
	period := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

	if _, err := p.RecordLogBytes("claim-a", period, 1_000, scrapedAt(1)); err != nil {
		t.Fatalf("RecordLogBytes base: %v", err)
	}
	if _, err := p.RecordLogBytes("claim-a", period, 9_000, scrapedAt(2)); err != nil {
		t.Fatalf("RecordLogBytes growth: %v", err)
	}
	if _, err := p.RecordLogBytes("claim-b", period, 2_000, scrapedAt(1)); err != nil {
		t.Fatalf("RecordLogBytes other team: %v", err)
	}

	// Several replicas race for the same row; exactly one may win.
	const replicas = 8
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		won  int
		errs []error
	)
	wg.Add(replicas)
	for i := 0; i < replicas; i++ {
		go func() {
			defer wg.Done()
			ok, err := p.ClaimLogUsageReport("claim-a", period)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
			}
			if ok {
				won++
			}
		}()
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("ClaimLogUsageReport errors: %v", errs)
	}
	if won != 1 {
		t.Fatalf("%d of %d replicas claimed the same month; that many alerts go out", won, replicas)
	}

	// The other team's row is its own, and still unclaimed.
	if ok, err := p.ClaimLogUsageReport("claim-b", period); err != nil || !ok {
		t.Fatalf("claim on claim-b = %v,%v; want true,nil", ok, err)
	}

	// A period nobody metered has nothing to claim, and that is not an error.
	if ok, err := p.ClaimLogUsageReport("claim-none", period); err != nil || ok {
		t.Fatalf("claim on an unmetered team = %v,%v; want false,nil", ok, err)
	}
}

func TestPostgresEverMeteredLogsIntegration(t *testing.T) {
	p := startPostgres(t)
	if ever, err := p.EverMeteredLogs("team-a"); err != nil || ever {
		t.Fatalf("before any reading: ever=%v err=%v, want false", ever, err)
	}
	// A row from months back still counts: the question is whether logs ever arrived.
	if _, err := p.RecordLogBytes("team-a", time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC), 1, scrapedAt(1)); err != nil {
		t.Fatalf("RecordLogBytes: %v", err)
	}
	if ever, err := p.EverMeteredLogs("team-a"); err != nil || !ever {
		t.Fatalf("after a reading: ever=%v err=%v, want true", ever, err)
	}
	if ever, _ := p.EverMeteredLogs("team-b"); ever {
		t.Fatal("another team reads as metered")
	}
}
