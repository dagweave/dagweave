package authz

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The docs, the share dialog and model.fga all say a per-resource "Can edit"
// grant includes Can delete (and Can run where the type has a runner). These
// tests hold the embedded backend to that, and hold the table it reads to
// model.fga so the two cannot drift apart again.

// editorGrantCases is what an explicit editor tuple on one object gives its
// holder under model.fga: delete on every type that defines a deleter, run on
// the types that define a runner.
var editorGrantCases = map[string]struct{ del, run bool }{
	"workflow":  {true, true},
	"trigger":   {true, true},
	"template":  {true, false},
	"connector": {true, false},
	"saspec":    {true, false},
	"source":    {true, false},
	// No deleter or runner relation in the model, so an editor share holds neither.
	"folder":    {false, false},
	"namespace": {false, false},
}

func editorGrantChecker(typ string, role Role) (*EmbeddedChecker, Object, Subject) {
	obj := Object{Type: typ, ID: "o1"}
	tuples := memTuples{}
	sub := Subject{UserID: "u1"}
	if role == RoleNone {
		tuples[tkey(obj, RoleEditor.String(), sub)] = true
	}
	members := fakeMembers{"t1": {"u1": role}}
	return newChecker(members, fakeOwners{obj: "t1"}, tuples), obj, sub
}

func TestEditorGrantMatchesDocumentedPermissions(t *testing.T) {
	for typ, want := range editorGrantCases {
		c, obj, sub := editorGrantChecker(typ, RoleNone)
		for act, exp := range map[Action]bool{
			Action(typ + ":read"):   true,
			Action(typ + ":write"):  true,
			Action(typ + ":delete"): want.del,
			Action(typ + ":run"):    want.run,
		} {
			if typ == "namespace" && (act == "namespace:read" || act == "namespace:write") {
				continue
			}
			got, err := c.Can(context.Background(), sub, act, obj)
			if err != nil {
				t.Fatal(err)
			}
			if got != exp {
				t.Errorf("editor grant on %s: %s = %v, want %v", typ, act, got, exp)
			}
		}
	}
}

// A grant of Can edit must not carry the admin-only connector log read, and the
// ordinary team editor role must keep being refused every delete.
func TestEditorGrantDoesNotWidenOtherRoles(t *testing.T) {
	c, obj, sub := editorGrantChecker("connector", RoleNone)
	if ok, _ := c.Can(context.Background(), sub, ActionConnectorLogs, obj); ok {
		t.Error("an editor grant on a connector reads its pod logs, which is admin-and-owner only")
	}
	if ok, _ := c.Can(context.Background(), sub, ActionConnectorCreate, obj); ok {
		t.Error("an editor grant on a connector enrolls a cluster, which is admin-and-owner only")
	}
	for typ := range editorGrantCases {
		c, obj, sub := editorGrantChecker(typ, RoleEditor)
		if ok, _ := c.Can(context.Background(), sub, Action(typ+":delete"), obj); ok {
			t.Errorf("team editor deletes a %s with no grant", typ)
		}
	}
	// A viewer grant never deletes.
	obj = Object{Type: "connector", ID: "o1"}
	tuples := memTuples{tkey(obj, RoleViewer.String(), sub): true}
	v := newChecker(fakeMembers{}, fakeOwners{obj: "t1"}, tuples)
	if ok, _ := v.Can(context.Background(), sub, ActionConnectorDelete, obj); ok {
		t.Error("a viewer grant deletes a connector")
	}
	// The collection check the cluster add/share/remove gate asks stays admin-only.
	e := newChecker(fakeMembers{"t1": {"u1": RoleEditor}}, fakeOwners{{Type: "connector"}: "t1"}, memTuples{})
	if ok, _ := e.Can(context.Background(), sub, ActionConnectorDelete, Object{Type: "connector"}); ok {
		t.Error("an editor passes the collection-level connector:delete check")
	}
}

// editorGrantCases must say what model.fga says: a type's deleter (runner) names
// editor exactly when an editor grant carries delete (run).
func TestEditorGrantCasesMatchModelFGA(t *testing.T) {
	src, err := os.ReadFile("model.fga")
	if err != nil {
		t.Fatal(err)
	}
	typeRe := regexp.MustCompile("^type (\\w+)")
	relRe := regexp.MustCompile("^\\s+define (deleter|runner): (.*)")
	typ := ""
	seen := map[string]struct{ del, run bool }{}
	for _, line := range strings.Split(string(src), "\n") {
		if m := typeRe.FindStringSubmatch(line); m != nil {
			typ = m[1]
		}
		if m := relRe.FindStringSubmatch(line); m != nil {
			s := seen[typ]
			if strings.Contains(" "+m[2]+" ", " editor ") {
				if m[1] == "deleter" {
					s.del = true
				} else {
					s.run = true
				}
			}
			seen[typ] = s
		}
	}
	for typ, want := range editorGrantCases {
		if seen[typ] != want {
			t.Errorf("%s: model.fga implies delete/run from editor = %+v, test table says %+v", typ, seen[typ], want)
		}
	}
	for typ := range seen {
		if _, ok := editorGrantCases[typ]; !ok {
			t.Errorf("model.fga type %s defines deleter or runner but editorGrantCases does not list it", typ)
		}
	}
}
