package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type orgStores interface {
	TeamStore
	OrganisationStore
}

// organisationContract walks one organisation from creation through an invite,
// a join, a second organisation and a team leaving, against either store.
func organisationContract(t *testing.T, st Store, os orgStores) {
	t.Helper()
	ctx := context.Background()
	stamp := time.Now().Format("150405.000000")
	admin := mkUser(t, st, "org-admin-"+stamp+"@example.com")
	other := mkUser(t, st, "org-other-"+stamp+"@example.com")
	a, b, c := "org-a-"+stamp, "org-b-"+stamp, "org-c-"+stamp
	for _, id := range []string{a, b, c} {
		if err := os.CreateTeam(ctx, Team{ID: id, Name: id, CreatedAt: time.Now()}); err != nil {
			t.Fatalf("CreateTeam %s: %v", id, err)
		}
	}
	orgOf := func(teamID string) string {
		t.Helper()
		team, err := os.GetTeam(ctx, teamID)
		if err != nil {
			t.Fatalf("GetTeam %s: %v", teamID, err)
		}
		if team.OrganisationID == nil {
			return ""
		}
		return *team.OrganisationID
	}
	ids := func(ts []Team, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, x := range ts {
			out = append(out, x.ID)
		}
		return out
	}
	shares := func(teamIDs ...string) []string {
		t.Helper()
		got, err := os.OrganisationTeamIDs(ctx, teamIDs)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	org1 := Organisation{ID: "org1-" + stamp, Name: "Acme", CreatedAt: time.Now()}
	if err := os.CreateOrganisation(ctx, org1, a, admin.ID); err != nil {
		t.Fatalf("CreateOrganisation: %v", err)
	}
	if orgOf(a) != org1.ID {
		t.Fatalf("team a is in %q, want %q", orgOf(a), org1.ID)
	}
	if got, err := os.GetOrganisation(ctx, org1.ID); err != nil || got.Name != "Acme" {
		t.Fatalf("GetOrganisation = %+v, %v", got, err)
	}
	if ok, _ := os.IsOrganisationAdmin(ctx, org1.ID, admin.ID); !ok {
		t.Fatal("the creator is not the organisation's admin")
	}
	if ok, _ := os.IsOrganisationAdmin(ctx, org1.ID, other.ID); ok {
		t.Fatal("somebody who never touched the organisation is its admin")
	}
	again := Organisation{ID: "org-again-" + stamp, Name: "Again", CreatedAt: time.Now()}
	if err := os.CreateOrganisation(ctx, again, a, admin.ID); !errors.Is(err, ErrTeamInOrganisation) {
		t.Fatalf("a second organisation for team a: %v, want ErrTeamInOrganisation", err)
	}
	if _, err := os.GetOrganisation(ctx, again.ID); !errors.Is(err, ErrOrganisationNotFound) {
		t.Fatalf("the refused organisation exists anyway: %v", err)
	}

	for i := 0; i < 2; i++ {
		if err := os.InviteTeam(ctx, org1.ID, b); err != nil {
			t.Fatalf("InviteTeam (pass %d): %v", i+1, err)
		}
	}
	if err := os.InviteTeam(ctx, org1.ID, "no-such-team"); !errors.Is(err, ErrTeamNotFound) {
		t.Fatalf("inviting an unknown team: %v, want ErrTeamNotFound", err)
	}
	if err := os.InviteTeam(ctx, org1.ID, a); !errors.Is(err, ErrTeamInOrganisation) {
		t.Fatalf("inviting a team already in an organisation: %v, want ErrTeamInOrganisation", err)
	}
	if got := ids(os.InvitedTeams(ctx, org1.ID)); !slices.Equal(got, []string{b}) {
		t.Fatalf("invited = %v, want [%s]", got, b)
	}
	if got, _ := os.TeamInvitations(ctx, b); len(got) != 1 || got[0].ID != org1.ID {
		t.Fatalf("b's invitations = %+v, want org1", got)
	}
	if err := os.AcceptOrganisationInvite(ctx, org1.ID, c); !errors.Is(err, ErrOrganisationInviteNotFound) {
		t.Fatalf("joining uninvited: %v, want ErrOrganisationInviteNotFound", err)
	}
	if orgOf(c) != "" {
		t.Fatal("an uninvited team joined")
	}

	// b is invited by a second organisation too, and joining one drops both invites.
	org2 := Organisation{ID: "org2-" + stamp, Name: "Globex", CreatedAt: time.Now()}
	if err := os.CreateOrganisation(ctx, org2, c, other.ID); err != nil {
		t.Fatalf("CreateOrganisation org2: %v", err)
	}
	if err := os.InviteTeam(ctx, org2.ID, b); err != nil {
		t.Fatalf("InviteTeam org2: %v", err)
	}
	if err := os.AcceptOrganisationInvite(ctx, org1.ID, b); err != nil {
		t.Fatalf("AcceptOrganisationInvite: %v", err)
	}
	if orgOf(b) != org1.ID {
		t.Fatalf("team b is in %q after accepting, want %q", orgOf(b), org1.ID)
	}
	if got, _ := os.TeamInvitations(ctx, b); len(got) != 0 {
		t.Fatalf("b still has invitations %+v after joining", got)
	}
	if err := os.AcceptOrganisationInvite(ctx, org2.ID, b); !errors.Is(err, ErrOrganisationInviteNotFound) {
		t.Fatalf("the second invite survived the join: %v", err)
	}
	if got := ids(os.OrganisationTeams(ctx, org1.ID)); !slices.Contains(got, a) || !slices.Contains(got, b) || len(got) != 2 {
		t.Fatalf("org1 teams = %v, want a and b", got)
	}

	want := []string{a, b}
	slices.Sort(want)
	if got := shares(b); !slices.Equal(got, want) {
		t.Fatalf("teams sharing an organisation with b = %v, want %v", got, want)
	}
	if got := shares("no-such-team"); len(got) != 0 {
		t.Fatalf("an unknown team shares an organisation with %v", got)
	}
	if got := shares(); len(got) != 0 {
		t.Fatalf("no teams share an organisation with %v", got)
	}

	if err := os.LeaveOrganisation(ctx, b); err != nil {
		t.Fatalf("LeaveOrganisation: %v", err)
	}
	if orgOf(b) != "" {
		t.Fatal("team b is still in an organisation after leaving")
	}
	if got := shares(a); !slices.Equal(got, []string{a}) {
		t.Fatalf("after b left, a shares with %v, want only itself", got)
	}
	if err := os.LeaveOrganisation(ctx, "no-such-team"); !errors.Is(err, ErrTeamNotFound) {
		t.Fatalf("LeaveOrganisation on an unknown team: %v", err)
	}
}

func TestMemoryOrganisationContract(t *testing.T) {
	st := NewMemoryStore()
	organisationContract(t, st, st)
}
