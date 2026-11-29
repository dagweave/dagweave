package store

import (
	"sort"
	"time"
)

// LogUsage is one team's log ingest over one month: the bytes attributed
// to it so far, and the raw distributor counter the most recent sample read.
//
// Bytes is the metered number. LastCounter is bookkeeping: Loki's counter is
// cumulative over the distributor process's whole life, not over the
// month, so only the growth between two samples belongs to the period.
type LogUsage struct {
	TeamID      string
	PeriodStart time.Time
	Bytes       uint64
	LastCounter uint64
	UpdatedAt   time.Time
	// MeasuredFrom is when the base reading landed, which is when Bytes starts
	// counting from, not PeriodStart. The two differ whenever metering began
	// part-way through a month, and then Bytes covers less of the month than its
	// period says. Anything showing this number to a user has to be able to
	// say which, so the row carries it rather than leaving the reader to assume.
	// Zero when not recorded.
	MeasuredFrom time.Time
	// CounterReadAt is when LastCounter was read off Loki, as against UpdatedAt,
	// which is when it was stored. The two differ by a scrape and a round trip, and
	// with several replicas scraping independently the order readings are stored in
	// is not the order they were taken in. Zero when not recorded.
	CounterReadAt time.Time
	// ReportedAt is when staff were told this period crossed the team's sending
	// alarm. Zero means they have not been.
	ReportedAt time.Time
}

// LogUsageStore records how many bytes of logs each team pushed into Loki. They have to
// survive a restart and stay right when several API replicas sample at once.
type LogUsageStore interface {
	// RecordLogBytes folds one reading of teamID's raw distributor counter into its
	// total for periodStart, and reports whether this caller moved the number.
	// readAt is when the reading was taken off Loki, not when it is being stored.
	//
	// The stored counter is both the delta base and the compare-and-swap witness, in
	// the shape ClaimCronFire uses on next_fire_at: a reading equal to the stored one
	// changes nothing and returns false, so two replicas that scrape the same value
	// add it once between them. A reading below the stored one means the distributor
	// restarted and its counter began again, so the new value is taken as the delta
	// whole. That under-counts the gap by at most one interval, the safe
	// direction for a metered number.
	//
	// A reading taken no later than the stored one is dropped, which is what makes
	// the row safe to write from several replicas at once. Nothing about the counter
	// alone can tell a restart from a reading that was overtaken in flight: both
	// arrive lower than what is stored, and crediting the second as a restart adds
	// the distributor's whole lifetime counter to the team's total. readAt is the one
	// piece of ordering the counter cannot supply.
	//
	// The first reading for a (team, period) only sets the base and adds nothing:
	// the counter it returns covers everything the distributor has ingested since it
	// started, which is not this period's traffic and mostly is not this month's.
	RecordLogBytes(teamID string, periodStart time.Time, observed uint64, readAt time.Time) (bool, error)
	// GetLogUsage returns the row for one team and period. A team with no row yet
	// reads back as a zero LogUsage, not ErrNotFound: no usage recorded is no usage.
	//
	// The zero value and a real row of zero bytes are not the same claim, and the
	// caller can tell them apart by UpdatedAt, which every stored row has and the
	// zero value does not. GET /api/usage turns on exactly that: Loki has
	// attributed bytes to this team, versus never having seen the team.
	GetLogUsage(teamID string, periodStart time.Time) (LogUsage, error)
	// LogUsageSince returns teamID's rows for every period from fromPeriod on,
	// newest first. What a team keeps is worked out from these, because Loki
	// publishes no stored-bytes figure per tenant.
	LogUsageSince(teamID string, fromPeriod time.Time) ([]LogUsage, error)
	// ClaimLogUsageReport marks one (team, period) as reported to staff and returns
	// whether this caller was the one that marked it. Same compare-and-swap shape as
	// ClaimCronFire: every replica runs the sampler, and only one of them may send
	// the alert.
	ClaimLogUsageReport(teamID string, periodStart time.Time) (bool, error)
	// EverMeteredLogs reports whether teamID has a row for any period, which is
	// whether Loki has ever received a log line for it. The run view uses it
	// to tell a cluster that keeps its logs from one whose logs are late.
	EverMeteredLogs(teamID string) (bool, error)
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ LogUsageStore = (*Memory)(nil)
	_ LogUsageStore = (*Postgres)(nil)
)

// logUsageKey identifies one team's row for one month. The period is
// normalised to UTC so two callers naming the same instant in different zones
// land on one row.
type logUsageKey struct {
	teamID string
	period time.Time
}

func newLogUsageKey(teamID string, periodStart time.Time) logUsageKey {
	return logUsageKey{teamID: teamID, period: periodStart.UTC()}
}

// RecordLogBytes implements LogUsageStore over the in-memory store. It is not
// durable, matching the rest of Memory: an in-memory deployment re-bases every
// team on the first sample after a restart and counts nothing for the gap.
func (m *Memory) RecordLogBytes(teamID string, periodStart time.Time, observed uint64, readAt time.Time) (bool, error) {
	if err := m.requireOwner(teamID); err != nil {
		return false, err
	}
	key := newLogUsageKey(teamID, periodStart)
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, seen := m.logUsage[key]
	if seen && cur.LastCounter == observed {
		return false, nil
	}
	// Overtaken in flight: the row already holds a reading taken later than this one.
	if seen && !cur.CounterReadAt.IsZero() && !readAt.After(cur.CounterReadAt) {
		return false, nil
	}
	switch {
	case !seen:
		// Base only. See RecordLogBytes on the interface.
		cur.MeasuredFrom = time.Now()
	case observed >= cur.LastCounter:
		cur.Bytes += observed - cur.LastCounter
	default:
		cur.Bytes += observed
	}
	cur.TeamID = teamID
	cur.PeriodStart = key.period
	cur.LastCounter = observed
	cur.CounterReadAt = readAt
	cur.UpdatedAt = time.Now()
	m.logUsage[key] = cur
	return true, nil
}

// EverMeteredLogs implements LogUsageStore over the in-memory store.
func (m *Memory) EverMeteredLogs(teamID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for key := range m.logUsage {
		if key.teamID == teamID {
			return true, nil
		}
	}
	return false, nil
}

// GetLogUsage implements LogUsageStore over the in-memory store.
func (m *Memory) GetLogUsage(teamID string, periodStart time.Time) (LogUsage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.logUsage[newLogUsageKey(teamID, periodStart)], nil
}

// LogUsageSince implements LogUsageStore over the in-memory store.
func (m *Memory) LogUsageSince(teamID string, fromPeriod time.Time) ([]LogUsage, error) {
	from := fromPeriod.UTC()
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []LogUsage{}
	for key, u := range m.logUsage {
		if key.teamID == teamID && !key.period.Before(from) {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PeriodStart.After(out[j].PeriodStart) })
	return out, nil
}

// ClaimLogUsageReport implements LogUsageStore over the in-memory store.
func (m *Memory) ClaimLogUsageReport(teamID string, periodStart time.Time) (bool, error) {
	key := newLogUsageKey(teamID, periodStart)
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.logUsage[key]
	if !ok || !cur.ReportedAt.IsZero() {
		return false, nil
	}
	cur.ReportedAt = time.Now()
	m.logUsage[key] = cur
	return true, nil
}
