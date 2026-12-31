// The reconcile, against a fake directory. Every clause here is one somebody
// loses access over if it is wrong, so the fixture is a team with two mapped
// Google groups at different roles, one manual group nothing should touch, and an
// owner who is in neither.
package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
)

// fakeDirectory answers with whatever the test says this address is in.
type fakeDirectory struct {
	groups map[string][]string
	err    error
	calls  *int
}

func (f fakeDirectory) GroupsFor(_ context.Context, _, email string) ([]string, error) {
	if f.calls != nil {
		*f.calls++
	}
	return f.groups[email], f.err
}

// memberRole reads the row back, since a SyncResult reporting a role change says nothing about the store.
func memberRole(t *testing.T, st *MemoryStore, teamID, userID string) authz.Role {
	t.Helper()
	m, err := st.GetMembership(context.Background(), teamID, userID)
	if err != nil {
		t.Fatalf("membership for %s: %v", userID, err)
	}
	return m.Role
}

type syncFixture struct {
	st              *MemoryStore
	team            string
	platform, sales string
	manual          string
}

func newSyncFixture(t *testing.T) syncFixture {
	t.Helper()
	ctx := context.Background()
	st := NewMemoryStore()
	f := syncFixture{st: st, team: "acme", platform: "g-platform", sales: "g-sales", manual: "g-manual"}
	if err := st.CreateTeam(ctx, Team{ID: f.team, Name: "Acme"}); err != nil {
		t.Fatalf("team: %v", err)
	}
	for _, g := range []Group{
		{ID: f.platform, TeamID: f.team, Name: "Platform", Source: GroupSourceIDP, IDPGroupID: "platform@acme.co.uk", SSORole: RoleEditor},
		{ID: f.sales, TeamID: f.team, Name: "Sales", Source: GroupSourceIDP, IDPGroupID: "sales@acme.co.uk", SSORole: RoleAdmin},
		{ID: f.manual, TeamID: f.team, Name: "Hand picked"},
	} {
		if err := st.CreateGroup(ctx, g); err != nil {
			t.Fatalf("group %s: %v", g.Name, err)
		}
	}
	// An owner nobody's directory knows about, so the exemption has something to protect.
	if err := st.AddMember(ctx, TeamMember{TeamID: f.team, UserID: "tim", Role: RoleOwner}); err != nil {
		t.Fatalf("owner: %v", err)
	}
	return f
}

func noRevoke(string, string) error { return nil }

func TestSyncMembershipFollowsTheDirectory(t *testing.T) {
	ctx := context.Background()
	f := newSyncFixture(t)
	dir := fakeDirectory{groups: map[string][]string{
		"alice@acme.co.uk": {"platform@acme.co.uk"},
	}}

	got, err := SyncMembership(ctx, f.st, dir, SSOConnection{TeamID: f.team}, f.team, "alice", "acme.co.uk", "alice@acme.co.uk", noRevoke)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if got.Role != RoleEditor {
		t.Fatalf("one mapped group at editor gave role %q", got.Role)
	}
	if !slices.Contains(got.Joined, f.platform) {
		t.Fatalf("alice did not join the group her directory puts her in: %+v", got)
	}
	ids, _ := f.st.GroupIDsForUser(ctx, f.team, "alice")
	if !slices.Contains(ids, f.platform) {
		t.Fatalf("the group_members row was not written: %v", ids)
	}
	mem, err := f.st.GetMembership(ctx, f.team, "alice")
	if err != nil {
		t.Fatalf("membership: %v", err)
	}
	if mem.CreatedAt.IsZero() {
		t.Fatal("she joined on the first of January year one, which migration 0071 exists to clean up after")
	}

	// Running it again with nothing changed writes nothing.
	again, err := SyncMembership(ctx, f.st, dir, SSOConnection{TeamID: f.team}, f.team, "alice", "acme.co.uk", "alice@acme.co.uk", noRevoke)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if len(again.Joined) != 0 || len(again.Left) != 0 || again.Removed {
		t.Fatalf("an unchanged directory still moved somebody: %+v", again)
	}
}

func TestSyncMembershipTakesTheHigherRole(t *testing.T) {
	ctx := context.Background()
	f := newSyncFixture(t)
	dir := fakeDirectory{groups: map[string][]string{
		"bob@acme.co.uk": {"platform@acme.co.uk", "sales@acme.co.uk"},
	}}
	got, err := SyncMembership(ctx, f.st, dir, SSOConnection{TeamID: f.team}, f.team, "bob", "acme.co.uk", "bob@acme.co.uk", noRevoke)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if got.Role != RoleAdmin {
		t.Fatalf("editor and admin together gave %q, so the lower one won", got.Role)
	}
}

