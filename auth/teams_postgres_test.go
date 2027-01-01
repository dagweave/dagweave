//go:build pg_integration

package auth

import (
	"context"
	"testing"
)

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

// Besides the shared contract: a removal that fails leaves no notice, a notice that fails
// leaves the member, and the account takes its notices with it.
func TestPostgresRemovalNotices(t *testing.T) {
	st, ctx := startPostgres(t), context.Background()
	removalNotices(t, st)
	exec := func(sql string) {
		t.Helper()
		if _, err := st.pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	notices := func(where string) (n int) {
		t.Helper()
		if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM removal_notices WHERE `+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	exec(`INSERT INTO teams (id, name) VALUES ('t4', 'Refused')`)
	if err := st.AddMember(ctx, TeamMember{TeamID: "t4", UserID: "ben", Role: RoleEditor}); err != nil {
		t.Fatal(err)
	}
	exec(`ALTER TABLE removal_notices ADD CONSTRAINT refused CHECK (team_name <> 'Refused')`)
	if err := st.RemoveMemberByOther(ctx, "t4", "ben"); err == nil {
		t.Fatal("a removal whose notice was refused went through")
	}
	if _, err := st.GetMembership(ctx, "t4", "ben"); err != nil {
		t.Fatalf("ben's membership after a failed removal: %v", err)
	}

	if notices(`user_id = 'ann'`) != 1 || notices(`user_id = 'ben'`) != 1 {
		t.Fatal("ann and ben should have one notice each")
	}
	exec(`DELETE FROM users WHERE id = 'ann'`)
	if notices(`user_id = 'ann'`) != 0 || notices(`user_id = 'ben'`) != 1 {
		t.Fatal("deleting ann's account should take hers and leave ben's")
	}
}
