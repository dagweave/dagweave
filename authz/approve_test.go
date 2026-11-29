// Approving a run identity is its own right. Unlike dispatch, the model does roll
// it up from can_manage_members, so the tests below pin which roles reach it and
// which do not: an editor building a spec must not be able to bless it.
package authz

import (
	"context"
	"strings"
	"testing"
)

// modelDefines reports whether model.fga declares relation on typeName.
func modelDefines(typeName, relation string) bool {
	inType := false
	for _, line := range strings.Split(ModelDSL, "\n") {
		if strings.HasPrefix(line, "type ") {
			inType = strings.TrimSpace(strings.TrimPrefix(line, "type ")) == typeName
			continue
		}
		if inType && strings.HasPrefix(strings.TrimSpace(line), "define "+relation+":") {
			return true
		}
	}
	return false
}

// spec is the object under test: a run-identity spec owned by team "t1".
var spec = Object{Type: "saspec", ID: "spec-1"}

// Whoever manages the roster decides on a spec; nobody below that does.
func TestApproveFollowsMemberManage(t *testing.T) {
	ctx := context.Background()
	owners := fakeOwners{spec: "t1"}
	for role, want := range map[Role]bool{
		RoleViewer: false,
		RoleEditor: false,
		RoleAdmin:  true,
		RoleOwner:  true,
	} {
		c := newChecker(fakeMembers{"t1": {"u": role}}, owners, memTuples{})
		got, err := c.Can(ctx, Subject{UserID: "u"}, ActionSASpecApprove, spec)
		if err != nil {
			t.Fatalf("%s: Can: %v", role, err)
		}
		if got != want {
			t.Errorf("Can(%s, saspec:approve) = %v, want %v", role, got, want)
		}
	}
}

// An editor may build and submit a spec and still not decide on it.
func TestEditorWritesButDoesNotApprove(t *testing.T) {
	ctx := context.Background()
	c := newChecker(fakeMembers{"t1": {"e": RoleEditor}}, fakeOwners{spec: "t1"}, memTuples{})
	for _, tc := range []struct {
		act  Action
		want bool
	}{
		{ActionSASpecRead, true},
		{ActionSASpecWrite, true},
		{ActionSASpecCreate, true},
		{ActionSASpecDelete, false},
		{ActionSASpecApprove, false},
	} {
		got, err := c.Can(ctx, Subject{UserID: "e"}, tc.act, spec)
		if err != nil {
			t.Fatalf("Can(%s): %v", tc.act, err)
		}
		if got != tc.want {
			t.Errorf("Can(editor, %s) = %v, want %v", tc.act, got, tc.want)
		}
	}
}

// An explicit approver grant reaches a group's members without making anyone an admin.
func TestApproverGrantReachesGroupMembers(t *testing.T) {
	ctx := context.Background()
	c := NewEmbedded(memTuples{}, fakeMembers{"t1": {"alice": RoleEditor, "bob": RoleEditor}},
		fakeOwners{spec: "t1"}, fakeGroupMembers{"alice": {"security"}})
	if err := c.Grant(ctx, spec, RelationApprover, Subject{GroupID: "security"}); err != nil {
		t.Fatalf("Grant approver: %v", err)
	}
	got, err := c.Can(ctx, Subject{UserID: "alice"}, ActionSASpecApprove, spec)
	if err != nil || !got {
		t.Fatalf("alice (in security) approve = %v, %v; want true", got, err)
	}
	got, err = c.Can(ctx, Subject{UserID: "bob"}, ActionSASpecApprove, spec)
	if err != nil || got {
		t.Fatalf("bob (editor, no grant) approve = %v, %v; want false", got, err)
	}
	// The grant carries approve and nothing else, so it cannot be laundered into edit rights.
	got, err = c.Can(ctx, Subject{UserID: "alice"}, ActionSASpecDelete, spec)
	if err != nil || got {
		t.Fatalf("an approver grant reached saspec:delete = %v, %v; want false", got, err)
	}
}

// A tuple written before run identity existed grants no approval.
func TestPreRunIdentityGrantsDoNotApprove(t *testing.T) {
	ctx := context.Background()
	for _, relation := range []string{RoleViewer.String(), RelationRunner, RelationDeleter, RelationDispatcher} {
		tuples := memTuples{}
		tuples[tkey(spec, relation, Subject{UserID: "carol"})] = true
		c := NewEmbedded(tuples, fakeMembers{"t1": {"carol": RoleNone}}, fakeOwners{spec: "t1"}, nil)
		got, err := c.Can(ctx, Subject{UserID: "carol"}, ActionSASpecApprove, spec)
		if err != nil {
			t.Fatalf("%s: Can: %v", relation, err)
		}
		if got {
			t.Errorf("a pre-run-identity %q tuple granted approval; it must not", relation)
		}
	}
}

// Both backends map the verb the same way, or embedded and OpenFGA diverge.
func TestFGARelationForApprove(t *testing.T) {
	objRel, teamRel, teamScoped := fgaRelation(ActionSASpecApprove)
	if objRel != RelationApprover || teamRel != "" || teamScoped {
		t.Fatalf("fgaRelation(saspec:approve) = (%q, %q, %v), want (approver, \"\", false)", objRel, teamRel, teamScoped)
	}
}

// Every relation the saspec actions ask for has to exist on type saspec, or the
// FGA backend answers a Check with a validation error instead of false.
func TestSASpecRelationsExistInTheModel(t *testing.T) {
	for _, act := range []Action{ActionSASpecRead, ActionSASpecWrite, ActionSASpecDelete, ActionSASpecApprove} {
		objRel, _, teamScoped := fgaRelation(act)
		if teamScoped || objRel == "" {
			t.Fatalf("%s has no object relation", act)
		}
		if !modelDefines("saspec", objRel) {
			t.Errorf("%s checks relation %q, which type saspec does not define", act, objRel)
		}
	}
}