func TestSyncMembershipRemovesSomebodyTheDirectoryDropped(t *testing.T) {
	ctx := context.Background()
	f := newSyncFixture(t)
	inGroup := fakeDirectory{groups: map[string][]string{"carol@acme.co.uk": {"platform@acme.co.uk"}}}
	if _, err := SyncMembership(ctx, f.st, inGroup, SSOConnection{TeamID: f.team}, f.team, "carol", "acme.co.uk", "carol@acme.co.uk", noRevoke); err != nil {
		t.Fatalf("seed sync: %v", err)
	}
	// Somebody put her in a manual group too, which a sync leaves alone while she keeps her seat.
	if err := f.st.AddGroupMember(ctx, GroupMember{GroupID: f.manual, UserID: "carol"}); err != nil {
		t.Fatalf("manual group: %v", err)
	}
	if _, err := SyncMembership(ctx, f.st, inGroup, SSOConnection{TeamID: f.team}, f.team, "carol", "acme.co.uk", "carol@acme.co.uk", noRevoke); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if ids, _ := f.st.GroupIDsForUser(ctx, f.team, "carol"); !slices.Contains(ids, f.manual) {
		t.Fatalf("the sync deleted a manual group membership it does not own: %v", ids)
	}

	got, err := SyncMembership(ctx, f.st, fakeDirectory{}, SSOConnection{TeamID: f.team}, f.team, "carol", "acme.co.uk", "carol@acme.co.uk", noRevoke)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if !got.Removed {
		t.Fatalf("carol left every mapped group and kept her seat: %+v", got)
	}
	ids, _ := f.st.GroupIDsForUser(ctx, f.team, "carol")
	if len(ids) != 0 {
		t.Fatalf("she left the team and kept places in its groups: %v", ids)
	}
}

func TestSyncMembershipNeverRemovesAnOwner(t *testing.T) {
	ctx := context.Background()
	f := newSyncFixture(t)
	// tim is the owner and is in no mapped group, which is the state that would delete him.
	got, err := SyncMembership(ctx, f.st, fakeDirectory{}, SSOConnection{TeamID: f.team}, f.team, "tim", "acme.co.uk", "tim@acme.co.uk", noRevoke)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if got.Removed {
		t.Fatal("the sync removed the owner who configured it, which is the lockout the exemption exists to stop")
	}
	if !got.Exempted || got.Role != RoleOwner {
		t.Fatalf("the owner came back as %+v", got)
	}
	members, _ := f.st.ListMembers(ctx, f.team)
	var still bool
	for _, m := range members {
		if m.UserID == "tim" && m.Role == RoleOwner {
			still = true
		}
	}
	if !still {
		t.Fatal("tim is no longer an owner of his own team")
	}
}

func TestSyncMembershipReportsADirectoryFailureRatherThanEmptying(t *testing.T) {
	ctx := context.Background()
	f := newSyncFixture(t)
	seed := fakeDirectory{groups: map[string][]string{"dave@acme.co.uk": {"platform@acme.co.uk"}}}
	if _, err := SyncMembership(ctx, f.st, seed, SSOConnection{TeamID: f.team}, f.team, "dave", "acme.co.uk", "dave@acme.co.uk", noRevoke); err != nil {
		t.Fatalf("seed sync: %v", err)
	}
	// A directory that errors must not read as a directory that returned nobody.
	boom := errors.New("google: 503")
	if _, err := SyncMembership(ctx, f.st, fakeDirectory{err: boom}, SSOConnection{TeamID: f.team}, f.team, "dave", "acme.co.uk", "dave@acme.co.uk", noRevoke); !errors.Is(err, boom) {
		t.Fatalf("a failed directory call answered %v", err)
	}
	members, _ := f.st.ListMembers(ctx, f.team)
	var still bool
	for _, m := range members {
		if m.UserID == "dave" {
			still = true
		}
	}
	if !still {
		t.Fatal("a Google outage emptied the team, which is the worst thing this code could do")
	}
}

