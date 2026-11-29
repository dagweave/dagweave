package authz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
)

// fakeFGA is a scripted FGAClient: it records the Check request the FGAChecker
// builds and returns a preset decision, so the canonical allow/deny paths can be
// asserted without a live OpenFGA server.
type fakeFGA struct {
	allowed bool

	user       string
	relation   string
	object     string
	contextual []ContextualTuple
	grants     []Grantee
}

func (f *fakeFGA) Check(_ context.Context, user, relation, object string, contextual []ContextualTuple) (bool, error) {
	f.user, f.relation, f.object, f.contextual = user, relation, object, contextual
	return f.allowed, nil
}

func (f *fakeFGA) Write(context.Context, string, string, string) error  { return nil }
func (f *fakeFGA) Delete(context.Context, string, string, string) error { return nil }

func (f *fakeFGA) Read(_ context.Context, object string) ([]Grantee, error) {
	f.object = object
	return f.grants, nil
}

// staticMembers returns a fixed role for every (team, user).
type staticMembers struct{ role Role }

func (m staticMembers) Role(context.Context, string, string) (Role, error) { return m.role, nil }

// staticOwner returns a fixed owning team for every object.
type staticOwner struct{ team string }

func (o staticOwner) OwnerTeam(context.Context, Object) (string, error) { return o.team, nil }

// hasTuple reports whether the recorded contextual tuples contain the given edge.
func hasTuple(ts []ContextualTuple, user, relation, object string) bool {
	for _, t := range ts {
		if t.User == user && t.Relation == relation && t.Object == object {
			return true
		}
	}
	return false
}

// TestFGACanAllow is the canonical allow path: an admin of team T is allowed
// workflow:read on a workflow owned by T. The contextual tuples must supply both
// edges OpenFGA needs (the workflow's owner_team parent and the caller's admin
// role), and the mapped relation must be "viewer" on the concrete object.
func TestFGACanAllow(t *testing.T) {
	fake := &fakeFGA{allowed: true}
	c := NewFGA(fake, staticMembers{role: RoleAdmin}, staticOwner{team: "T"}, nil, true)

	ok, err := c.Can(context.Background(), Subject{UserID: "U"}, ActionWorkflowRead, Object{Type: "workflow", ID: "wf1"})
	if err != nil {
		t.Fatalf("Can: %v", err)
	}
	if !ok {
		t.Fatal("expected ALLOWED for admin workflow:read")
	}

	if fake.user != "user:U" {
		t.Errorf("user = %q, want user:U", fake.user)
	}
	if fake.relation != "viewer" {
		t.Errorf("relation = %q, want viewer", fake.relation)
	}
	if fake.object != "workflow:wf1" {
		t.Errorf("object = %q, want workflow:wf1", fake.object)
	}
	if !hasTuple(fake.contextual, "team:T", "owner_team", "workflow:wf1") {
		t.Errorf("missing owner_team parent tuple, got %+v", fake.contextual)
	}
	if !hasTuple(fake.contextual, "user:U", RoleAdmin.String(), "team:T") {
		t.Errorf("missing caller role tuple, got %+v", fake.contextual)
	}
}

// TestFGACanDeny is the canonical deny path: a viewer of team T is denied
// workflow:write. The mapped relation must be "editor", and with only a viewer
// role tuple OpenFGA denies, which the fake returns and Can relays.
func TestFGACanDeny(t *testing.T) {
	fake := &fakeFGA{allowed: false}
	c := NewFGA(fake, staticMembers{role: RoleViewer}, staticOwner{team: "T"}, nil, true)

	ok, err := c.Can(context.Background(), Subject{UserID: "U"}, ActionWorkflowWrite, Object{Type: "workflow", ID: "wf1"})
	if err != nil {
		t.Fatalf("Can: %v", err)
	}
	if ok {
		t.Fatal("expected DENIED for viewer workflow:write")
	}
	if fake.relation != "editor" {
		t.Errorf("relation = %q, want editor", fake.relation)
	}
	if !hasTuple(fake.contextual, "user:U", RoleViewer.String(), "team:T") {
		t.Errorf("missing viewer role tuple, got %+v", fake.contextual)
	}
}

