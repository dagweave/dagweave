//go:build pg_integration

// The SQL half of the table in run_retention_test.go. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresPruneAdoptedRuns -v
package store

import "testing"

func TestPostgresPruneAdoptedRuns(t *testing.T) {
	runPruneAdoptedRuns(t, startPostgres(t))
}
