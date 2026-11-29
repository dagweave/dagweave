package auth

import (
	"context"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

// TestMemoryTupleStore exercises the real MemoryStore relation_tuples impl behind
// authz.TupleStore: put/has/delete round-trip and subject-scoped listing.
func TestMemoryTupleStore(t *testing.T) {
	var ts authz.TupleStore = NewMemoryStore()
	ctx := context.Background()
	obj := authz.Object{Type: "workflow", ID: "w1"}
	sub := authz.Subject{UserID: "u1"}

	if ok, _ := ts.Has(ctx, obj, RoleEditor.String(), sub); ok {
		t.Fatal("Has before Put = true, want false")
	}
	if err := ts.Put(ctx, obj, RoleEditor.String(), sub); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if ok, err := ts.Has(ctx, obj, RoleEditor.String(), sub); err != nil || !ok {
		t.Fatalf("Has after Put = %v (err %v), want true", ok, err)
	}

	pairs, err := ts.ListForSubject(ctx, sub, "workflow")
	if err != nil {
		t.Fatalf("ListForSubject: %v", err)
	}
	if len(pairs) != 1 || pairs[0].ObjectID != "w1" || pairs[0].Relation != RoleEditor.String() {
		t.Fatalf("ListForSubject = %v, want [{w1 editor}]", pairs)
	}
	// A different object type is not returned.
	if p, _ := ts.ListForSubject(ctx, sub, "connector"); len(p) != 0 {
		t.Fatalf("ListForSubject(connector) = %v, want empty", p)
	}

	if err := ts.Delete(ctx, obj, RoleEditor.String(), sub); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if ok, _ := ts.Has(ctx, obj, RoleEditor.String(), sub); ok {
		t.Fatal("Has after Delete = true, want false")
	}
}

// TestMemoryTupleStoreListForObject exercises the object-scoped listing that backs
// GrantsFor: every (user, relation) tuple on one object, and only that object.
func TestMemoryTupleStoreListForObject(t *testing.T) {
	var ts authz.TupleStore = NewMemoryStore()
	ctx := context.Background()
	obj := authz.Object{Type: "workflow", ID: "w1"}

	if g, _ := ts.ListForObject(ctx, obj); len(g) != 0 {
		t.Fatalf("ListForObject before Put = %v, want empty", g)
	}
	if err := ts.Put(ctx, obj, RoleViewer.String(), authz.Subject{UserID: "u1"}); err != nil {
		t.Fatalf("Put u1: %v", err)
	}
	if err := ts.Put(ctx, obj, RoleEditor.String(), authz.Subject{UserID: "u2"}); err != nil {
		t.Fatalf("Put u2: %v", err)
	}
	// A tuple on a different object must not leak into this object's listing.
	if err := ts.Put(ctx, authz.Object{Type: "workflow", ID: "w2"}, RoleEditor.String(), authz.Subject{UserID: "u3"}); err != nil {
		t.Fatalf("Put w2: %v", err)
	}

	got := map[string]string{}
	grantees, err := ts.ListForObject(ctx, obj)
	if err != nil {
		t.Fatalf("ListForObject: %v", err)
	}
	for _, g := range grantees {
		got[g.UserID] = g.Relation
	}
	if len(got) != 2 || got["u1"] != RoleViewer.String() || got["u2"] != RoleEditor.String() {
		t.Fatalf("ListForObject = %v, want {u1:viewer u2:editor}", got)
	}
}
