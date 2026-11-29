// One table for the invite store's team scoping and its pending rule, driven over
// both implementations. A leak is not an error but a longer list, and a fixture that
// never wrote the other team's invites looks exactly like a working guard, so globex
// invites the same people to the same roles at the same minutes and only the team id
// separates the two lists. Memory walks its map and Postgres spells the same rules as
// a WHERE.
package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// inviteScopeStore is InviteStore plus the teams, users and groups the fixture
// needs to exist: team_invites.team_id references teams(id), and an accept writes
// team_members and group_members rows, whose keys only Postgres enforces.
type inviteScopeStore interface {
	InviteStore
	CreateTeam(ctx context.Context, t Team) error
	CreateUser(ctx context.Context, u User) error
	GetMembership(ctx context.Context, teamID, userID string) (TeamMember, error)
	CreateGroup(ctx context.Context, g Group) error
	DeleteGroup(ctx context.Context, id string) error
	GroupIDsForUser(ctx context.Context, teamID, userID string) ([]string, error)
}

// Whole seconds, because Postgres keeps TIMESTAMPTZ only to the microsecond.
var inviteBase = time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)

func inviteAt(m int) time.Time { return inviteBase.Add(time.Duration(m) * time.Minute) }

// inviteFixture pairs every acme invite with a globex one at the same minute, so
// dropping the team clause doubles each list rather than leaving it alone.
func inviteFixture() []TeamInvite {
	// Expiry is read against the database's own clock, so it is relative to the run.
	live := time.Now().Add(DefaultInviteTTL)
	return []TeamInvite{
		{ID: "ac-1", TeamID: "acme", Email: "ann@x.io", Role: RoleAdmin, TokenHash: "h-ac-1",
			CreatedAt: inviteAt(2), ExpiresAt: live},
		{ID: "ac-2", TeamID: "acme", Email: "raj@x.io", Role: RoleViewer, TokenHash: "h-ac-2",
			CreatedAt: inviteAt(1), ExpiresAt: live},
		// A day from expiry and still pending: the row a narrowed window drops silently.
		{ID: "ac-3", TeamID: "acme", Email: "sam@x.io", Role: RoleViewer, TokenHash: "h-ac-3",
			CreatedAt: inviteAt(0), ExpiresAt: time.Now().Add(24 * time.Hour)},
		// Newer than every pending row, so an expiry clause that went missing sorts it first.
		{ID: "ac-gone", TeamID: "acme", Email: "old@x.io", Role: RoleViewer, TokenHash: "h-ac-gone",
			CreatedAt: inviteAt(4), ExpiresAt: time.Now().Add(-time.Hour)},
		// Accepted below rather than stamped here, because CreateInvite refuses an invite that arrives already spent.
		{ID: "ac-taken", TeamID: "acme", Email: "had@x.io", Role: RoleViewer, TokenHash: "h-ac-taken",
			CreatedAt: inviteAt(3), ExpiresAt: live},
		// The emailed link is a second hash on the same row.
		{ID: "ac-mailed", TeamID: "acme", Email: "mo@x.io", Role: RoleEditor, TokenHash: "h-ac-mailed",
			MailTokenHash: "m-ac-mailed", CreatedAt: inviteAt(-1), ExpiresAt: live},

		{ID: "gx-1", TeamID: "globex", Email: "ann@x.io", Role: RoleAdmin, TokenHash: "h-gx-1",
			CreatedAt: inviteAt(2), ExpiresAt: live},
		{ID: "gx-2", TeamID: "globex", Email: "raj@x.io", Role: RoleViewer, TokenHash: "h-gx-2",
			CreatedAt: inviteAt(1), ExpiresAt: live},
	}
}

func mustCreateInvites(t *testing.T, s inviteScopeStore, invites ...TeamInvite) {
	t.Helper()
	for _, inv := range invites {
		if _, err := s.CreateInvite(context.Background(), inv); err != nil {
			t.Fatalf("CreateInvite(%s): %v", inv.ID, err)
		}
	}
}

func mustListInvites(t *testing.T, s inviteScopeStore, teamID string) []string {
	t.Helper()
	got, err := s.ListInvites(context.Background(), teamID)
	if err != nil {
		t.Fatalf("ListInvites(%q): %v", teamID, err)
	}
	out := make([]string, len(got))
	for i, inv := range got {
		out[i] = inv.ID
	}
	return out
}

