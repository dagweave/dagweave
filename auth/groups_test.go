// Store-agnostic contract for GroupStore plus the tuple-subject projection, run
// here against MemoryStore and in groups_postgres_test.go against a live database.
// The same helpers cover both so the two backends cannot drift.
package auth

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
)

// groupStoreCRUD is the shared contract: create, rename, membership, reverse lookup, delete.
func groupStoreCRUD(t *testing.T, ts TeamStore, gs GroupStore, st Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	uniq := now.Format("150405.000000")
	teamID := "team-" + uniq
	userID := "user-" + uniq

	if err := ts.CreateTeam(ctx, Team{ID: teamID, Name: "acme", CreatedAt: now}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if err := st.CreateUser(ctx, User{ID: userID, Email: userID + "@example.com", CreatedAt: now}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	g := Group{ID: "g-" + uniq, TeamID: teamID, Name: "data", Source: GroupSourceManual, CreatedAt: now}
	if err := gs.CreateGroup(ctx, g); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := gs.CreateGroup(ctx, Group{ID: g.ID + "-dup", TeamID: teamID, Name: "data", Source: GroupSourceManual, CreatedAt: now}); err != ErrGroupExists {
		t.Fatalf("duplicate name = %v, want ErrGroupExists", err)
	}

	got, err := gs.GetGroup(ctx, g.ID)
	if err != nil || got.Name != "data" || got.Source != GroupSourceManual {
		t.Fatalf("GetGroup = %+v, %v", got, err)
	}
	if _, err := gs.GetGroup(ctx, "nope"); err != ErrGroupNotFound {
		t.Fatalf("GetGroup(nope) = %v, want ErrGroupNotFound", err)
	}

	if err := gs.RenameGroup(ctx, g.ID, "data platform"); err != nil {
		t.Fatalf("RenameGroup: %v", err)
	}
	list, err := gs.ListGroups(ctx, teamID)
	if err != nil || len(list) != 1 || list[0].Name != "data platform" {
		t.Fatalf("ListGroups = %+v, %v", list, err)
	}

	if err := gs.AddGroupMember(ctx, GroupMember{GroupID: g.ID, UserID: userID, CreatedAt: now}); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	// Adding twice is a no-op, matching AddMember.
	if err := gs.AddGroupMember(ctx, GroupMember{GroupID: g.ID, UserID: userID, CreatedAt: now}); err != nil {
		t.Fatalf("AddGroupMember (repeat): %v", err)
	}
	members, err := gs.ListGroupMembers(ctx, g.ID)
	if err != nil || len(members) != 1 || members[0].UserID != userID {
		t.Fatalf("ListGroupMembers = %+v, %v", members, err)
	}
	ids, err := gs.GroupIDsForUser(ctx, teamID, userID)
	if err != nil || len(ids) != 1 || ids[0] != g.ID {
		t.Fatalf("GroupIDsForUser = %v, %v", ids, err)
	}
	// Another team's view of the same user sees none of its groups.
	if ids, err := gs.GroupIDsForUser(ctx, "other-team", userID); err != nil || len(ids) != 0 {
		t.Fatalf("GroupIDsForUser(other team) = %v, %v; want empty", ids, err)
	}

	if err := gs.RemoveGroupMember(ctx, g.ID, userID); err != nil {
		t.Fatalf("RemoveGroupMember: %v", err)
	}
	if ids, _ := gs.GroupIDsForUser(ctx, teamID, userID); len(ids) != 0 {
		t.Fatalf("groups after removal = %v, want empty", ids)
	}
	if err := gs.DeleteGroup(ctx, g.ID); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	if err := gs.DeleteGroup(ctx, g.ID); err != ErrGroupNotFound {
		t.Fatalf("DeleteGroup (repeat) = %v, want ErrGroupNotFound", err)
	}
}

// A group tuple and a user tuple are separate rows, and a user grant survives a group revoke untouched.
func tupleSubjectKinds(t *testing.T, tuples authz.TupleStore) {
	t.Helper()
	ctx := context.Background()
	obj := authz.Object{Type: "workflow", ID: "wf-" + t.Name()}
	user := authz.Subject{UserID: "u-" + t.Name()}
	group := authz.Subject{GroupID: "g-" + t.Name()}

	if err := tuples.Put(ctx, obj, "editor", user); err != nil {
		t.Fatalf("Put user: %v", err)
	}
	if ok, err := tuples.Has(ctx, obj, "editor", user); err != nil || !ok {
		t.Fatalf("Has user = %v, %v; want true", ok, err)
	}
	// A group is a different subject even under the same relation.
	if ok, err := tuples.Has(ctx, obj, "editor", group); err != nil || ok {
		t.Fatalf("Has group before granting = %v, %v; want false", ok, err)
	}

	if err := tuples.Put(ctx, obj, "runner", group); err != nil {
		t.Fatalf("Put group: %v", err)
	}
	grants, err := tuples.ListForObject(ctx, obj)
	if err != nil {
		t.Fatalf("ListForObject: %v", err)
	}
	var sawUser, sawGroup bool
	for _, g := range grants {
		switch {
		case g.UserID == user.UserID && g.Relation == "editor" && g.GroupID == "":
			sawUser = true
		case g.GroupID == group.GroupID && g.Relation == "runner" && g.UserID == "":
			sawGroup = true
		}
	}
	if !sawUser || !sawGroup {
		t.Fatalf("ListForObject = %+v; want both the user editor and the group runner", grants)
	}

	// The reverse lookup stays subject-scoped: each side sees only its own row.
	userPairs, err := tuples.ListForSubject(ctx, user, "workflow")
	if err != nil || len(userPairs) != 1 || userPairs[0].Relation != "editor" {
		t.Fatalf("ListForSubject(user) = %+v, %v", userPairs, err)
	}
	groupPairs, err := tuples.ListForSubject(ctx, group, "workflow")
	if err != nil || len(groupPairs) != 1 || groupPairs[0].Relation != "runner" {
		t.Fatalf("ListForSubject(group) = %+v, %v", groupPairs, err)
	}

	// Revoking the group leaves the user grant exactly where it was.
	if err := tuples.Delete(ctx, obj, "runner", group); err != nil {
		t.Fatalf("Delete group: %v", err)
	}
	if ok, err := tuples.Has(ctx, obj, "editor", user); err != nil || !ok {
		t.Fatalf("user grant after group revoke = %v, %v; want true", ok, err)
	}
}

// A deleted group takes every grant naming it, and nobody else's.
func groupDeleteDropsGrants(t *testing.T, ts TeamStore, gs GroupStore, tuples authz.TupleStore) {
	t.Helper()
	ctx := context.Background()
	if err := ts.CreateTeam(ctx, Team{ID: "t-drop", Name: "drop", CreatedAt: time.Now()}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	for _, id := range []string{"g-gone", "g-kept"} {
		if err := gs.CreateGroup(ctx, Group{ID: id, TeamID: "t-drop", Name: id, Source: GroupSourceManual, CreatedAt: time.Now()}); err != nil {
			t.Fatalf("CreateGroup %s: %v", id, err)
		}
	}
	objs := []authz.Object{{Type: "workflow", ID: "wf-drop"}, {Type: "connector", ID: "conn-drop"}}
	for _, obj := range objs {
		for _, sub := range []authz.Subject{{GroupID: "g-gone"}, {GroupID: "g-kept"}, {UserID: "g-gone"}} {
			if err := tuples.Put(ctx, obj, "runner", sub); err != nil {
				t.Fatalf("Put: %v", err)
			}
		}
	}
	if err := gs.DeleteGroup(ctx, "g-gone"); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	for _, obj := range objs {
		grants, err := tuples.ListForObject(ctx, obj)
		if err != nil || len(grants) != 2 {
			t.Fatalf("%s grants after delete = %+v, %v; want the other group's and the user's", obj.Type, grants, err)
		}
		for _, g := range grants {
			if g.GroupID == "g-gone" {
				t.Fatalf("%s still grants the deleted group: %+v", obj.Type, grants)
			}
		}
	}
}

func TestMemoryDeleteGroupDropsGrants(t *testing.T) {
	st := NewMemoryStore()
	groupDeleteDropsGrants(t, st, st, st)
}

func TestMemoryGroupStoreCRUD(t *testing.T) {
	st := NewMemoryStore()
	groupStoreCRUD(t, st, st, st)
}

func TestMemoryTupleSubjectKinds(t *testing.T) {
	tupleSubjectKinds(t, NewMemoryStore())
}

// Two roles of one team, and the same role of two teams, are separate rows that read back
// as what was written. Taking one away leaves the others.
func tupleRoleSubjects(t *testing.T, tuples authz.TupleStore) {
	t.Helper()
	ctx := context.Background()
	obj := authz.Object{Type: "namespace", ID: "ns-" + t.Name()}
	editors := authz.Subject{TeamID: "t1", Role: authz.RoleEditor}
	owners := authz.Subject{TeamID: "t1", Role: authz.RoleOwner}
	elsewhere := authz.Subject{TeamID: "t2", Role: authz.RoleEditor}
	has := func(sub authz.Subject) bool {
		t.Helper()
		ok, err := tuples.Has(ctx, obj, "dispatcher", sub)
		if err != nil {
			t.Fatalf("Has %+v: %v", sub, err)
		}
		return ok
	}
	// Twice, because granting what is already granted is not an error.
	for range 2 {
		if err := tuples.Put(ctx, obj, "dispatcher", editors); err != nil {
			t.Fatalf("Put editors: %v", err)
		}
	}
	if !has(editors) || has(owners) || has(elsewhere) || has(authz.Subject{UserID: "t1"}) {
		t.Fatalf("one team's editor row answers for somebody else")
	}
	if err := tuples.Put(ctx, obj, "dispatcher", owners); err != nil {
		t.Fatalf("Put owners: %v", err)
	}
	grants, err := tuples.ListForObject(ctx, obj)
	want := authz.Grantee{TeamID: "t1", Role: authz.RoleEditor, Relation: "dispatcher"}
	if err != nil || len(grants) != 2 || !slices.Contains(grants, want) {
		t.Fatalf("ListForObject = %+v, %v; want both roles, one of them %+v", grants, err, want)
	}
	if pairs, err := tuples.ListForSubject(ctx, editors, "namespace"); err != nil || len(pairs) != 1 {
		t.Fatalf("ListForSubject(editors) = %+v, %v; want its own row only", pairs, err)
	}
	if err := tuples.Delete(ctx, obj, "dispatcher", editors); err != nil {
		t.Fatalf("Delete editors: %v", err)
	}
	if has(editors) || !has(owners) {
		t.Fatal("revoking the editor row did not take that row alone")
	}
	if err := tuples.Delete(ctx, obj, "dispatcher", owners); err != nil {
		t.Fatalf("Delete owners: %v", err)
	}
}

func TestMemoryTupleRoleSubjects(t *testing.T) {
	tupleRoleSubjects(t, NewMemoryStore())
}
