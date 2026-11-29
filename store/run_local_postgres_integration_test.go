//go:build pg_integration

package store

import (
	"context"
	"testing"
)

// The SQL half of run_local_test.go: the local_owner_user_id stamped off the
// connector on insert, and every predicate that reads it and shared_at.
func TestPostgresLocalRunScope(t *testing.T) {
	p := startPostgres(t)
	runLocalRunScope(t, p, func(connID, userID string) {
		if _, err := p.pool.Exec(context.Background(),
			`UPDATE connectors SET kind = 'local', owner_user_id = $2 WHERE id = $1`, connID, userID); err != nil {
			t.Fatalf("mark the connector local: %v", err)
		}
	})
}
