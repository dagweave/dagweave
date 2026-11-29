package api

import (
	"context"
	"log"
	"time"

	"github.com/dagweave/dagweave/store"
)

// How long an adopted run is kept: a week once it succeeded, a month once it failed.
const (
	adoptedRunSucceededRetention = 7 * 24 * time.Hour
	adoptedRunFailedRetention    = 30 * 24 * time.Hour
	adoptedRunSweepInterval      = time.Hour
)

// RunAdoptedRunSweep deletes adopted runs past retention, hourly, until ctx ends.
func RunAdoptedRunSweep(ctx context.Context, p store.AdoptedRunPruner) {
	t := time.NewTicker(adoptedRunSweepInterval)
	defer t.Stop()
	for {
		now := time.Now()
		n, err := p.PruneAdoptedRuns(ctx, now.Add(-adoptedRunSucceededRetention), now.Add(-adoptedRunFailedRetention))
		if err != nil {
			log.Printf("runs: prune adopted: %v", err)
		} else if n > 0 {
			log.Printf("runs: pruned %d adopted runs past retention", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
