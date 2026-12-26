package authz

import (
	"context"
	"testing"
)

// Adding a cluster is admin-and-owner work, the same row as removing one, on both
// backends. connector:create used to fall to capWrite on the embedded backend and to
// team can_write on FGA, so an editor could enrol a cluster the docs say is admin-only.
func TestConnectorCreateFollowsDeleteForEveryRole(t *testing.T) {
	obj := Object{Type: "connector"}
	for _, role := range []Role{RoleNone, RoleViewer, RoleEditor, RoleAdmin, RoleOwner} {
		want := RoleAllows(role, ActionConnectorDelete)
		if got := RoleAllows(role, ActionConnectorCreate); got != want {
			t.Fatalf("role %q: RoleAllows(connector:create) = %v, connector:delete = %v", role, got, want)
		}
		c := newChecker(fakeMembers{"t1": {"u1": role}}, fakeOwners{obj: "t1"}, memTuples{})
		got, err := c.Can(context.Background(), Subject{UserID: "u1"}, ActionConnectorCreate, obj)
		if err != nil {
			t.Fatalf("role %q: Can: %v", role, err)
		}
		if got != want {
			t.Fatalf("role %q: embedded connector:create = %v, want %v", role, got, want)
		}
	}
}

func TestFGAConnectorCreateChecksCanDeleteOnTheTeam(t *testing.T) {
	objRel, teamRel, teamScoped := fgaRelation(ActionConnectorCreate)
	if objRel != "" || teamRel != "can_delete" || !teamScoped {
		t.Fatalf("fgaRelation(connector:create) = %q, %q, %v; want team can_delete", objRel, teamRel, teamScoped)
	}
	fake := &fakeFGA{allowed: true}
	c := NewFGA(fake, staticMembers{role: RoleEditor}, staticOwner{team: "T"}, nil, true)
	if _, err := c.Can(context.Background(), Subject{UserID: "u1"}, ActionConnectorCreate, Object{Type: "connector"}); err != nil {
		t.Fatalf("Can: %v", err)
	}
	if fake.object != "team:T" || fake.relation != "can_delete" {
		t.Fatalf("checked %s %s, want team:T can_delete", fake.object, fake.relation)
	}
}

// A per-connector Can edit grantee (an editor tuple on one connector) reaches the
// delete verb on the embedded backend only if the tuple's role carries it. This pins
// what the embedded backend does today so the FGA/embedded difference stays visible;
// it is filed as an issue and not changed here.
func TestPerConnectorEditorTupleOnEmbedded(t *testing.T) {
	ctx := context.Background()
	tuples := memTuples{}
	c := newChecker(fakeMembers{"t1": {}}, fakeOwners{conn: "t1"}, tuples)
	_ = tuples.Put(ctx, conn, RoleEditor.String(), Subject{UserID: "u1"})
	wantDelete := RoleAllows(RoleEditor, ActionConnectorDelete)
	got, err := c.Can(ctx, Subject{UserID: "u1"}, ActionConnectorDelete, conn)
	if err != nil {
		t.Fatalf("Can: %v", err)
	}
	if got != wantDelete {
		t.Fatalf("embedded editor tuple connector:delete = %v, want the role table's %v", got, wantDelete)
	}
}
