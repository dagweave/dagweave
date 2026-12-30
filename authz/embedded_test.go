package authz

import (
	"context"
	"testing"
)

// --- test fakes (no auth/store dependency) ---

// fakeMembers maps team id -> user id -> role.
type fakeMembers map[string]map[string]Role

func (f fakeMembers) Role(_ context.Context, teamID, userID string) (Role, error) {
	return f[teamID][userID], nil
}

// fakeOwners maps an object (type+id) to its owning team; a missing entry
// resolves to GlobalOwner ("").
type fakeOwners map[Object]string

func (f fakeOwners) OwnerTeam(_ context.Context, obj Object) (string, error) {
	return f[obj], nil
}

// memTuples is a minimal in-memory TupleStore for the checker tests.
type memTuples map[string]bool

func tkey(obj Object, relation string, sub Subject) string {
	return obj.Type + "\x00" + obj.ID + "\x00" + relation + "\x00" + sub.UserID + "\x00" + sub.GroupID +
		"\x00" + sub.TeamID + "\x00" + sub.Role.String()
}

func (m memTuples) Has(_ context.Context, obj Object, relation string, sub Subject) (bool, error) {
	return m[tkey(obj, relation, sub)], nil
}

func (m memTuples) Put(_ context.Context, obj Object, relation string, sub Subject) error {
	m[tkey(obj, relation, sub)] = true
	return nil
}

func (m memTuples) Delete(_ context.Context, obj Object, relation string, sub Subject) error {
	delete(m, tkey(obj, relation, sub))
	return nil
}

func (m memTuples) ListForSubject(_ context.Context, sub Subject, objType string) ([]ObjectRelation, error) {
	return nil, nil
}

func (m memTuples) ListForObject(_ context.Context, _ Object) ([]Grantee, error) { return nil, nil }

// --- tests ---

// wf is the object under test: a workflow owned by team "t1".
var wf = Object{Type: "workflow", ID: "w1"}

func newChecker(members fakeMembers, owners fakeOwners, tuples TupleStore) *EmbeddedChecker {
	return NewEmbedded(tuples, members, owners, nil)
}

// TestCoarseRoleMatrix locks the role -> action table: viewer reads only, editor
// adds write/create/run, admin adds delete + member:manage, owner adds
// billing:manage, as end-to-end Can() decisions.
func TestCoarseRoleMatrix(t *testing.T) {
	owners := fakeOwners{wf: "t1"}
	cases := []struct {
		role Role
		act  Action
		want bool
	}{
		{RoleViewer, ActionWorkflowRead, true},
		{RoleViewer, ActionWorkflowWrite, false},
		{RoleViewer, ActionWorkflowCreate, false},
		{RoleViewer, ActionWorkflowRun, false},
		{RoleViewer, ActionWorkflowDelete, false},

		{RoleEditor, ActionWorkflowRead, true},
		{RoleEditor, ActionWorkflowWrite, true},
		{RoleEditor, ActionWorkflowCreate, true},
		{RoleEditor, ActionWorkflowRun, true},
		{RoleEditor, ActionWorkflowDelete, false},
		{RoleEditor, ActionMemberManage, false},

		{RoleAdmin, ActionWorkflowDelete, true},
		{RoleAdmin, ActionMemberManage, true},
		{RoleAdmin, ActionBillingManage, false},

		{RoleOwner, ActionBillingManage, true},
		{RoleOwner, ActionWorkflowDelete, true},
	}
	for _, tc := range cases {
		members := fakeMembers{"t1": {"u1": tc.role}}
		c := newChecker(members, owners, nil)
		got, err := c.Can(context.Background(), Subject{UserID: "u1"}, tc.act, wf)
		if err != nil {
			t.Fatalf("role=%s act=%s: unexpected err %v", tc.role, tc.act, err)
		}
		if got != tc.want {
			t.Errorf("role=%s act=%s: Can=%v, want %v", tc.role, tc.act, got, tc.want)
		}
	}
}

