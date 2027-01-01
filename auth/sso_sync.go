// Reconciling one person's team and group membership against the directory.
// Google puts no groups in the ID token, so this is what the second call is for.
// A dagweave group with source 'idp' and an idp_group_id is the mapping, and
// sso_role on it is what a member of that Google group gets in the team.
// Somebody in no mapped group is not in the team, with two exceptions: an owner
// is never removed by a sync, and a team with nothing mapped is left alone.
package auth

import (
	"context"
	"errors"
	"time"

	"github.com/dagweave/dagweave/authz"
)

// GroupDirectory is the seam over whatever can say which groups an address is in.
// The real one calls Google's Admin SDK; tests supply a fake, since the real one
// needs a Workspace super admin to have granted domain-wide delegation first.
type GroupDirectory interface {
	GroupsFor(ctx context.Context, domain, email string) ([]string, error)
}

// SyncResult says what changed, so a caller can log it and a test can assert on it rather than on the store.
type SyncResult struct {
	Role     authz.Role
	Joined   []string
	Left     []string
	Removed  bool
	Exempted bool
	Unmapped bool
}

// SyncStore is the slice of the store a reconcile touches.
type SyncStore interface {
	MappedGroupStore
	GroupIDsForUser(ctx context.Context, teamID, userID string) ([]string, error)
	AddGroupMember(ctx context.Context, m GroupMember) error
	RemoveGroupMember(ctx context.Context, groupID, userID string) error
	ListMembers(ctx context.Context, teamID string) ([]TeamMember, error)
	AddMember(ctx context.Context, m TeamMember) error
	UpdateMemberRole(ctx context.Context, teamID, userID string, role authz.Role) error
	RemoveMemberByOther(ctx context.Context, teamID, userID string) error
	UserByID(ctx context.Context, id string) (User, error)
	SetDefaultTeam(ctx context.Context, userID, teamID string) error
}

// Both stores satisfy SyncStore. Nothing 404s without it, the sync just stops: a
// removal in the directory does not propagate, and the group grants it should
// have taken away stay where they are.
var (
	_ SyncStore = (*MemoryStore)(nil)
	_ SyncStore = (*PostgresStore)(nil)
)

// DefaultToNewTeam makes a team the one a user lands in when they are added to it
// and have not chosen another: their default is still unset or their own personal team.
func DefaultToNewTeam(ctx context.Context, st interface {
	SetDefaultTeam(ctx context.Context, userID, teamID string) error
}, u User, teamID string) error {
	if u.DefaultTeamID != nil && *u.DefaultTeamID != "" && *u.DefaultTeamID != u.ID {
		return nil
	}
	return st.SetDefaultTeam(ctx, u.ID, teamID)
}

func defaultToNewTeamByID(ctx context.Context, st SyncStore, userID, teamID string) error {
	u, err := st.UserByID(ctx, userID)
	if errors.Is(err, ErrUserNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return DefaultToNewTeam(ctx, st, u, teamID)
}

// roleRank orders the coarse roles so the highest of two mapped groups wins.
// RoleNone is a real input here: an unmapped group carries no role and ranks 0.
func roleRank(role authz.Role) int {
	switch role {
	case RoleOwner:
		return 4
	case RoleAdmin:
		return 3
	case RoleEditor:
		return 2
	case RoleViewer:
		return 1
	}
	return 0
}

// SyncMembership brings one user's membership of one team into line with the
// directory that conn, the connection in force for the team, signs in through.
// Safe to call on every stale request: with nothing to change it
// writes nothing. revoke deletes their shares and machines before the membership
// goes; if it fails the member stays, so the next sync tries again.
func SyncMembership(ctx context.Context, st SyncStore, dir GroupDirectory, conn SSOConnection, teamID, userID, domain, email string, revoke func(teamID, userID string) error) (SyncResult, error) {
	var out SyncResult
	groups, err := MappedGroups(ctx, st, conn, teamID)
	if err != nil {
		return out, err
	}
	// The team and its organisation can each map one directory group.
	mapped := map[string][]Group{}
	idpGroup := map[string]bool{}
	for _, g := range groups {
		mapped[g.IDPGroupID] = append(mapped[g.IDPGroupID], g)
		idpGroup[g.ID] = true
	}
	// A team with nothing mapped yet has no directory to be absent from, and reconciling it would delete everyone who joined by invite.
	if len(mapped) == 0 {
		out.Unmapped = true
		return out, nil
	}

	theirs, err := dir.GroupsFor(ctx, domain, email)
	if err != nil {
		return out, err
	}
	want := map[string]bool{}
	for _, name := range theirs {
		gs, ok := mapped[NormalizeDomain(name)]
		if !ok {
			gs = mapped[name]
		}
		for _, g := range gs {
			want[g.ID] = true
			if roleRank(g.SSORole) > roleRank(out.Role) {
				out.Role = g.SSORole
			}
		}
	}

	have, err := st.GroupIDsForUser(ctx, teamID, userID)
	if err != nil {
		return out, err
	}
	held := map[string]bool{}
	for _, id := range have {
		held[id] = true
	}
	for id := range want {
		if !held[id] {
			if err := st.AddGroupMember(ctx, GroupMember{GroupID: id, UserID: userID}); err != nil {
				return out, err
			}
			out.Joined = append(out.Joined, id)
		}
	}
	// Only directory groups are reconciled; a manual group is somebody's own decision.
	for id := range held {
		if idpGroup[id] && !want[id] {
			if err := st.RemoveGroupMember(ctx, id, userID); err != nil {
				return out, err
			}
			out.Left = append(out.Left, id)
		}
	}

	members, err := st.ListMembers(ctx, teamID)
	if err != nil {
		return out, err
	}
	var current authz.Role
	owners := 0
	for _, m := range members {
		if m.Role == RoleOwner {
			owners++
		}
		if m.UserID == userID {
			current = m.Role
		}
	}
	// An owner is managed by hand: a sync neither removes nor demotes one.
	if current == RoleOwner {
		out.Role, out.Exempted = RoleOwner, true
		return out, nil
	}
	if out.Role != RoleNone {
		if out.Role != current {
			var err error
			if current == RoleNone {
				err = st.AddMember(ctx, TeamMember{TeamID: teamID, UserID: userID, Role: out.Role, CreatedAt: time.Now()})
				if err == nil {
					err = defaultToNewTeamByID(ctx, st, userID, teamID)
				}
			} else {
				// AddMember is ON CONFLICT DO NOTHING, so an existing member's role only moves through the update.
				err = st.UpdateMemberRole(ctx, teamID, userID, out.Role)
			}
			if err != nil {
				return out, err
			}
		}
		return out, nil
	}
	// In no mapped group and not an owner: not in the team.
	if current != RoleNone && owners > 0 {
		if err := revoke(teamID, userID); err != nil {
			return out, err
		}
		if err := st.RemoveMemberByOther(ctx, teamID, userID); err != nil {
			return out, err
		}
		out.Removed = true
	}
	return out, nil
}
