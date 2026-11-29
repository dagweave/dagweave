package api

import (
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// sentLedger is the memory store with a ledger the test writes directly, because
// the real one can only be filled a scrape at a time, in real time.
type sentLedger struct {
	*store.Memory
	sent *ledgerRows
}

func (l sentLedger) LogUsageSince(teamID string, from time.Time) ([]store.LogUsage, error) {
	return l.sent.LogUsageSince(teamID, from)
}

// ledgerRows answers LogUsageSince from a fixed set of rows.
type ledgerRows struct {
	store.LogUsageStore
	rows []store.LogUsage
}

func (l *ledgerRows) LogUsageSince(teamID string, from time.Time) ([]store.LogUsage, error) {
	var out []store.LogUsage
	for _, r := range l.rows {
		if r.TeamID == teamID && !r.PeriodStart.Before(from) {
			out = append(out, r)
		}
	}
	return out, nil
}

// add records bytes sent evenly between from and to, as one month's row.
func (l *ledgerRows) add(teamID string, from, to time.Time, bytes uint64) {
	l.rows = append(l.rows, store.LogUsage{
		TeamID: teamID, PeriodStart: monthStart(from).UTC(), Bytes: bytes,
		MeasuredFrom: from, CounterReadAt: to, UpdatedAt: to,
	})
}

// addDaily records bytesPerDay sent from from to to, one row per calendar month, the way the sampler writes them.
func (l *ledgerRows) addDaily(teamID string, from, to time.Time, bytesPerDay float64) {
	for start := from; start.Before(to); {
		end := monthStart(start.UTC()).AddDate(0, 1, 0)
		if end.After(to) {
			end = to
		}
		l.add(teamID, start, end, uint64(bytesPerDay*end.Sub(start).Hours()/24))
		start = end
	}
}

var capNow = time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)

func day(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }

// What the card calls sent is what was sent inside the window, and it goes
// back only as far as anything was sent.
func TestBytesSinceCountsTheWindowOnly(t *testing.T) {
	l := &ledgerRows{}
	l.add("t", capNow.Add(-day(10)), capNow, 10*bytesPerGB)
	got, oldest := bytesSince(l.rows, capNow.Add(-day(5)))
	if got != 5*bytesPerGB || !oldest.Equal(capNow.Add(-day(5))) {
		t.Errorf("last 5 days = %d bytes from %s, want 5 GB from %s", got, oldest, capNow.Add(-day(5)))
	}
	got, oldest = bytesSince(l.rows, capNow.Add(-day(365)))
	if got != 10*bytesPerGB || !oldest.Equal(capNow.Add(-day(10))) {
		t.Errorf("a year back = %d bytes from %s, want 10 GB from when sending began", got, oldest)
	}
}

// The rate is what was sent over the metered stretch, and a few minutes of
// samples are too little to call one.
func TestRecentBytesPerDay(t *testing.T) {
	l := &ledgerRows{}
	l.add("t", capNow.Add(-day(10)), capNow, 10*bytesPerGB)
	sent, oldest := bytesSince(l.rows, capNow.Add(-rateWindow))
	if got := recentBytesPerDay(sent, oldest, capNow); uint64(got) != bytesPerGB {
		t.Errorf("rate = %v, want 1 GB a day", got)
	}
	l = &ledgerRows{}
	l.add("t", capNow.Add(-minRateSpan/2), capNow, bytesPerGB)
	sent, oldest = bytesSince(l.rows, capNow.Add(-rateWindow))
	if got := recentBytesPerDay(sent, oldest, capNow); got != 0 {
		t.Errorf("rate over half an hour = %v, want 0", got)
	}
}
