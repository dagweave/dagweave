//go:build pg_integration

package auth

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"
)

func TestPostgresRemoveMemberDropsGroups(t *testing.T) {
	st := startPostgres(t)
	removeMemberDropsGroups(t, st, st, st)
}

// 0114 clears the places of people who had already left, and nobody else's.
func TestPostgresRemoveMemberDropsGroupsAlreadyLeftBehind(t *testing.T) {
	st, ctx, now := startPostgres(t), context.Background(), time.Now()
	if err := st.CreateTeam(ctx, Team{ID: "t1", Name: "t1", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateGroup(ctx, Group{ID: "g1", TeamID: "t1", Name: "data", Source: GroupSourceManual, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"stayer", "leaver"} {
		if err := st.CreateUser(ctx, User{ID: id, Email: id + "@example.com", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.AddMember(ctx, TeamMember{TeamID: "t1", UserID: id, Role: RoleEditor, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.AddGroupMember(ctx, GroupMember{GroupID: "g1", UserID: id, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.pool.Exec(ctx, `DELETE FROM team_members WHERE user_id = 'leaver'`); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../db/migrations/0114_people_who_left_a_team_leave_its_groups.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][]string{"stayer": {"g1"}, "leaver": {}} {
		if got, err := st.GroupIDsForUser(ctx, "t1", id); err != nil || !slices.Equal(got, want) {
			t.Errorf("groups of %s = %v, %v; want %v", id, got, err, want)
		}
	}
}
