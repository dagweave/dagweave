//go:build pg_integration

// Real-Postgres integration test for the repair of an overturned terminal verdict.
//
// The Memory store applies the repair in Go, so it cannot catch a wrong parameter
// index, a CASE arm in the wrong order, or a root_cause column left out of the SET
// list. Postgres spells this as three CASE expressions in one UPDATE, where the same
// $16 is read as both the flag and the wording, and only a real Postgres with the
// embedded migrations applied as in production holds them to anything. The assertions
// are the ones in run_test.go, run here against the other implementation.
//
// Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresOverturn -v
package store

import "testing"

// The Postgres half of runOverturnClearsTheVerdict: the message replacement and the
// finish time going back to whatever this report carries, which is nothing when the
// workflow it reports is still running.
func TestPostgresOverturnClearsTheVerdict(t *testing.T) {
	runOverturnClearsTheVerdict(t, startPostgres(t))
}

// The Postgres half of runOverturnDropsRootCause: two columns the UPDATE has to
// name, the kind of omission this file catches.
func TestPostgresOverturnDropsRootCause(t *testing.T) {
	runOverturnDropsRootCause(t, startPostgres(t))
}

// The Postgres half of runOverturnOnlyOnAPhaseLeft, and the one that pins the order of
// the message arms: a report's own message is checked before the overturn note.
func TestPostgresOverturnOnlyOnAPhaseLeft(t *testing.T) {
	runOverturnOnlyOnAPhaseLeft(t, startPostgres(t))
}

// The Postgres half of runKeepsPodTimes, which reads the stored nodes in its own query.
func TestPostgresKeepsPodTimes(t *testing.T) {
	runKeepsPodTimes(t, startPostgres(t))
}
