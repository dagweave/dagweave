package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

func TestMemoryAlertMute(t *testing.T) {
	runAlertMute(t, NewMemoryStore())
}

// The mute belongs to one (team, user) pair: it survives a read back and a role
// change, and reaches neither a teammate nor the same person on another team.
func runAlertMute(t *testing.T, st interface {
	TeamStore
	CreateUser(ctx context.Context, u User) error
}) {
	t.Helper()
	ctx := context.Background()
	for _, id := range []string{"u-ann", "u-bob"} {
		if err := st.CreateUser(ctx, User{ID: id, Email: id + "@x.io"}); err != nil {
			t.Fatalf("CreateUser %s: %v", id, err)
		}
	}
	for _, id := range []string{"acme", "hooli"} {
		if err := st.CreateTeam(ctx, Team{ID: id, Name: id}); err != nil {
			t.Fatalf("CreateTeam %s: %v", id, err)
		}
		for _, u := range []string{"u-ann", "u-bob"} {
			if err := st.AddMember(ctx, TeamMember{TeamID: id, UserID: u, Role: RoleOwner}); err != nil {
				t.Fatalf("AddMember %s to %s: %v", u, id, err)
			}
		}
	}

	// Read both ways every time, because the notifier lists and the pane gets.
	check := func(when string, annOnAcme bool) {
		t.Helper()
		for _, team := range []string{"acme", "hooli"} {
			listed := map[string]bool{}
			members, err := st.ListMembers(ctx, team)
			if err != nil || len(members) != 2 {
				t.Fatalf("%s: ListMembers %s = %v, %v", when, team, members, err)
			}
			for _, m := range members {
				listed[m.UserID] = m.MuteAlerts
			}
			for _, u := range []string{"u-ann", "u-bob"} {
				m, err := st.GetMembership(ctx, team, u)
				if err != nil {
					t.Fatalf("%s: GetMembership %s on %s: %v", when, u, team, err)
				}
				want := annOnAcme && team == "acme" && u == "u-ann"
				if m.MuteAlerts != want || listed[u] != want {
					t.Errorf("%s: %s on %s muted = %v read alone and %v listed, want %v", when, u, team, m.MuteAlerts, listed[u], want)
				}
			}
		}
	}

	check("new members", false)
	if err := st.SetAlertMute(ctx, "acme", "u-ann", true); err != nil {
		t.Fatalf("SetAlertMute: %v", err)
	}
	check("after muting", true)
	for _, role := range []authz.Role{RoleViewer, RoleOwner} {
		if err := st.UpdateMemberRole(ctx, "acme", "u-ann", role); err != nil {
			t.Fatalf("UpdateMemberRole %s: %v", role, err)
		}
		check("after becoming "+role.String(), true)
	}
	if err := st.SetAlertMute(ctx, "acme", "u-ann", false); err != nil {
		t.Fatalf("SetAlertMute off: %v", err)
	}
	check("after unmuting", false)

	if err := st.SetAlertMute(ctx, "acme", "u-ghost", true); !errors.Is(err, ErrMemberNotFound) {
		t.Errorf("SetAlertMute for a stranger = %v, want ErrMemberNotFound", err)
	}
}
