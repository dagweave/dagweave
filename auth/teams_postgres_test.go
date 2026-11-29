//go:build pg_integration

package auth

import "testing"

// These reuse the store-agnostic contract helpers (teamStoreCRUD,
// backfillIdempotent) against the live Postgres startPostgres stands up.
func TestPostgresTeamStoreCRUD(t *testing.T) {
	st := startPostgres(t)
	teamStoreCRUD(t, st, st)
}
func TestPostgresDispatchScopingSwitch(t *testing.T) {
	st := startPostgres(t)
	dispatchScopingSwitch(t, st, st)
}
func TestPostgresCreateTeamCarriesTheMute(t *testing.T) {
	st := startPostgres(t)
	createTeamCarriesTheMute(t, st, st)
}
func TestPostgresBackfillIdempotent(t *testing.T) {
	st := startPostgres(t)
	backfillIdempotent(t, st, st)
}
func TestPostgresEnsurePersonalTeam(t *testing.T) {
	st := startPostgres(t)
	ensurePersonalTeamContract(t, st, st)
}
func TestPostgresOrganisationContract(t *testing.T) {
	st := startPostgres(t)
	organisationContract(t, st, st)
}
