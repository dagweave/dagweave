package api

import (
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// meterPeriod puts a real metered figure on a team. The first reading only sets
// the base, so it takes two to get a number, the same way the sampler does.
func meterPeriod(t *testing.T, ms *store.Memory, teamID string, period time.Time, bytes uint64) {
	t.Helper()
	if _, err := ms.RecordLogBytes(teamID, period, 1_000, scrapedAt(1)); err != nil {
		t.Fatalf("RecordLogBytes base: %v", err)
	}
	if _, err := ms.RecordLogBytes(teamID, period, 1_000+bytes, scrapedAt(2)); err != nil {
		t.Fatalf("RecordLogBytes growth: %v", err)
	}
}
