//go:build pg_integration

package store

import "testing"

// The same ids the memory store is held to, against the real column types.
func TestPostgresUnknownIDsAreNotFound(t *testing.T) {
	p := startPostgres(t)
	assertUnknownIDsAreNotFound(t, p, p)
}
