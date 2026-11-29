//go:build pg_integration

// The owner contract from template_install_owner_test.go against a real
// Postgres. Those two statements are the only owner clauses on
// installed_templates, and the api suite runs on store.NewMemory(), which filters
// in Go. Needs docker:
//
//	go test -tags pg_integration ./store/ -run TestPostgresTemplateInstallOwner -v

package store

import "testing"

func TestPostgresTemplateInstallOwnerContractIntegration(t *testing.T) {
	runTemplateInstallOwnerContract(t, startPostgres(t))
}
