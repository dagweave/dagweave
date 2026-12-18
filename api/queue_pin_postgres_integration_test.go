//go:build pg_integration

package api

import (
	"testing"

	"github.com/dagweave/dagweave/store"
)

// The same scenarios with the queue in Postgres, where a run is a row the sweep
// reads back, so the fingerprint has to survive the round trip through a column.
//
//	go test -tags pg_integration ./api -run TestPostgresQueuedRunIsPinned -v
func TestPostgresQueuedRunIsPinned(t *testing.T) {
	pg, _ := startPostgres(t)
	pinScenarios(t, func(t *testing.T) *pinRig {
		return newPinRig(t, pg, pg, store.NewMemory())
	})
}
