//go:build pg_integration && fga_integration

package api

import (
	"context"
	"testing"
	"time"
)

func TestUpgradeCleanUpPostgres(t *testing.T) {
	f := postgresRemovalFixture(t, embeddedChecker)
	f.testUpgrade(t, 2)

	// While one hangs, the next gives up without having run.
	if err := f.s.withShareLock(context.Background(), time.Minute, func() error {
		if err := f.s.withShareLock(context.Background(), 300*time.Millisecond, func() error {
			t.Error("two ran at once")
			return nil
		}); err == nil {
			t.Error("no error while another one holds the lock")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeCleanUpOpenFGA(t *testing.T) {
	postgresRemovalFixture(t, openFGAChecker(startOpenFGA(t))).testUpgrade(t, 2)
}
