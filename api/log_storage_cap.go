package api

import (
	"time"

	"github.com/dagweave/dagweave/store"
)

// rateWindow is how far back the sending rate and the sent total are read.
const rateWindow = 30 * 24 * time.Hour

// minRateSpan is how much metered time a rate needs. A few minutes of samples say
// little about a month.
const minRateSpan = time.Hour

// logSent is what the ingest ledger knows about a team's logs over the last
// rateWindow. Bytes are as sent, before Loki compresses them, and every figure
// is an estimate. How long Loki keeps them is the operator's Loki configuration,
// which this server does not read.
type logSent struct {
	// SentBytes is how much the team sent inside the window.
	SentBytes uint64
	// Since is when the oldest of those bytes was sent. Zero when nothing has been
	// metered inside the window.
	Since time.Time
	// BytesPerDay is the recent sending rate, zero when there is too little to go on.
	BytesPerDay float64
}

// ledgerSpan is the stretch of time one ledger row's bytes were sent over.
func ledgerSpan(row store.LogUsage) (from, to time.Time) {
	from, to = row.MeasuredFrom, row.CounterReadAt
	if from.IsZero() {
		from = row.PeriodStart
	}
	if to.IsZero() {
		to = row.UpdatedAt
	}
	return from, to
}

// bytesSince is how many of the ledger's bytes were sent after since, spreading
// each row evenly over its span, and the oldest instant any of them was sent.
func bytesSince(rows []store.LogUsage, since time.Time) (uint64, time.Time) {
	var total float64
	var oldest time.Time
	for _, row := range rows {
		from, to := ledgerSpan(row)
		if row.Bytes == 0 || !to.After(from) || !to.After(since) {
			continue
		}
		start := from
		if since.After(start) {
			start = since
		}
		total += float64(row.Bytes) * to.Sub(start).Seconds() / to.Sub(from).Seconds()
		if oldest.IsZero() || start.Before(oldest) {
			oldest = start
		}
	}
	return uint64(total), oldest
}

// recentBytesPerDay is the sending rate over the last rateWindow, or over less
// when the team has been metered for less. Zero when there is under minRateSpan.
func recentBytesPerDay(sent uint64, oldest, now time.Time) float64 {
	if oldest.IsZero() || now.Sub(oldest) < minRateSpan {
		return 0
	}
	return float64(sent) / now.Sub(oldest).Hours() * 24
}

// sentLogs reads teamID's ledger rows and works out what it sent in the last
// rateWindow.
func sentLogs(usage store.LogUsageStore, teamID string, now time.Time) (logSent, error) {
	from := now.Add(-rateWindow)
	rows, err := usage.LogUsageSince(teamID, monthStart(from.UTC()))
	if err != nil {
		return logSent{}, err
	}
	sent, oldest := bytesSince(rows, from)
	return logSent{SentBytes: sent, Since: oldest, BytesPerDay: recentBytesPerDay(sent, oldest, now)}, nil
}
