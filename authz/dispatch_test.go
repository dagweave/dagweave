// The one action no coarse role carries. Being an owner of the team is not being
// allowed to pick the namespace, and the tests below are what keeps that true:
// if any of them starts passing for a role, the feature is decorative.
package authz

import (
	"context"
	"testing"
)

// ns is the object under test: a dispatch scope owned by team "t1".
var ns = Object{Type: "namespace", ID: "scope-1"}

// Every coarse role, up to and including owner, is refused dispatch.
func TestNoRoleHoldsDispatch(t *testing.T) {
	ctx := context.Background()
	owners := fakeOwners{ns: "t1"}
	for _, role := range []Role{RoleViewer, RoleEditor, RoleAdmin, RoleOwner} {
		c := newChecker(fakeMembers{"t1": {"u": role}}, owners, memTuples{})
		got, err := c.Can(ctx, Subject{UserID: "u"}, ActionNamespaceDispatch, ns)
		if err != nil {
			t.Fatalf("%s: Can: %v", role, err)
		}
		if got {
			t.Errorf("Can(%s, namespace:dispatch) = true; a role must never reach dispatch", role)
		}
	}
}

// An explicit dispatcher grant is the only way in, and it reaches a group's members.
func TestDispatcherGrantIsTheOnlyWayIn(t *testing.T) {
	ctx := context.Background()
	owners := fakeOwners{ns: "t1"}
	members := fakeMembers{"t1": {"alice": RoleEditor, "bob": RoleOwner}}
	groups := fakeGroupMembers{"alice": {"release"}}
	tuples := memTuples{}

	c := NewEmbedded(tuples, members, owners, groups)
	if err := c.Grant(ctx, ns, RelationDispatcher, Subject{GroupID: "release"}); err != nil {
		t.Fatalf("Grant dispatcher: %v", err)
	}
	got, err := c.Can(ctx, Subject{UserID: "alice"}, ActionNamespaceDispatch, ns)
	if err != nil || !got {
		t.Fatalf("alice (in release) dispatch = %v, %v; want true", got, err)
	}
	// bob owns the team and is in no group, the case this feature is for.
	got, err = c.Can(ctx, Subject{UserID: "bob"}, ActionNamespaceDispatch, ns)
	if err != nil || got {
		t.Fatalf("bob (team owner, no grant) dispatch = %v, %v; want false", got, err)
	}
}

// A dispatcher grant carries dispatch and nothing else, so it cannot be laundered into edit rights.
func TestDispatcherGrantIsDispatchOnly(t *testing.T) {
	ctx := context.Background()
	obj := Object{Type: "connector", ID: "c1"}
	owners := fakeOwners{obj: "t1"}
	c := NewEmbedded(memTuples{}, fakeMembers{"t1": {"eve": RoleNone}}, owners, nil)
	if err := c.Grant(ctx, obj, RelationDispatcher, Subject{UserID: "eve"}); err != nil {
		t.Fatalf("Grant dispatcher: %v", err)
	}
	for _, tc := range []struct {
		act  Action
		want bool
	}{
		{ActionNamespaceDispatch, true},
		{ActionConnectorRead, false},
		{ActionConnectorWrite, false},
		{ActionConnectorDelete, false},
	} {
		got, err := c.Can(ctx, Subject{UserID: "eve"}, tc.act, obj)
		if err != nil {
			t.Fatalf("Can(%s): %v", tc.act, err)
		}
		if got != tc.want {
			t.Errorf("Can(eve, %s) = %v, want %v", tc.act, got, tc.want)
		}
	}
}

// The migration guard: a tuple written before dispatch scoping existed grants nothing new.
func TestPreScopingGrantsDoNotDispatch(t *testing.T) {
	ctx := context.Background()
	obj := Object{Type: "connector", ID: "c1"}
	owners := fakeOwners{obj: "t1"}
	for _, relation := range []string{RoleViewer.String(), RoleEditor.String(), RoleAdmin.String(), RoleOwner.String(), RelationRunner, RelationDeleter} {
		tuples := memTuples{}
		tuples[tkey(obj, relation, Subject{UserID: "carol"})] = true
		c := NewEmbedded(tuples, fakeMembers{"t1": {"carol": RoleNone}}, owners, nil)
		got, err := c.Can(ctx, Subject{UserID: "carol"}, ActionNamespaceDispatch, obj)
		if err != nil {
			t.Fatalf("%s: Can: %v", relation, err)
		}
		if got {
			t.Errorf("a pre-scoping %q tuple granted dispatch; it must not", relation)
		}
	}
}

// The FGA backend maps the verb the same way, and denies a collection check without asking OpenFGA.
func TestFGARelationForDispatch(t *testing.T) {
	objRel, teamRel, teamScoped := fgaRelation(ActionNamespaceDispatch)
	if objRel != RelationDispatcher || teamRel != "" || teamScoped {
		t.Fatalf("fgaRelation(namespace:dispatch) = (%q, %q, %v), want (dispatcher, \"\", false)", objRel, teamRel, teamScoped)
	}
}