// TestViewerCannotWriteEditorCan is the headline coarse-role assertion.
func TestViewerCannotWriteEditorCan(t *testing.T) {
	owners := fakeOwners{wf: "t1"}
	sub := Subject{UserID: "u1"}

	viewer := newChecker(fakeMembers{"t1": {"u1": RoleViewer}}, owners, nil)
	if ok, _ := viewer.Can(context.Background(), sub, ActionWorkflowWrite, wf); ok {
		t.Fatal("viewer could write; want denied")
	}
	editor := newChecker(fakeMembers{"t1": {"u1": RoleEditor}}, owners, nil)
	if ok, _ := editor.Can(context.Background(), sub, ActionWorkflowWrite, wf); !ok {
		t.Fatal("editor could not write; want allowed")
	}
}

// TestAdminCanDelete: delete needs admin (or owner); editor is denied.
func TestAdminCanDelete(t *testing.T) {
	owners := fakeOwners{wf: "t1"}
	sub := Subject{UserID: "u1"}

	editor := newChecker(fakeMembers{"t1": {"u1": RoleEditor}}, owners, nil)
	if ok, _ := editor.Can(context.Background(), sub, ActionWorkflowDelete, wf); ok {
		t.Fatal("editor could delete; want denied")
	}
	admin := newChecker(fakeMembers{"t1": {"u1": RoleAdmin}}, owners, nil)
	if ok, _ := admin.Can(context.Background(), sub, ActionWorkflowDelete, wf); !ok {
		t.Fatal("admin could not delete; want allowed")
	}
}

// TestCrossTeamSubjectDenied: a user with an owner role in a different team has
// no role in the object's owning team, so every action is denied.
func TestCrossTeamSubjectDenied(t *testing.T) {
	// u2 owns team t2 but the workflow is owned by t1, where u2 is a non-member.
	members := fakeMembers{
		"t1": {"u1": RoleEditor},
		"t2": {"u2": RoleOwner},
	}
	c := newChecker(members, fakeOwners{wf: "t1"}, nil)
	sub := Subject{UserID: "u2"}
	for _, act := range []Action{ActionWorkflowRead, ActionWorkflowWrite, ActionWorkflowDelete} {
		if ok, _ := c.Can(context.Background(), sub, act, wf); ok {
			t.Fatalf("cross-team subject allowed %s; want denied", act)
		}
	}
}

// TestGlobalOwnerReadOnly: an object owned by GlobalOwner ("") is readable by
// everyone (even a non-member) but writable by no one.
func TestGlobalOwnerReadOnly(t *testing.T) {
	example := Object{Type: "workflow", ID: "seed1"}
	// No owners entry -> GlobalOwner. No memberships at all.
	c := newChecker(fakeMembers{}, fakeOwners{}, nil)
	sub := Subject{UserID: "anyone"}

	if ok, _ := c.Can(context.Background(), sub, ActionWorkflowRead, example); !ok {
		t.Fatal("global example not readable; want read allowed for everyone")
	}
	for _, act := range []Action{ActionWorkflowWrite, ActionWorkflowCreate, ActionWorkflowDelete, ActionWorkflowRun} {
		if ok, _ := c.Can(context.Background(), sub, act, example); ok {
			t.Fatalf("global example allowed %s; want read-only (no writes)", act)
		}
	}
}

// TestExplicitTupleGrantHonored: a cross-team user, denied by coarse role, is
// allowed once an explicit editor tuple is granted on the object, and denied
// again after it is revoked.
func TestExplicitTupleGrantHonored(t *testing.T) {
	members := fakeMembers{"t1": {"u1": RoleOwner}} // u2 is not a member of t1
	tuples := memTuples{}
	c := newChecker(members, fakeOwners{wf: "t1"}, tuples)
	sub := Subject{UserID: "u2"}
	ctx := context.Background()

	// Baseline: no membership, no grant -> denied.
	if ok, _ := c.Can(ctx, sub, ActionWorkflowWrite, wf); ok {
		t.Fatal("u2 could write before grant; want denied")
	}

	// Grant editor on the workflow -> write now allowed, and delete too:
	// model.fga's deleter is "editor or ...", so Can edit includes Can delete.
	if err := c.Grant(ctx, wf, RoleEditor.String(), sub); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if ok, _ := c.Can(ctx, sub, ActionWorkflowWrite, wf); !ok {
		t.Fatal("u2 could not write after editor grant; want allowed")
	}
	if ok, _ := c.Can(ctx, sub, ActionWorkflowDelete, wf); !ok {
		t.Fatal("editor grant refused delete; want allowed")
	}

	// Revoke -> denied again.
	if err := c.Revoke(ctx, wf, RoleEditor.String(), sub); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if ok, _ := c.Can(ctx, sub, ActionWorkflowWrite, wf); ok {
		t.Fatal("u2 could write after revoke; want denied")
	}
}

