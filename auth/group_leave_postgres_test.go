//go:build pg_integration

package auth

import "testing"

func TestPostgresRemoveMemberDropsGroups(t *testing.T) {
	st := startPostgres(t)
	removeMemberDropsGroups(t, st, st, st)
}
