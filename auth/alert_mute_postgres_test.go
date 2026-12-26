//go:build pg_integration

package auth

import "testing"

func TestPostgresAlertMute(t *testing.T) {
	runAlertMute(t, startPostgres(t))
}
