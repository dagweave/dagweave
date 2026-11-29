//go:build pg_integration

// The Postgres half of the stale wait notice.
//
// Memory clears the message in Go and Postgres clears it inside the same CASE that
// writes it, reading a flag and the note's opening as SQL, so a table that only ever
// ran on Memory would pass with the SQL branch deleted. The product runs on Postgres.
// Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRun.*Wait -v
package store

import "testing"

func TestPostgresRunLosesTheWaitNoticeWhenItEnds(t *testing.T) {
	runLosesTheWaitNoticeWhenItEnds(t, startPostgres(t))
}

func TestPostgresRunKeepsAMessageStillWorthSayingAfterAWait(t *testing.T) {
	runKeepsAMessageStillWorthSaying(t, startPostgres(t))
}