// TestListObjectsFromGrants: ListObjects returns objects the subject holds a
// covering explicit grant on, and omits those whose relation is too weak.
func TestListObjectsFromGrants(t *testing.T) {
	tuples := memTuples{}
	c := newChecker(fakeMembers{}, fakeOwners{}, tuples)
	sub := Subject{UserID: "u2"}
	ctx := context.Background()
	// Swap in a ListForSubject-capable fake.
	lister := listTuples{
		{ObjectID: "a", Relation: RoleEditor.String()},
		{ObjectID: "b", Relation: RoleViewer.String()},
	}
	c.tuples = lister

	got, err := c.ListObjects(ctx, sub, ActionWorkflowWrite, "workflow")
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	// Only "a" (editor) covers write; "b" (viewer) does not.
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("ListObjects(write) = %v, want [a]", got)
	}
}

// --- repo object type ---

// repoObj is a GitHub repo object: type "repo", id the "owner/name" full name.
func repoObj(fullName string) Object { return Object{Type: "repo", ID: fullName} }

// TestRepoCoarseRole locks the repo object into the coarse role table: a team
// viewer may read the team's repos but not write; an editor (and up) may write
// (publish). It rides the generic verb path with no per-object special-casing.
func TestRepoCoarseRole(t *testing.T) {
	repo := repoObj("acme/widget")
	owners := fakeOwners{repo: "t1"}
	sub := Subject{UserID: "u1"}
	ctx := context.Background()

	viewer := newChecker(fakeMembers{"t1": {"u1": RoleViewer}}, owners, nil)
	if ok, _ := viewer.Can(ctx, sub, ActionRepoRead, repo); !ok {
		t.Fatal("viewer could not read repo; want allowed")
	}
	if ok, _ := viewer.Can(ctx, sub, ActionRepoWrite, repo); ok {
		t.Fatal("viewer could write repo; want denied")
	}
	for _, role := range []Role{RoleEditor, RoleAdmin, RoleOwner} {
		c := newChecker(fakeMembers{"t1": {"u1": role}}, owners, nil)
		if ok, _ := c.Can(ctx, sub, ActionRepoWrite, repo); !ok {
			t.Fatalf("role %s could not write repo; want allowed", role)
		}
	}
}

// TestRepoExplicitGrant: a non-member, denied by coarse role, gains repo:write
// via an explicit writer (editor) tuple on the specific repo, and loses it on
// revoke: the fine-grained per-repo share the Publish dropdown grants.
func TestRepoExplicitGrant(t *testing.T) {
	repo := repoObj("acme/widget")
	members := fakeMembers{"t1": {"u1": RoleOwner}} // u2 is not a member of t1
	tuples := memTuples{}
	c := newChecker(members, fakeOwners{repo: "t1"}, tuples)
	sub := Subject{UserID: "u2"}
	ctx := context.Background()

	if ok, _ := c.Can(ctx, sub, ActionRepoWrite, repo); ok {
		t.Fatal("u2 could write repo before grant; want denied")
	}
	if err := c.Grant(ctx, repo, RoleEditor.String(), sub); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if ok, _ := c.Can(ctx, sub, ActionRepoWrite, repo); !ok {
		t.Fatal("u2 could not write repo after grant; want allowed")
	}
	if err := c.Revoke(ctx, repo, RoleEditor.String(), sub); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if ok, _ := c.Can(ctx, sub, ActionRepoWrite, repo); ok {
		t.Fatal("u2 could write repo after revoke; want denied")
	}
}