func TestSyncMembershipMovesAnExistingMemberToTheirNewRole(t *testing.T) {
	ctx := context.Background()
	f := newSyncFixture(t)
	inSales := fakeDirectory{groups: map[string][]string{"erin@acme.co.uk": {"sales@acme.co.uk"}}}
	if _, err := SyncMembership(ctx, f.st, inSales, SSOConnection{TeamID: f.team}, f.team, "erin", "acme.co.uk", "erin@acme.co.uk", noRevoke); err != nil {
		t.Fatalf("seed sync: %v", err)
	}
	if got := memberRole(t, f.st, f.team, "erin"); got != RoleAdmin {
		t.Fatalf("the seed sync put erin in at %q rather than admin", got)
	}

	// Sales to Platform is admin down to editor, and an add that conflicts would leave her an admin forever.
	inPlatform := fakeDirectory{groups: map[string][]string{"erin@acme.co.uk": {"platform@acme.co.uk"}}}
	got, err := SyncMembership(ctx, f.st, inPlatform, SSOConnection{TeamID: f.team}, f.team, "erin", "acme.co.uk", "erin@acme.co.uk", noRevoke)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if got.Role != RoleEditor {
		t.Fatalf("the move to an editor group reported %q", got.Role)
	}
	if stored := memberRole(t, f.st, f.team, "erin"); stored != RoleEditor {
		t.Fatalf("she was moved to an editor group and the team still has her as %q", stored)
	}
}

func TestSyncMembershipLeavesATeamWithNothingMappedAlone(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	if err := st.CreateTeam(ctx, Team{ID: "beta", Name: "Beta"}); err != nil {
		t.Fatalf("team: %v", err)
	}
	// The team has an admin subject and a group, but nobody has mapped a Google group to it yet.
	if err := st.CreateGroup(ctx, Group{ID: "b-manual", TeamID: "beta", Name: "Hand picked"}); err != nil {
		t.Fatalf("group: %v", err)
	}
	for _, m := range []TeamMember{
		{TeamID: "beta", UserID: "tim", Role: RoleOwner, CreatedAt: time.Now()},
		{TeamID: "beta", UserID: "frank", Role: RoleEditor, CreatedAt: time.Now()},
	} {
		if err := st.AddMember(ctx, m); err != nil {
			t.Fatalf("member %s: %v", m.UserID, err)
		}
	}

	calls := 0
	got, err := SyncMembership(ctx, st, fakeDirectory{calls: &calls}, SSOConnection{TeamID: "beta"}, "beta", "frank", "acme.co.uk", "frank@acme.co.uk", noRevoke)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if !got.Unmapped {
		t.Fatalf("a team with no mapping came back as an ordinary reconcile: %+v", got)
	}
	if got.Removed {
		t.Fatalf("an invited editor was removed before anyone mapped a Google group: %+v", got)
	}
	if calls != 0 {
		t.Fatalf("the directory was called %d times for a team with nothing to reconcile against", calls)
	}
	if role := memberRole(t, st, "beta", "frank"); role != RoleEditor {
		t.Fatalf("frank joined by invite and the sync left him as %q", role)
	}
}

// A person the directory puts in a team for the first time lands there at sign-in; a later role change does not move them again.
func TestSyncMembershipDefaultsToTheTeamOnlyOnJoin(t *testing.T) {
	ctx := context.Background()
	f := newSyncFixture(t)
	if err := f.st.CreateUser(ctx, User{ID: "alice", Email: "alice@acme.co.uk"}); err != nil {
		t.Fatalf("user: %v", err)
	}
	if err := f.st.SetDefaultTeam(ctx, "alice", "alice"); err != nil {
		t.Fatalf("default: %v", err)
	}
	dir := fakeDirectory{groups: map[string][]string{"alice@acme.co.uk": {"platform@acme.co.uk"}}}
	sync := func() {
		t.Helper()
		if _, err := SyncMembership(ctx, f.st, dir, SSOConnection{TeamID: f.team}, f.team, "alice", "acme.co.uk", "alice@acme.co.uk", noRevoke); err != nil {
			t.Fatalf("sync: %v", err)
		}
	}
	defaultOf := func() string {
		t.Helper()
		u, err := f.st.UserByID(ctx, "alice")
		if err != nil || u.DefaultTeamID == nil {
			t.Fatalf("user: %v %v", u, err)
		}
		return *u.DefaultTeamID
	}
	sync()
	if got := defaultOf(); got != f.team {
		t.Fatalf("a new join left the default at %q, want %q", got, f.team)
	}

	// She switches back to her own team on purpose; a role change from the directory must not undo that.
	if err := f.st.SetDefaultTeam(ctx, "alice", "alice"); err != nil {
		t.Fatalf("default: %v", err)
	}
	dir.groups["alice@acme.co.uk"] = []string{"sales@acme.co.uk"}
	sync()
	if memberRole(t, f.st, f.team, "alice") != RoleAdmin {
		t.Fatal("the role change did not apply")
	}
	if got := defaultOf(); got != "alice" {
		t.Fatalf("a role change moved the default to %q", got)
	}
}
