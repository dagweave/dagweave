//go:build pg_integration

// The Postgres half of the kept name, which Delete writes in its transaction. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresDeletedWorkflowNames -v
package store

import "testing"

func TestPostgresDeletedWorkflowNames(t *testing.T) {
	deletedWorkflowNames(t, startPostgres(t))
}
