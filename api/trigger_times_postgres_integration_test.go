//go:build pg_integration

// The Postgres half of TestCreateTriggerAnswersTheTimesItStored. Postgres keeps
// microseconds, so a create that answered a finer time than it stored passes on
// Memory and disagrees with every later read here. Run it with:
//
//	go test -tags pg_integration ./api -run TestPostgresCreateTrigger -v
package api

import "testing"

// Only the triggers live in Postgres; the workflow and connector checks the handler makes are out of scope here.
func TestPostgresCreateTriggerAnswersTheTimesItStored(t *testing.T) {
	pg, _ := startPostgres(t)
	createTriggerAnswersTheTimesItStored(t, pg)
}
