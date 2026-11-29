//go:build pg_integration

// The SQL half of the shared table in run_locations_test.go. Memory dedupes a Go
// struct through a map key, so it cannot catch a DISTINCT over the wrong columns,
// a scan that reads argo_namespace into ArgoInstanceID (two TEXT columns, and the
// swap compiles), or an owner predicate the query never got. Only a real Postgres
// with the embedded migrations applied as in production can. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunLocations -v
package store

import "testing"

func TestPostgresRunLocations(t *testing.T) {
	runRunLocations(t, startPostgres(t))
}