// TestFGACanTeamScoped checks that team-scoped actions target the team object with
// the management relation and skip the owner_team parent edge.
func TestFGACanTeamScoped(t *testing.T) {
	fake := &fakeFGA{allowed: true}
	c := NewFGA(fake, staticMembers{role: RoleOwner}, staticOwner{team: "T"}, nil, true)

	if _, err := c.Can(context.Background(), Subject{UserID: "U"}, ActionBillingManage, Object{Type: "team"}); err != nil {
		t.Fatalf("Can: %v", err)
	}
	if fake.object != "team:T" {
		t.Errorf("object = %q, want team:T", fake.object)
	}
	if fake.relation != "can_manage_billing" {
		t.Errorf("relation = %q, want can_manage_billing", fake.relation)
	}
	if hasTuple(fake.contextual, "team:T", "owner_team", "team:T") {
		t.Error("team-scoped check should not add an owner_team parent tuple")
	}
}

// TestFGACanCollectionRead guards the collection/list path: a read with an empty
// object id (e.g. GET /api/workflows) must check the team's can_read capability on
// the team object, not the object's viewer relation. An owner/admin/editor holds
// can_read via the model's rollup but is not a direct team viewer, so checking
// viewer here would wrongly deny them.
func TestFGACanCollectionRead(t *testing.T) {
	fake := &fakeFGA{allowed: true}
	c := NewFGA(fake, staticMembers{role: RoleOwner}, staticOwner{team: "T"}, nil, true)

	if _, err := c.Can(context.Background(), Subject{UserID: "U"}, ActionWorkflowRead, Object{Type: "workflow"}); err != nil {
		t.Fatalf("Can: %v", err)
	}
	if fake.object != "team:T" {
		t.Errorf("collection read object = %q, want team:T", fake.object)
	}
	if fake.relation != "can_read" {
		t.Errorf("collection read relation = %q, want can_read (NOT viewer)", fake.relation)
	}
	if hasTuple(fake.contextual, "team:T", "owner_team", "team:T") {
		t.Error("collection check should not add an owner_team parent tuple")
	}
}

// TestFGACanGlobalOwner checks the GlobalOwner short-circuit: no FGA call, read
// allowed, write denied.
func TestFGACanGlobalOwner(t *testing.T) {
	fake := &fakeFGA{allowed: false} // would deny if called
	c := NewFGA(fake, staticMembers{}, staticOwner{team: GlobalOwner}, nil, true)

	read, err := c.Can(context.Background(), Subject{UserID: "U"}, ActionWorkflowRead, Object{Type: "workflow", ID: "wf1"})
	if err != nil || !read {
		t.Fatalf("GlobalOwner read: ok=%v err=%v, want true/nil", read, err)
	}
	write, err := c.Can(context.Background(), Subject{UserID: "U"}, ActionWorkflowWrite, Object{Type: "workflow", ID: "wf1"})
	if err != nil || write {
		t.Fatalf("GlobalOwner write: ok=%v err=%v, want false/nil", write, err)
	}
	if fake.object != "" {
		t.Error("GlobalOwner path must not call the FGA client")
	}
}

// TestFGAGrantsFor drives the seam's read path: GrantsFor reads the object's
// tuples through the FGA client's Read and returns them as Grantees. The empty-id
// (collection) case short-circuits without a client call.
func TestFGAGrantsFor(t *testing.T) {
	fake := &fakeFGA{grants: []Grantee{{UserID: "u1", Relation: "editor"}}}
	c := NewFGA(fake, staticMembers{}, staticOwner{team: "T"}, nil, true)

	got, err := c.GrantsFor(context.Background(), Object{Type: "workflow", ID: "wf1"})
	if err != nil {
		t.Fatalf("GrantsFor: %v", err)
	}
	if len(got) != 1 || got[0].UserID != "u1" || got[0].Relation != "editor" {
		t.Fatalf("GrantsFor = %v, want [{u1 editor}]", got)
	}
	if fake.object != "workflow:wf1" {
		t.Errorf("Read object = %q, want workflow:wf1", fake.object)
	}

	fake.object = ""
	if got, _ := c.GrantsFor(context.Background(), Object{Type: "workflow"}); len(got) != 0 {
		t.Fatalf("GrantsFor(collection) = %v, want empty", got)
	}
	if fake.object != "" {
		t.Error("empty-id GrantsFor must not call the client")
	}
}

// A personal team is its user and carries no membership row: the empty role
// contributes no tuple, OpenFGA is handed nothing, and it denies every read and
// every write for a user who never made a named team. Production runs this backend
// (RBAC_BACKEND: fga), so the embedded checker's fallback alone does not cover it.
func TestFGAPersonalTeamContributesOwner(t *testing.T) {
	const user = "u-solo"
	fake := &fakeFGA{allowed: true}
	// No role for anybody, which is what a personal team really looks like.
	c := NewFGA(fake, staticMembers{role: RoleNone}, staticOwner{team: user}, nil, true)

	if _, err := c.Can(context.Background(), Subject{UserID: user}, ActionWorkflowWrite,
		Object{Type: "workflow", ID: "w1"}); err != nil {
		t.Fatal(err)
	}
	var got string
	for _, ct := range fake.contextual {
		if ct.Object == "team:"+user {
			got = ct.Relation
		}
	}
	if got != RoleOwner.String() {
		t.Errorf("the caller reached OpenFGA as %q on their own personal team, so it has nothing to grant on", got)
	}
}

