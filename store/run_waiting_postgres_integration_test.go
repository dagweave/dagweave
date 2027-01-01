//go:build pg_integration

// The Postgres half of the running and needs-approval split, which is SQL there. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunWaitingIsNotRunning -v
package store

import "testing"

func TestPostgresRunWaitingIsNotRunning(t *testing.T) {
	runWaitingIsNotRunning(t, startPostgres(t))
}
