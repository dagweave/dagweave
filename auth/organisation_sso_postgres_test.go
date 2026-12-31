//go:build pg_integration

package auth

import "testing"

func TestPostgresOrganisationSSO(t *testing.T) { runOrganisationSSO(t, startPostgres(t)) }