func runInviteScope(t *testing.T, s inviteScopeStore) {
	t.Helper()
	ctx := context.Background()
	// A team per write leg, so the rows a leg moves cannot reach the read tables, and stark which stays empty.
	for _, id := range []string{"acme", "globex", "initech", "hooli", "umbrella", "stark"} {
		if err := s.CreateTeam(ctx, Team{ID: id, Name: id, CreatedAt: inviteBase}); err != nil {
			t.Fatalf("CreateTeam(%s): %v", id, err)
		}
	}
	for _, id := range []string{"u-had", "u-ann", "u-kim"} {
		if err := s.CreateUser(ctx, User{ID: id, Email: id + "@x.io"}); err != nil {
			t.Fatalf("CreateUser(%s): %v", id, err)
		}
	}
	mustCreateInvites(t, s, inviteFixture()...)
	if err := s.AcceptInvite(ctx, "h-ac-taken", "u-had", inviteAt(5)); err != nil {
		t.Fatalf("AcceptInvite while arranging the spent row: %v", err)
	}

	// Fatal and ahead of the subtests: subtests are independent, so a premise written as a case leaves the rest green in the run where it goes red.
	acmePending := []string{"ac-1", "ac-2", "ac-3", "ac-mailed"}
	if got := mustListInvites(t, s, "acme"); !slices.Equal(got, acmePending) {
		t.Fatalf("acme's own pending invites read back as %v, want %v; nothing below proves anything until they do", got, acmePending)
	}
	globexPending := []string{"gx-1", "gx-2"}
	if got := mustListInvites(t, s, "globex"); !slices.Equal(got, globexPending) {
		t.Fatalf("globex's pending invites read back as %v, want %v; without invites of theirs to leak, every scoping case below passes on an empty table", got, globexPending)
	}

	t.Run("CreateInvite", func(t *testing.T) {
		before := time.Now().Add(-time.Second)
		id, err := s.CreateInvite(ctx, TeamInvite{TeamID: "umbrella", Email: "new@x.io", Role: RoleViewer,
			TokenHash: "h-um-1", ExpiresAt: time.Now().Add(DefaultInviteTTL)})
		if err != nil {
			t.Fatalf("CreateInvite with a blank id: %v", err)
		}
		if id == "" {
			t.Fatal("CreateInvite allocated no id, so the revoke button has no handle on the invite it just sent")
		}
		if got := mustListInvites(t, s, "umbrella"); !slices.Equal(got, []string{id}) {
			t.Fatalf("umbrella's invites = %v, want [%s]; a create that returns an id and stores nothing is an invite link nobody can revoke", got, id)
		}
		inv, err := s.InviteByHash(ctx, "h-um-1")
		if err != nil {
			t.Fatalf("the invite that was just created does not resolve by its own hash: %v", err)
		}
		if inv.CreatedAt.Before(before) || inv.CreatedAt.After(time.Now().Add(time.Second)) {
			t.Fatalf("a zero CreatedAt was stored as %s, want a stamp from around now; an unstamped invite sorts below every real one and falls off the end of the list", inv.CreatedAt.UTC())
		}
		if inv.TeamID != "umbrella" || inv.Email != "new@x.io" || inv.Role != RoleViewer {
			t.Fatalf("the invite came back as %+v; team, email and role are what accept reads to decide which team the caller joins and as what", inv)
		}

		spent := inviteAt(9)
		if _, err := s.CreateInvite(ctx, TeamInvite{ID: "um-spent", TeamID: "umbrella", Email: "spent@x.io",
			Role: RoleViewer, TokenHash: "h-um-spent", ExpiresAt: time.Now().Add(DefaultInviteTTL), AcceptedAt: &spent}); !errors.Is(err, ErrInviteAcceptedAtCreation) {
			t.Fatalf("CreateInvite carrying an AcceptedAt = %v, want ErrInviteAcceptedAtCreation; the Postgres INSERT names no accepted_at and Memory stores the field as given, so an invite seeded this way is pending on one store and spent on the other", err)
		}
		// Both lists skip accepted invites, so only a delete can tell a refusal that wrote the row from one that did not.
		if err := s.DeleteInvite(ctx, "um-spent", "umbrella"); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("DeleteInvite still finds um-spent after the refusal (%v), so CreateInvite answered no and inserted it anyway", err)
		}
	})

	t.Run("ListInvites", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			teamID string
			want   []string
			why    string
		}{
			{"a team reads its own pending invites and nobody else's", "acme", acmePending,
				"globex invited the same two addresses to the same roles at the same minutes, and acme's own spent and expired rows are newer than every pending one, so this list is the team clause, the pending clauses and the newest-first order together"},
			{"the other team reads its own", "globex", globexPending,
				"absence is free on a table the other team never reached, so the guard is only proven by a list that could have been longer"},
			{"a team with no invites reads an empty list", "stark", nil,
				"a team clause that matched loosely would hand a team that has invited nobody somebody else's pending invites"},
			{"an unknown team reads an empty list", "no-such-team", nil,
				"a held team id is the whole input here, so an unknown one answering rows is a directory of every invite on the box"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := mustListInvites(t, s, tc.teamID); !slices.Equal(got, tc.want) {
					t.Fatalf("ListInvites(%q) = %v, want %v; %s", tc.teamID, got, tc.want, tc.why)
				}
			})
		}
	})

	t.Run("InviteByHash", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			hash string
			want string
			why  string
		}{
			{"a pending invite resolves", "h-ac-1", "ac-1",
				"this lookup is the accept endpoint's only input, so an invite that stops resolving is a link that cannot be redeemed at all"},
			{"a day from expiry still resolves", "h-ac-3", "ac-3",
				"a window narrowed anywhere short of the stored expiry retires live links early, and no refusal case here would notice"},
			{"another team's invite resolves on its own hash", "h-gx-1", "gx-1",
				"the token is the secret and the endpoint has no team yet, so scoping this lookup to a team would refuse every real redemption"},
			{"an accepted invite does not", "h-ac-taken", "",
				"the accepted_at clause is the whole replay guard: one emailed link would otherwise seat as many people as it reaches"},
			{"an expired invite does not", "h-ac-gone", "",
				"an expiry nobody reads is a seven-day link that lives forever"},
			{"an unknown hash does not", "h-nothing", "",
				"a miss that differs from the refusals above tells a guesser which hashes exist"},
			{"the empty hash does not", "", "",
				"a blank token is what an empty request body hashes past, and it must not match a row that stored nothing"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				inv, err := s.InviteByHash(ctx, tc.hash)
				if tc.want == "" {
					if !errors.Is(err, ErrInviteNotFound) {
						t.Fatalf("InviteByHash(%q) = %+v, %v, want ErrInviteNotFound; %s", tc.hash, inv, err, tc.why)
					}
					return
				}
				if err != nil {
					t.Fatalf("InviteByHash(%q): %v; %s", tc.hash, err, tc.why)
				}
				if inv.ID != tc.want {
					t.Fatalf("InviteByHash(%q) resolved to %s, want %s; %s", tc.hash, inv.ID, tc.want, tc.why)
				}
			})
		}
	})

	t.Run("DeleteInvite", func(t *testing.T) {
		live := time.Now().Add(DefaultInviteTTL)
		mustCreateInvites(t, s,
			TeamInvite{ID: "in-1", TeamID: "initech", Email: "ann@x.io", Role: RoleAdmin, TokenHash: "h-in-1",
				CreatedAt: inviteAt(2), ExpiresAt: live},
			TeamInvite{ID: "in-2", TeamID: "initech", Email: "raj@x.io", Role: RoleViewer, TokenHash: "h-in-2",
				CreatedAt: inviteAt(1), ExpiresAt: live})

		if err := s.DeleteInvite(ctx, "in-1", "acme"); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("DeleteInvite across teams = %v, want ErrInviteNotFound; a held invite id is the only thing between an admin of one team and another team's pending invites", err)
		}
		if err := s.DeleteInvite(ctx, "no-such-id", "initech"); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("DeleteInvite of a missing id = %v, want ErrInviteNotFound; a refusal that differs from not-found makes invite ids probeable", err)
		}
		if got := mustListInvites(t, s, "initech"); !slices.Equal(got, []string{"in-1", "in-2"}) {
			t.Fatalf("initech's invites = %v after two refusals, want both still there; a delete that answers ErrInviteNotFound and removes the row anyway is invisible to the error alone", got)
		}

		if err := s.DeleteInvite(ctx, "in-1", "initech"); err != nil {
			t.Fatalf("the owning team cannot revoke its own invite, so nothing above proves anything: %v", err)
		}
		if got := mustListInvites(t, s, "initech"); !slices.Equal(got, []string{"in-2"}) {
			t.Fatalf("initech's invites = %v after revoking in-1, want [in-2]; a revoke that reports success and leaves the link live is the whole point of the button", got)
		}
		if err := s.DeleteInvite(ctx, "in-1", "initech"); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("revoking in-1 twice = %v, want ErrInviteNotFound; a delete that reports success on an absent row hides the one that mattered", err)
		}
	})

	t.Run("AcceptInvite", func(t *testing.T) {
		mustCreateInvites(t, s,
			TeamInvite{ID: "hl-1", TeamID: "hooli", Email: "ann@x.io", Role: RoleAdmin, TokenHash: "h-hl-1",
				CreatedAt: inviteAt(1), ExpiresAt: time.Now().Add(DefaultInviteTTL)})
		for _, g := range []Group{
			{ID: "g-hl-squad", TeamID: "hooli", Name: "squad", Source: GroupSourceManual, CreatedAt: inviteBase},
			{ID: "g-hl-dir", TeamID: "hooli", Name: "dir", Source: GroupSourceIDP, IDPGroupID: "dir@hooli.io", SSORole: RoleEditor, CreatedAt: inviteBase},
			{ID: "g-st-squad", TeamID: "stark", Name: "squad", Source: GroupSourceManual, CreatedAt: inviteBase},
		} {
			if err := s.CreateGroup(ctx, g); err != nil {
				t.Fatalf("CreateGroup(%s): %v", g.ID, err)
			}
			if err := s.AddInviteToGroup(ctx, "hl-1", g.ID, inviteAt(2)); err != nil {
				t.Fatalf("AddInviteToGroup(hl-1, %s): %v", g.ID, err)
			}
		}

		if err := s.AcceptInvite(ctx, "h-nothing", "u-ann", inviteAt(6)); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("AcceptInvite on an unknown hash = %v, want ErrInviteNotFound", err)
		}
		if err := s.AcceptInvite(ctx, "", "u-ann", inviteAt(6)); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("AcceptInvite on the empty hash = %v, want ErrInviteNotFound; every invite written before the emailed link has no second hash to match it", err)
		}
		if err := s.AcceptInvite(ctx, "h-hl-1", "u-ann", inviteAt(6)); err != nil {
			t.Fatalf("a pending invite cannot be accepted, so nothing below proves anything: %v", err)
		}
		mem, err := s.GetMembership(ctx, "hooli", "u-ann")
		if err != nil || mem.Role != RoleAdmin {
			t.Fatalf("after the accept u-ann holds %+v (%v) on hooli, want admin; the invite was spent and seated nobody", mem, err)
		}
		if got, _ := s.GroupIDsForUser(ctx, "hooli", "u-ann"); !slices.Equal(got, []string{"g-hl-squad"}) {
			t.Fatalf("u-ann is in %v on hooli, want [g-hl-squad]; the group the invite waited in is where the owner put them, and a mapped group belongs to the directory", got)
		}
		if got, _ := s.GroupIDsForUser(ctx, "stark", "u-ann"); len(got) != 0 {
			t.Fatalf("u-ann is in %v on stark; an invite to hooli reached another team's group", got)
		}
		if _, err := s.InviteByHash(ctx, "h-hl-1"); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("the accepted link still resolves (%v), so it is still redeemable and the seat it took can be taken again", err)
		}
		if got := mustListInvites(t, s, "hooli"); len(got) != 0 {
			t.Fatalf("hooli's pending invites = %v after the accept, want none; an accepted invite left pending is a revoke button over a link nobody can use", got)
		}
		// A second accept must refuse, as the UPDATE's own clause does.
		if err := s.AcceptInvite(ctx, "h-hl-1", "u-kim", inviteAt(7)); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("accepting the same link twice = %v, want ErrInviteNotFound; a store that says yes twice reports a fresh seat for a link that was already spent", err)
		}
		if _, err := s.GetMembership(ctx, "hooli", "u-kim"); !errors.Is(err, ErrMemberNotFound) {
			t.Fatalf("the refused second accept seated u-kim anyway (%v)", err)
		}
		if err := s.AcceptInvite(ctx, "h-ac-gone", "u-kim", inviteAt(7)); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("accepting an expired invite = %v, want ErrInviteNotFound; InviteByHash refusing it is not enough when the accept comes a moment later", err)
		}
	})

	t.Run("GroupInvites", func(t *testing.T) {
		live := time.Now().Add(DefaultInviteTTL)
		mustCreateInvites(t, s,
			TeamInvite{ID: "st-1", TeamID: "stark", Email: "pep@x.io", Role: RoleViewer, TokenHash: "h-st-1", CreatedAt: inviteAt(1), ExpiresAt: live},
			TeamInvite{ID: "st-2", TeamID: "stark", Email: "hap@x.io", Role: RoleViewer, TokenHash: "h-st-2", CreatedAt: inviteAt(2), ExpiresAt: live},
			TeamInvite{ID: "st-old", TeamID: "stark", Email: "old@x.io", Role: RoleViewer, TokenHash: "h-st-old", CreatedAt: inviteAt(3), ExpiresAt: time.Now().Add(-time.Hour)},
		)
		if err := s.CreateGroup(ctx, Group{ID: "g-st-ops", TeamID: "stark", Name: "ops", Source: GroupSourceManual, CreatedAt: inviteBase}); err != nil {
			t.Fatalf("CreateGroup: %v", err)
		}
		for _, id := range []string{"st-1", "st-2", "st-old", "st-1"} {
			if err := s.AddInviteToGroup(ctx, id, "g-st-ops", inviteAt(4)); err != nil {
				t.Fatalf("AddInviteToGroup(%s), which is idempotent: %v", id, err)
			}
		}
		if err := s.AddInviteToGroup(ctx, "no-such-invite", "g-st-ops", inviteAt(4)); !errors.Is(err, ErrInviteNotFound) {
			t.Fatalf("AddInviteToGroup on a missing invite = %v, want ErrInviteNotFound", err)
		}
		if err := s.AddInviteToGroup(ctx, "st-1", "no-such-group", inviteAt(4)); !errors.Is(err, ErrGroupNotFound) {
			t.Fatalf("AddInviteToGroup on a missing group = %v, want ErrGroupNotFound", err)
		}
		waiting := func() []string {
			t.Helper()
			got, err := s.ListGroupInvites(ctx, "g-st-ops")
			if err != nil {
				t.Fatalf("ListGroupInvites: %v", err)
			}
			ids := []string{}
			for _, inv := range got {
				ids = append(ids, inv.ID)
			}
			return ids
		}
		if got := waiting(); !slices.Equal(got, []string{"st-1", "st-2"}) {
			t.Fatalf("g-st-ops waits on %v, want [st-1 st-2]; an expired invite can never be accepted, so it is not pending anywhere", got)
		}
		if err := s.RemoveInviteFromGroup(ctx, "st-2", "g-st-ops"); err != nil {
			t.Fatalf("RemoveInviteFromGroup: %v", err)
		}
		if err := s.DeleteInvite(ctx, "st-1", "stark"); err != nil {
			t.Fatalf("DeleteInvite: %v", err)
		}
		if got := waiting(); len(got) != 0 {
			t.Fatalf("g-st-ops still waits on %v after one removal and one revoke", got)
		}
		if err := s.AddInviteToGroup(ctx, "st-2", "g-st-ops", inviteAt(5)); err != nil {
			t.Fatalf("AddInviteToGroup(st-2) again: %v", err)
		}
		if err := s.DeleteGroup(ctx, "g-st-ops"); err != nil {
			t.Fatalf("DeleteGroup: %v", err)
		}
		if got, _ := s.ListGroupInvites(ctx, "g-st-ops"); len(got) != 0 {
			t.Fatalf("a deleted group still has %v waiting in it", got)
		}
	})
}

// The memory half of the table, in `go test ./auth/...` with no tag.
func TestMemoryInviteScope(t *testing.T) {
	runInviteScope(t, NewMemoryStore())
}
