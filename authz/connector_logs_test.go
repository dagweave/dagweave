package authz

import (
	"context"
	"testing"
)

// conn is the object under test: a connector owned by team "t1".
var conn = Object{Type: "connector", ID: "c1"}

// Reading a connector's own pod logs is admin-and-owner work. An editor holds
// connector:read and every write verb and must still be refused, which is what
// the docs promise: gated tighter than editing a workflow.
func TestConnectorLogsIsAdminAndOwnerOnly(t *testing.T) {
	owners := fakeOwners{conn: "t1"}
	for role, want := range map[Role]bool{
		RoleViewer: false,
		RoleEditor: false,
		RoleAdmin:  true,
		RoleOwner:  true,
		RoleNone:   false,
	} {
		c := newChecker(fakeMembers{"t1": {"u1": role}}, owners, memTuples{})
		got, err := c.Can(context.Background(), Subject{UserID: "u1"}, ActionConnectorLogs, conn)
		if err != nil {
			t.Fatalf("role %q: Can: %v", role, err)
		}
		if got != want {
			t.Fatalf("role %q: connector:logs = %v, want %v", role, got, want)
		}
	}
}

// The action must not fall out of the verb split as a plain read; that is why it
// is named connector:logs rather than reusing connector:read.
func TestConnectorLogsCapabilityIsNotRead(t *testing.T) {
	if got := actionCapability(ActionConnectorLogs); got == capRead {
		t.Fatal("connector:logs resolved to capRead, which every viewer holds")
	}
	if got, want := actionCapability(ActionConnectorLogs), capClusterAdmin; got != want {
		t.Fatalf("connector:logs capability = %v, want its own admin-and-owner row %v", got, want)
	}
}

// In the fine-grained backend the decision is made against the team, not the
// connector. The object relation that matches capDelete is "deleter", which the
// model defines as "editor or can_delete from owner_team", so deciding on the
// object would let a per-connector editor share carry log access with it.
func TestConnectorLogsIsDecidedAgainstTheTeam(t *testing.T) {
	objRel, teamRel, teamScoped := fgaRelation(ActionConnectorLogs)
	if !teamScoped {
		t.Fatal("connector:logs must be team-scoped so an object share cannot widen it")
	}
	if objRel != "" {
		t.Fatalf("object relation = %q, want none for a team-scoped action", objRel)
	}
	if teamRel != "can_delete" {
		t.Fatalf("team relation = %q, want can_delete (admin or owner)", teamRel)
	}
}

func TestFGAConnectorLogsChecksTheTeamObject(t *testing.T) {
	fake := &fakeFGA{allowed: true}
	c := NewFGA(fake, staticMembers{role: RoleAdmin}, staticOwner{team: "T"}, nil, true)

	ok, err := c.Can(context.Background(), Subject{UserID: "u1"}, ActionConnectorLogs, conn)
	if err != nil || !ok {
		t.Fatalf("Can = %v, %v; want allowed", ok, err)
	}
	if fake.object != "team:T" {
		t.Fatalf("checked object %q, want team:T", fake.object)
	}
	if fake.relation != "can_delete" {
		t.Fatalf("checked relation %q, want can_delete", fake.relation)
	}
	// No owner_team edge is supplied, because the connector object is never consulted.
	if hasTuple(fake.contextual, "team:T", "owner_team", "connector:c1") {
		t.Fatal("a team-scoped check must not supply the connector's owner_team edge")
	}
}

// A seeded/public object is read-only to everyone, and a log read is not a read,
// so it must be refused there too.
func TestConnectorLogsDeniedOnGlobalOwner(t *testing.T) {
	c := newChecker(fakeMembers{}, fakeOwners{}, memTuples{})
	got, err := c.Can(context.Background(), Subject{UserID: "u1"}, ActionConnectorLogs, conn)
	if err != nil {
		t.Fatalf("Can: %v", err)
	}
	if got {
		t.Fatal("connector:logs allowed on a GlobalOwner object")
	}
}

// An explicit admin tuple on one connector is the per-connector grant the
// embedded checker supports; an editor tuple must not carry log access.
func TestConnectorLogsExplicitTuple(t *testing.T) {
	owners := fakeOwners{conn: "t1"}
	tuples := memTuples{}
	ctx := context.Background()
	// u1 is not a member of t1 at all, so only the tuple can let it through.
	c := newChecker(fakeMembers{"t1": {}}, owners, tuples)

	_ = tuples.Put(ctx, conn, RoleEditor.String(), Subject{UserID: "u1"})
	if got, _ := c.Can(ctx, Subject{UserID: "u1"}, ActionConnectorLogs, conn); got {
		t.Fatal("an editor tuple must not grant connector:logs")
	}

	_ = tuples.Put(ctx, conn, RoleAdmin.String(), Subject{UserID: "u1"})
	if got, _ := c.Can(ctx, Subject{UserID: "u1"}, ActionConnectorLogs, conn); !got {
		t.Fatal("an admin tuple must grant connector:logs")
	}
}
