//go:build pg_integration

// The Postgres half of the needs-approval filter: the column, the follow-up write and
// sqlPhaseFilter's approval clause only exist in SQL. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunAwaiting -v
package store

import "testing"

func TestPostgresRunAwaitingStepFollowsNodes(t *testing.T) {
	runAwaitingStepFollowsNodes(t, startPostgres(t))
}