// TestRepoCrossTeamDenied: an owner of a different team has no role in the repo's
// owning team, so both read and write are denied.
func TestRepoCrossTeamDenied(t *testing.T) {
	repo := repoObj("acme/widget")
	members := fakeMembers{
		"t1": {"u1": RoleEditor},
		"t2": {"u2": RoleOwner},
	}
	c := newChecker(members, fakeOwners{repo: "t1"}, nil)
	sub := Subject{UserID: "u2"}
	for _, act := range []Action{ActionRepoRead, ActionRepoWrite} {
		if ok, _ := c.Can(context.Background(), sub, act, repo); ok {
			t.Fatalf("cross-team subject allowed %s; want denied", act)
		}
	}
}

// TestRepoListObjectsWritableSet: ListObjects("repo:write","repo") returns the
// repos the subject holds a covering (writer/editor+) grant on, omitting a
// read-only (viewer) grant.
func TestRepoListObjectsWritableSet(t *testing.T) {
	c := newChecker(fakeMembers{}, fakeOwners{}, nil)
	c.tuples = listTuples{
		{ObjectID: "acme/widget", Relation: RoleEditor.String()},
		{ObjectID: "acme/gadget", Relation: RoleAdmin.String()},
		{ObjectID: "acme/readonly", Relation: RoleViewer.String()},
	}
	got, err := c.ListObjects(context.Background(), Subject{UserID: "u2"}, ActionRepoWrite, "repo")
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	want := map[string]bool{"acme/widget": true, "acme/gadget": true}
	if len(got) != len(want) {
		t.Fatalf("ListObjects(repo:write) = %v, want the two writable repos", got)
	}
	for _, id := range got {
		if !want[id] {
			t.Errorf("ListObjects returned %q, not in the writable set", id)
		}
	}
}

// listTuples is a TupleStore whose ListForSubject returns a fixed set.
type listTuples []ObjectRelation

func (l listTuples) Has(context.Context, Object, string, Subject) (bool, error) { return false, nil }
func (l listTuples) Put(context.Context, Object, string, Subject) error         { return nil }
func (l listTuples) Delete(context.Context, Object, string, Subject) error      { return nil }
func (l listTuples) ListForSubject(_ context.Context, _ Subject, _ string) ([]ObjectRelation, error) {
	return []ObjectRelation(l), nil
}
func (l listTuples) ListForObject(context.Context, Object) ([]Grantee, error) { return nil, nil }

// A personal team is its user: the team id is the user id, by the aliasing
// resolveOwner depends on (api/auth.go), and such a team has no membership row.
// Without the owner case in Can, the coarse lookup returns the empty role and
// denies a solo account everything on its own objects. With RBAC_ENABLED on,
// that is every read and every write: a fresh signup would get 403 on
// POST /api/workflows while the same flow with a named team got 200.
func TestPersonalTeamOwnsItsOwnObjects(t *testing.T) {
	const user = "u-solo"
	// No membership row anywhere.
	c := NewEmbedded(memTuples{}, fakeMembers{}, fakeOwners{wf: user}, nil)

	for _, act := range []Action{ActionWorkflowRead, ActionWorkflowWrite} {
		ok, err := c.Can(context.Background(), Subject{UserID: user}, act, wf)
		if err != nil {
			t.Fatalf("%s: %v", act, err)
		}
		if !ok {
			t.Errorf("a solo account is refused %s on its own workflow, so it cannot use the product at all", act)
		}
	}
}

// The boundary. Owning your own personal team must not reach into anybody
// else's, and the id equality is the only thing separating the two.
func TestPersonalTeamGrantsNothingOnAnotherTeam(t *testing.T) {
	c := NewEmbedded(memTuples{}, fakeMembers{}, fakeOwners{wf: "u-someone-else"}, nil)

	ok, err := c.Can(context.Background(), Subject{UserID: "u-solo"}, ActionWorkflowRead, wf)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Error("a user read another user's personal-team workflow")
	}
}
