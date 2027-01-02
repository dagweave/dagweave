package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

// tupleFGA holds grants outside auth's store, as OpenFGA does.
type tupleFGA map[[3]string]bool

func (f tupleFGA) Check(context.Context, string, string, string, []authz.ContextualTuple) (bool, error) {
	return true, nil
}

func (f tupleFGA) Write(_ context.Context, user, relation, object string) error {
	f[[3]string{user, relation, object}] = true
	return nil
}

// Delete refuses a tuple it does not hold, as OpenFGA does.
func (f tupleFGA) Delete(_ context.Context, user, relation, object string) error {
	k := [3]string{user, relation, object}
	if !f[k] {
		return errors.New("no such tuple")
	}
	delete(f, k)
	return nil
}

func (f tupleFGA) Read(_ context.Context, object string) ([]authz.Grantee, error) {
	var out []authz.Grantee
	for k := range f {
		if k[2] != object {
			continue
		}
		if id, ok := strings.CutPrefix(k[0], "group:"); ok {
			out = append(out, authz.Grantee{GroupID: strings.TrimSuffix(id, "#member"), Relation: k[1]})
		} else {
			out = append(out, authz.Grantee{UserID: strings.TrimPrefix(k[0], "user:"), Relation: k[1]})
		}
	}
	return out, nil
}

func TestDeletingAGroupRevokesItsGrantsHeldOutsideAuth(t *testing.T) {
	s, mem, _ := groupsServer(t)
	tuples := tupleFGA{}
	s.Authz = authz.NewFGA(tuples, nil, nil, nil, true)
	gid := createGroupAs(t, s, "alice", "acme", "data")
	kept := createGroupAs(t, s, "alice", "acme", "ops")

	s.Connectors = mem
	connectorID, _, err := mem.CreateConnector("acme", "prod")
	if err != nil {
		t.Fatal(err)
	}
	obj := authz.Object{Type: "connector", ID: connectorID}
	for _, id := range []string{gid, kept} {
		for _, rel := range []string{"viewer", authz.RelationDispatcher} {
			if err := s.Authz.Grant(context.Background(), obj, rel, authz.Subject{GroupID: id}); err != nil {
				t.Fatal(err)
			}
		}
	}
	w := httptest.NewRecorder()
	s.deleteGroup(w, groupReq(http.MethodDelete, "", "alice", "acme", gid, ""))
	if w.Code != http.StatusNoContent {
		t.Fatalf("deleteGroup: status %d: %s", w.Code, w.Body.String())
	}
	left, err := s.Authz.GrantsFor(context.Background(), obj)
	if err != nil || len(left) != 2 {
		t.Fatalf("grants after delete = %v, %v; want only the other group's two", left, err)
	}
	for _, g := range left {
		if g.GroupID != kept {
			t.Fatalf("grant left for the deleted group: %v", g)
		}
	}
}
