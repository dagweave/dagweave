//go:build pg_integration

package auth

import "testing"

func TestPostgresSSOSignInLimit(t *testing.T) {
	runSSOSignInLimit(t, startPostgres(t))
}
