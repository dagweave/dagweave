package store

import (
	"strings"
	"time"
)

// AdminActivity answers "is anything actually happening", which the cumulative
// totals beside it cannot: an instance with 40 workflows and 900 runs looks
// identical whether it was busy this morning or last spring. An enrolled connector
// means somebody got dagweave into a real cluster; a live one means that cluster is
// talking to us right now.
type AdminActivity struct {
	// ConnectorsEnrolled counts connectors that completed enrollment, across all owners.
	ConnectorsEnrolled int
	// ConnectorsLive counts enrolled connectors that have heart-beated since the
	// caller's cutoff.
	ConnectorsLive int
	// RunsRecent counts runs dispatched since the caller's cutoff.
	RunsRecent int
}

// AdminStore is the cross-owner aggregate read seam for the superadmin stats
// dashboard. Unlike the owner-scoped methods on Store/RunStore, these read across
// all owners, so they are only called behind the api requireSuperadmin gate. Memory
// and Postgres both implement it (the same concrete object, which also satisfies
// RunStore), and the api layer type-asserts s.Store to it. Returns are per-owner
// counts only, never workflow bodies or run logs. GlobalOwner ("") rows (the seeded
// examples) are excluded so shared examples do not inflate a team's totals.
type AdminStore interface {
	// WorkflowCountsByOwner returns owner_id -> number of workflows, excluding the
	// GlobalOwner shared examples.
	WorkflowCountsByOwner() (map[string]int, error)
	// RunCountsByOwner returns owner_id -> number of dispatched runs.
	RunCountsByOwner() (map[string]int, error)
	// AdminActivity counts enrolled connectors, those seen since liveSince, and runs
	// created since runsSince. The caller owns both cutoffs so the "live" one can be
	// the same staleness threshold the connector badge uses.
	AdminActivity(liveSince, runsSince time.Time) (AdminActivity, error)
	// RunCountsByPhase returns upper-cased run phase -> number of runs across all owners, with "UNKNOWN" for a run no phase has been reported for yet. Counts only, so it is safe to expose to a metrics scrape.
	RunCountsByPhase() (map[string]int, error)
	// ConnectorCountsByStatus returns connector status (pending, online, offline, disconnected) -> number of connectors across all owners.
	ConnectorCountsByStatus() (map[string]int, error)
	// LogBytesByTeam returns team_id -> log bytes metered for one month.
	// A team absent from the map has not been metered in that period, which is not
	// the same claim as zero: see GetLogUsage.
	LogBytesByTeam(periodStart time.Time) (map[string]uint64, error)
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ AdminStore = (*Memory)(nil)
	_ AdminStore = (*Postgres)(nil)
)

// WorkflowCountsByOwner implements AdminStore over the in-memory workflow map.
func (m *Memory) WorkflowCountsByOwner() (map[string]int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int{}
	for _, r := range m.data {
		if r.owner == GlobalOwner {
			continue // seeded examples are not a team's workflows
		}
		out[r.owner]++
	}
	return out, nil
}

// RunCountsByOwner implements AdminStore over the in-memory run map.
func (m *Memory) RunCountsByOwner() (map[string]int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int{}
	for _, r := range m.runs {
		out[r.OwnerID]++
	}
	return out, nil
}

// RunCountsByPhase implements AdminStore over the in-memory run map.
func (m *Memory) RunCountsByPhase() (map[string]int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int{}
	for _, r := range m.runs {
		out[phaseLabel(r.Phase)]++
	}
	return out, nil
}

// ConnectorCountsByStatus implements AdminStore over the in-memory connector map.
func (m *Memory) ConnectorCountsByStatus() (map[string]int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int{}
	for _, c := range m.connectors {
		out[c.Status]++
	}
	return out, nil
}

func phaseLabel(phase string) string {
	if phase == "" {
		return "UNKNOWN"
	}
	return strings.ToUpper(phase)
}

// LogBytesByTeam implements AdminStore over the in-memory usage ledger.
func (m *Memory) LogBytesByTeam(periodStart time.Time) (map[string]uint64, error) {
	period := periodStart.UTC()
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]uint64{}
	for key, u := range m.logUsage {
		if key.period.Equal(period) {
			out[key.teamID] = u.Bytes
		}
	}
	return out, nil
}

// AdminActivity implements AdminStore over the in-memory connector and run maps.
func (m *Memory) AdminActivity(liveSince, runsSince time.Time) (AdminActivity, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var a AdminActivity
	for _, c := range m.connectors {
		if !c.Enrolled {
			continue
		}
		a.ConnectorsEnrolled++
		if c.LastSeenAt != nil && c.LastSeenAt.After(liveSince) {
			a.ConnectorsLive++
		}
	}
	for _, r := range m.runs {
		if r.CreatedAt.After(runsSince) {
			a.RunsRecent++
		}
	}
	return a, nil
}
