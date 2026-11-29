//go:build pg_integration

// The two-box scheduler race on real Postgres, where the lease is a column in an UPDATE predicate.
//
//	go test -tags pg_integration ./api -run TestPostgresTwoSchedulers -v
package api

import (
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// The connector store stays in memory; the claim and the run rows are what Postgres answers for.
func postgresPolicyRig(t *testing.T, policy string) (*policyRig, string, time.Time) {
	t.Helper()
	pg, _ := startPostgres(t)
	mem := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, mem, store.GlobalOwner)
	window := time.Now().UTC().Truncate(time.Minute)
	rg, id := newPolicyRig(t, pg, pg, mem, connID, policy, window)
	return rg, id, window
}

func TestPostgresTwoSchedulersForbidRace(t *testing.T) {
	rg, tid, window := postgresPolicyRig(t, store.ConcurrencyForbid)
	twoSchedulersForbidRace(t, rg, tid, window)
}

func TestPostgresTwoSchedulersReplaceRace(t *testing.T) {
	rg, tid, window := postgresPolicyRig(t, store.ConcurrencyReplace)
	twoSchedulersReplaceRace(t, rg, tid, window)
}
