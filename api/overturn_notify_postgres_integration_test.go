//go:build pg_integration

// The Postgres half of the overturn notification path.
//
// Memory computes the transient verdict flags in Go and Postgres computes two of them
// beside an UPDATE that reads the same value as a SQL flag, so this whole path could
// pass on Memory with the Postgres lines gone, and the product runs on Postgres. Run
// it with:
//
//	go test -tags pg_integration ./api -run TestPostgresOverturn -v
package api

import "testing"

// The connector store stays in memory, because enrolment is not what this is about;
// the runs are the ones Postgres has to answer for.
func TestPostgresOverturnRePostsTheCheckAndReleasesOnce(t *testing.T) {
	pg, _ := startPostgres(t)
	overturnRePostsTheCheckAndReleasesOnce(t, pg)
}
