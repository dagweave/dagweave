//go:build pg_integration

// The Postgres half of the transient verdict flags.
//
// Memory computes all four in Go and Postgres computes two of them off a value the
// UPDATE also reads as a SQL flag, so a table that only ever ran on Memory would pass
// with the Postgres lines deleted, and the product runs on Postgres. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunVerdictFlags -v
package store

import "testing"

func TestPostgresRunVerdictFlagsSeparateTheEndFromTheAnswer(t *testing.T) {
	runVerdictFlagsSeparateTheEndFromTheAnswer(t, startPostgres(t))
}