// The boundary: somebody else's personal team hands over nothing.
func TestFGAPersonalTeamOfAnotherUserContributesNothing(t *testing.T) {
	fake := &fakeFGA{allowed: true}
	c := NewFGA(fake, staticMembers{role: RoleNone}, staticOwner{team: "u-someone-else"}, nil, true)

	if _, err := c.Can(context.Background(), Subject{UserID: "u-solo"}, ActionWorkflowWrite,
		Object{Type: "workflow", ID: "w1"}); err != nil {
		t.Fatal(err)
	}
	for _, ct := range fake.contextual {
		if ct.Object == "team:u-someone-else" {
			t.Errorf("a stranger was handed %q on somebody else's personal team", ct.Relation)
		}
	}
}

// modelTeamRelations is what model.fga marks [user] on the team type, so those are
// the only relations a contextual tuple may name there. Read out of the model
// instead of restated, so there is no second copy to drift.
// "member" is in that model too, as a computed rollup, so a tuple naming it
// errors instead of denying.
var modelTeamRelations = assignableTeamRelations()

// strictFGA is fakeFGA with OpenFGA's own validation in front of it, and with the
// empty store the contextual-tuple design assumes: a tuple naming a relation the
// team type does not accept fails the Check, and the read is allowed only when a
// role tuple arrived to carry it.
type strictFGA struct{ fakeFGA }

func (f *strictFGA) Check(ctx context.Context, user, relation, object string, contextual []ContextualTuple) (bool, error) {
	for _, ct := range contextual {
		if !strings.HasPrefix(ct.Object, "team:") {
			continue
		}
		if !modelTeamRelations[ct.Relation] {
			return false, fmt.Errorf("invalid tuple: relation %q is not assignable on type team", ct.Relation)
		}
		f.fakeFGA.allowed = true
	}
	return f.fakeFGA.Check(ctx, user, relation, object, contextual)
}

// A team_members row holding the role "member" would go to OpenFGA as a relation,
// the Check would error, and api/authz.go answers 500 to that, so every route behind
// authorize() would be down for that team while /api/auth/me, which never
// authorizes, stayed 200. The role arrives as a Role, so the question is "can any
// value of the type reach OpenFGA as a relation type team refuses", and the type is
// small enough to ask exhaustively. staticMembers{role: "member"} does not compile,
// which is the other half of the answer.
func TestNoRoleValueReachesOpenFGAAsAnUndefinedRelation(t *testing.T) {
	for r := 0; r <= math.MaxUint8; r++ {
		fake := &strictFGA{}
		c := NewFGA(fake, staticMembers{role: Role(r)}, staticOwner{team: "T"}, nil, true)

		ok, err := c.Can(context.Background(), Subject{UserID: "U"}, ActionWorkflowRead, Object{Type: "workflow", ID: "wf1"})
		if err != nil {
			t.Fatalf("Role(%d) came back as a checker error, which api/authz.go answers 500 to: %v", r, err)
		}
		// Only a role the model knows may decide anything; the rest have proven nothing.
		if ok && Role(r).String() == "" {
			t.Errorf("Role(%d) has no name and was still allowed workflow:read", r)
		}
		for _, ct := range fake.contextual {
			if ct.Object == "team:T" && !modelTeamRelations[ct.Relation] {
				t.Errorf("Role(%d) reached OpenFGA as %q on team:T, which is not assignable there", r, ct.Relation)
			}
		}
	}
}

// The other half: a role the model does define still decides, so the guard above
// cannot turn into a deny-all.
func TestFGACanDefinedRoleStillAllows(t *testing.T) {
	fake := &strictFGA{}
	c := NewFGA(fake, staticMembers{role: RoleEditor}, staticOwner{team: "T"}, nil, true)

	ok, err := c.Can(context.Background(), Subject{UserID: "U"}, ActionWorkflowRead, Object{Type: "workflow", ID: "wf1"})
	if err != nil {
		t.Fatalf("Can: %v", err)
	}
	if !ok {
		t.Fatal("an editor was denied workflow:read, so the undefined-role guard is eating real roles")
	}
}
