//go:build pg_integration

package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

// With the role CHECK constraint dropped, a member row naming a role nobody defined is refused at the read.
func TestPostgresAMemberRoleNobodyDefinedIsRefusedAtTheRead(t *testing.T) {
	st := startPostgres(t)
	ctx := context.Background()
	if _, err := st.pool.Exec(ctx, `ALTER TABLE team_members DROP CONSTRAINT team_members_role_is_a_role`); err != nil {
		t.Fatalf("drop the constraint: %v", err)
	}
	if err := st.CreateTeam(ctx, Team{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if err := st.CreateUser(ctx, User{ID: "u1", Email: "u1@x.io"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO team_members (team_id, user_id, role) VALUES ('acme', 'u1', 'member')`); err != nil {
		t.Fatalf("write the row: %v", err)
	}

	if _, err := st.GetMembership(ctx, "acme", "u1"); !errors.Is(err, authz.ErrUndefinedRole) {
		t.Errorf("GetMembership on a member row holding member = %v, want ErrUndefinedRole", err)
	}
	if _, err := st.ListMembers(ctx, "acme"); !errors.Is(err, authz.ErrUndefinedRole) {
		t.Errorf("ListMembers over a member row holding member = %v, want ErrUndefinedRole", err)
	}
}
