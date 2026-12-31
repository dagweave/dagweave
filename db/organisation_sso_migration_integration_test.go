//go:build pg_integration

package db_test

import (
	"context"
	"slices"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/db"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// An upgrade must change nobody's sign-in. Two teams of one organisation that each
// require their own connection could not both be set up today, so they are the pair
// most at risk of being tidied up.
func TestMigrationKeepsTeamConnections(t *testing.T) {
	ctx := context.Background()
	url := adoptedDatabase(t, pgtest.Start(t), "teamconnections")
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	migrateShortOf(t, pool, url, 116)

	if _, err := pool.Exec(ctx, `
		INSERT INTO organisations (id, name) VALUES ('org', 'Acme');
		INSERT INTO teams (id, name, organisation_id) VALUES ('google', 'Google', 'org'), ('oidc', 'OIDC', 'org'), ('idle', 'Idle', 'org'), ('alone', 'Alone', NULL);
		INSERT INTO team_members (team_id, user_id, role, sso_signed_in_at)
			SELECT id, 'user-ada', 'editor', '2026-01-02' FROM teams WHERE id IN ('google', 'oidc', 'idle', 'alone');
		INSERT INTO sso_connections (team_id, provider, hd_domain, admin_subject, verified_at, enforced, test_groups, sign_in_limit_days) VALUES
			('google', 'google', 'acme.co.uk', 'boss@acme.co.uk', '2026-01-01', true, '{eng}', 3),
			('oidc', 'oidc', 'acme.dev', '', '2026-01-01', true, '{}', 7),
			('idle', 'github', 'acme', '', NULL, false, '{}', 0),
			('alone', 'saml', 'alone.example', '', '2026-01-01', true, '{}', 30);
		INSERT INTO groups (id, team_id, name, source, idp_group_id, sso_role) VALUES
			('g1', 'google', 'Engineers', 'idp', 'eng@acme.co.uk', 'editor'),
			('g2', 'oidc', 'Engineers', 'idp', 'eng@acme.co.uk', 'admin'),
			('g3', 'oidc', 'By hand', 'manual', '', '');
		INSERT INTO group_members (group_id, user_id) VALUES ('g1', 'user-ada'), ('g2', 'user-ada'), ('g3', 'user-ada')`); err != nil {
		t.Fatalf("fill the database before the upgrade: %v", err)
	}

	// Every column of every row, less the one the upgrade adds.
	const rows = `SELECT 'sso ' || to_jsonb(s)::text FROM sso_connections s
		UNION ALL SELECT 'group ' || (to_jsonb(g) - 'organisation_id')::text FROM groups g
		UNION ALL SELECT 'group member ' || to_jsonb(m)::text FROM group_members m
		UNION ALL SELECT 'member ' || to_jsonb(m)::text FROM team_members m
		UNION ALL SELECT 'team ' || to_jsonb(x)::text FROM teams x
		ORDER BY 1`
	before := readStrings(t, ctx, url, rows)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if after := readStrings(t, ctx, url, rows); !slices.Equal(before, after) {
		t.Fatalf("the upgrade changed rows\nbefore: %q\nafter:  %q", before, after)
	}
	var added int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM organisation_sso_connections) +
		(SELECT count(*) FROM groups WHERE organisation_id IS NOT NULL)`).Scan(&added); err != nil || added != 0 {
		t.Fatalf("the upgrade gave organisations %d connections or mappings, %v", added, err)
	}

	st := auth.NewPostgresStoreOnPool(pool)
	for team, domain := range map[string]string{"google": "acme.co.uk", "oidc": "acme.dev", "alone": "alone.example"} {
		c, err := st.SSOConnectionInForce(ctx, team)
		if err != nil || c.TeamID != team || !c.Enforced || c.VerifiedAt == nil {
			t.Errorf("in force for %s after the upgrade: %+v, %v", team, c, err)
		}
		cs, err := st.SSOConnectionsInForceByDomain(ctx, domain)
		if err != nil || len(cs) != 1 || cs[0].TeamID != team {
			t.Errorf("in force for %s after the upgrade: %+v, %v", domain, cs, err)
		}
		if err := st.SetSSOEnforced(ctx, team, true); err != nil {
			t.Errorf("%s can't keep requiring its own: %v", team, err)
		}
	}
}
