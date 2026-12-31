package auth

import (
	"context"
	"slices"
	"testing"
	"time"
)

// Leaving a team takes the person out of its groups, and no other team's.
func removeMemberDropsGroups(t *testing.T, ts TeamStore, gs GroupStore, st Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	uniq := now.Format("150405.000000")
	userID := "leaver-" + uniq
	if err := st.CreateUser(ctx, User{ID: userID, Email: userID + "@example.com", CreatedAt: now}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	left, kept := "left-"+uniq, "kept-"+uniq
	for _, team := range []string{left, kept} {
		if err := ts.CreateTeam(ctx, Team{ID: team, Name: team, CreatedAt: now}); err != nil {
			t.Fatalf("CreateTeam: %v", err)
		}
		if err := ts.AddMember(ctx, TeamMember{TeamID: team, UserID: userID, Role: RoleEditor, CreatedAt: now}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
		if err := gs.CreateGroup(ctx, Group{ID: "g-" + team, TeamID: team, Name: "data", Source: GroupSourceManual, CreatedAt: now}); err != nil {
			t.Fatalf("CreateGroup: %v", err)
		}
		if err := gs.AddGroupMember(ctx, GroupMember{GroupID: "g-" + team, UserID: userID, CreatedAt: now}); err != nil {
			t.Fatalf("AddGroupMember: %v", err)
		}
	}
	if err := ts.RemoveMember(ctx, left, userID); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	for team, want := range map[string][]string{left: {}, kept: {"g-" + kept}} {
		got, err := gs.GroupIDsForUser(ctx, team, userID)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("groups in %s = %v, %v; want %v", team, got, err, want)
		}
	}
}

func TestRemoveMemberDropsGroups(t *testing.T) {
	m := NewMemoryStore()
	removeMemberDropsGroups(t, m, m, m)
}
