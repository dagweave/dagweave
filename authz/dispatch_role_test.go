// A dispatch grant that names a team role, decided by both backends from one table so
// they cannot come to differ.
package authz

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// modelFGA is an FGAClient that evaluates model.fga itself, so a check here is decided
// by the model's own text. It knows the three forms the model uses: a direct
// assignment, a relation on the same object and a relation through owner_team.
type modelFGA struct {
	defs   map[string]string // "type#relation" to its definition
	tuples []ContextualTuple
}

func newModelFGA(dsl string) *modelFGA {
	m := &modelFGA{defs: map[string]string{}}
	typ := ""
	for _, line := range strings.Split(dsl, "\n") {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "type "); ok {
			typ = name
		} else if def, ok := strings.CutPrefix(line, "define "); ok {
			relation, expr, _ := strings.Cut(def, ": ")
			m.defs[typ+"#"+relation] = expr
		}
	}
	return m
}

// assignable reports whether the model lets relation on object name user directly.
func (m *modelFGA) assignable(user, relation, object string) bool {
	expr := m.defs[typeOf(object)+"#"+relation]
	_, list, _ := strings.Cut(expr, "[")
	list, _, _ = strings.Cut(list, "]")
	want := typeOf(user)
	if _, userset, ok := strings.Cut(user, "#"); ok {
		want += "#" + userset
	}
	return slices.Contains(strings.Split(list, ", "), want)
}

func typeOf(object string) string {
	typ, _, _ := strings.Cut(object, ":")
	return typ
}

func (m *modelFGA) Check(_ context.Context, user, relation, object string, contextual []ContextualTuple) (bool, error) {
	tuples := append(slices.Clone(m.tuples), contextual...)
	for _, c := range contextual {
		if !m.assignable(c.User, c.Relation, c.Object) {
			return false, fmt.Errorf("the model refuses the contextual tuple %+v", c)
		}
	}
	return m.holds(tuples, user, relation, object), nil
}

func (m *modelFGA) holds(tuples []ContextualTuple, user, relation, object string) bool {
	expr := m.defs[typeOf(object)+"#"+relation]
	if _, rest, ok := strings.Cut(expr, "]"); ok {
		for _, t := range tuples {
			if t.Relation != relation || t.Object != object || !m.assignable(t.User, relation, object) {
				continue
			}
			set, userset, isSet := strings.Cut(t.User, "#")
			if t.User == user || isSet && m.holds(tuples, user, userset, set) {
				return true
			}
		}
		expr = strings.TrimPrefix(rest, " or ")
	}
	for _, term := range strings.Split(expr, " or ") {
		if target, via, ok := strings.Cut(term, " from "); ok {
			for _, t := range tuples {
				if t.Relation == via && t.Object == object && m.holds(tuples, user, target, t.User) {
					return true
				}
			}
		} else if term != "" && m.holds(tuples, user, term, object) {
			return true
		}
	}
	return false
}

func (m *modelFGA) Write(_ context.Context, user, relation, object string) error {
	if !m.assignable(user, relation, object) {
		return fmt.Errorf("the model has no %s on %s for %s", relation, object, user)
	}
	m.tuples = append(m.tuples, ContextualTuple{User: user, Relation: relation, Object: object})
	return nil
}

func (m *modelFGA) Delete(_ context.Context, user, relation, object string) error {
	m.tuples = slices.DeleteFunc(m.tuples, func(t ContextualTuple) bool {
		return t == ContextualTuple{User: user, Relation: relation, Object: object}
	})
	return nil
}

func (m *modelFGA) Read(context.Context, string) ([]Grantee, error) { return nil, nil }

// onBothBackends runs fn against the embedded checker and the OpenFGA one.
func onBothBackends(t *testing.T, members Memberships, owners Ownership, fn func(*testing.T, Checker)) {
	t.Helper()
	t.Run("embedded", func(t *testing.T) { fn(t, NewEmbedded(memTuples{}, members, owners, nil)) })
	t.Run("fga", func(t *testing.T) { fn(t, NewFGA(newModelFGA(ModelDSL), members, owners, nil, true)) })
}

func mustGrant(t *testing.T, c Checker, obj Object, sub Subject) {
	t.Helper()
	if err := c.Grant(context.Background(), obj, RelationDispatcher, sub); err != nil {
		t.Fatalf("Grant %+v on %+v: %v", sub, obj, err)
	}
}

func canDispatch(t *testing.T, c Checker, user string, obj Object) bool {
	t.Helper()
	ok, err := c.Can(context.Background(), Subject{UserID: user}, ActionNamespaceDispatch, obj)
	if err != nil {
		t.Fatalf("Can(%s, dispatch, %+v): %v", user, obj, err)
	}
	return ok
}

// A grant to a role covers that role and every role above it, on a namespace and on a
// whole cluster, and covers neither a viewer nor somebody who is not on the team.
func TestDispatchRoleCoversThatRoleAndAbove(t *testing.T) {
	members := fakeMembers{"t1": {
		"viewer": RoleViewer, "editor": RoleEditor, "admin": RoleAdmin, "owner": RoleOwner,
	}}
	for _, obj := range []Object{ns, {Type: "connector", ID: "c1"}} {
		for granted, covered := range map[Role][]string{
			RoleEditor: {"editor", "admin", "owner"},
			RoleAdmin:  {"admin", "owner"},
			RoleOwner:  {"owner"},
		} {
			t.Run(obj.Type+"/"+granted.String(), func(t *testing.T) {
				onBothBackends(t, members, fakeOwners{obj: "t1"}, func(t *testing.T, c Checker) {
					mustGrant(t, c, obj, Subject{TeamID: "t1", Role: granted})
					for _, user := range []string{"stranger", "viewer", "editor", "admin", "owner"} {
						if got, want := canDispatch(t, c, user, obj), slices.Contains(covered, user); got != want {
							t.Errorf("a grant to %s: %s may run = %v, want %v", granted, user, got, want)
						}
					}
				})
			})
		}
	}
}

// The grant follows the role: whoever gets it later is covered, and whoever drops below
// it or leaves the team is not, with nobody touching the grant.
func TestDispatchRoleFollowsARoleChange(t *testing.T) {
	roles := map[string]Role{}
	onBothBackends(t, fakeMembers{"t1": roles}, fakeOwners{ns: "t1"}, func(t *testing.T, c Checker) {
		mustGrant(t, c, ns, Subject{TeamID: "t1", Role: RoleAdmin})
		for _, step := range []struct {
			role Role
			want bool
		}{{RoleNone, false}, {RoleViewer, false}, {RoleAdmin, true}, {RoleOwner, true}, {RoleEditor, false}, {RoleAdmin, true}, {RoleNone, false}} {
			roles["u"] = step.role
			if got := canDispatch(t, c, "u", ns); got != step.want {
				t.Errorf("as %q: may run = %v, want %v", step.role, got, step.want)
			}
		}
	})
}

// The owner of one team gets nothing from a grant to another team's role. Neither does
// anybody from a tuple that names another team on this team's object, however it got there.
func TestDispatchRoleNeverReachesAnotherTeam(t *testing.T) {
	members := fakeMembers{"t1": {"ours": RoleOwner}, "t2": {"theirs": RoleOwner, "ours": RoleViewer}}
	other := Object{Type: "namespace", ID: "scope-2"}
	onBothBackends(t, members, fakeOwners{ns: "t1", other: "t2"}, func(t *testing.T, c Checker) {
		mustGrant(t, c, ns, Subject{TeamID: "t1", Role: RoleEditor})
		if !canDispatch(t, c, "ours", ns) {
			t.Error("the team's own owner was refused")
		}
		if canDispatch(t, c, "theirs", ns) {
			t.Error("another team's owner was let in")
		}
		if canDispatch(t, c, "ours", other) || canDispatch(t, c, "theirs", other) {
			t.Error("the grant reached an object nobody granted")
		}
		mustGrant(t, c, other, Subject{TeamID: "t1", Role: RoleEditor})
		if canDispatch(t, c, "ours", other) || canDispatch(t, c, "theirs", other) {
			t.Error("a tuple naming another team's role opened this team's object")
		}
	})
}

// Revoking one role's grant ends it, and leaves another role's grant on the same object.
func TestDispatchRoleRevoke(t *testing.T) {
	members := fakeMembers{"t1": {"editor": RoleEditor, "owner": RoleOwner}}
	onBothBackends(t, members, fakeOwners{ns: "t1"}, func(t *testing.T, c Checker) {
		mustGrant(t, c, ns, Subject{TeamID: "t1", Role: RoleEditor})
		mustGrant(t, c, ns, Subject{TeamID: "t1", Role: RoleOwner})
		revoke := func(r Role) {
			t.Helper()
			if err := c.Revoke(context.Background(), ns, RelationDispatcher, Subject{TeamID: "t1", Role: r}); err != nil {
				t.Fatalf("Revoke %s: %v", r, err)
			}
		}
		revoke(RoleEditor)
		if canDispatch(t, c, "editor", ns) {
			t.Error("an editor still runs after the editor grant was revoked")
		}
		if !canDispatch(t, c, "owner", ns) {
			t.Error("revoking the editor grant took the owner grant with it")
		}
		revoke(RoleOwner)
		if canDispatch(t, c, "owner", ns) {
			t.Error("the owner still runs after the last grant was revoked")
		}
	})
}

// Running is all a role grant gives. An editor covered by one gains no other action on
// the cluster, and the grant answers no check that names no object.
func TestDispatchRoleGivesDispatchOnly(t *testing.T) {
	obj := Object{Type: "connector", ID: "c1"}
	onBothBackends(t, fakeMembers{"t1": {"u": RoleEditor}}, fakeOwners{obj: "t1", {Type: "connector"}: "t1"}, func(t *testing.T, c Checker) {
		before := map[Action]bool{}
		acts := []Action{ActionConnectorRead, ActionConnectorWrite, ActionConnectorDelete, ActionConnectorLogs, ActionMemberManage, ActionBillingManage}
		for _, act := range acts {
			before[act], _ = c.Can(context.Background(), Subject{UserID: "u"}, act, obj)
		}
		mustGrant(t, c, obj, Subject{TeamID: "t1", Role: RoleEditor})
		for _, act := range acts {
			if got, err := c.Can(context.Background(), Subject{UserID: "u"}, act, obj); err != nil || got != before[act] {
				t.Errorf("%s = %v, %v after the grant and %v before it", act, got, err, before[act])
			}
		}
		if canDispatch(t, c, "u", Object{Type: "connector"}) {
			t.Error("a check naming no object was allowed")
		}
	})
}

// A stored role nobody defined, and a tuple naming a role that is not offered, open nothing.
func TestDispatchRoleRefusesWhatIsNotOffered(t *testing.T) {
	for _, name := range []string{"viewer", "", "Editor", "superuser", "editor_or_above"} {
		if r, ok := ParseDispatchRole(name); ok || r != RoleNone {
			t.Errorf("ParseDispatchRole(%q) = %v, %v; want it refused", name, r, ok)
		}
	}
	for _, want := range DispatchRoles {
		if r, ok := ParseDispatchRole(want.String()); !ok || r != want {
			t.Errorf("ParseDispatchRole(%q) = %v, %v", want, r, ok)
		}
	}
	for _, granted := range []Role{RoleNone, RoleViewer, RoleOwner + 1} {
		if RoleOwner.CoversDispatchGrant(granted) {
			t.Errorf("a grant naming %d covers the owner", granted)
		}
	}
	// A viewer tuple cannot come from the API. Written by hand, it still opens nothing.
	tuples := memTuples{}
	tuples[tkey(ns, RelationDispatcher, Subject{TeamID: "t1", Role: RoleViewer})] = true
	c := NewEmbedded(tuples, fakeMembers{"t1": {"v": RoleViewer, "o": RoleOwner}}, fakeOwners{ns: "t1"}, nil)
	if canDispatch(t, c, "v", ns) || canDispatch(t, c, "o", ns) {
		t.Error("a stored viewer grant let somebody run")
	}
	// Nor does a tuple on no object at all, which would otherwise answer every collection check.
	every := Object{Type: "namespace"}
	tuples[tkey(every, RelationDispatcher, Subject{TeamID: "t1", Role: RoleEditor})] = true
	c = NewEmbedded(tuples, fakeMembers{"t1": {"o": RoleOwner}}, fakeOwners{every: "t1"}, nil)
	if canDispatch(t, c, "o", every) {
		t.Error("a tuple on no object let the owner run")
	}
	if err := newModelFGA(ModelDSL).Write(context.Background(), "team:t1#viewer", RelationDispatcher, "namespace:scope-1"); err == nil {
		t.Error("model.fga accepts a dispatcher tuple for every viewer")
	}
}

// failingTuples answers a role lookup with an error, as a lost database would.
type failingTuples struct{ memTuples }

func (f failingTuples) Has(ctx context.Context, obj Object, relation string, sub Subject) (bool, error) {
	if sub.IsRole() {
		return false, errors.New("connection refused")
	}
	return f.memTuples.Has(ctx, obj, relation, sub)
}

func TestDispatchRoleLookupFailureIsNotAnAllow(t *testing.T) {
	c := NewEmbedded(failingTuples{memTuples{}}, fakeMembers{"t1": {"u": RoleOwner}}, fakeOwners{ns: "t1"}, nil)
	if ok, err := c.Can(context.Background(), Subject{UserID: "u"}, ActionNamespaceDispatch, ns); ok || err == nil {
		t.Fatalf("Can = %v, %v; want the lookup's error", ok, err)
	}
}

// Every role on offer has a userset in model.fga, reads back as itself, and is
// assignable on both kinds of target.
func TestDispatchRoleUsersetsMatchTheModel(t *testing.T) {
	m := newModelFGA(ModelDSL)
	for _, role := range DispatchRoles {
		user := fgaSubject(Subject{TeamID: "t1", Role: role})
		_, userset, _ := strings.Cut(user, "#")
		if back, ok := RoleOfUserset(userset); !ok || back != role {
			t.Errorf("RoleOfUserset(%q) = %v, %v; want %v", userset, back, ok, role)
		}
		for _, object := range []string{"namespace:s", "connector:c"} {
			if !m.assignable(user, RelationDispatcher, object) {
				t.Errorf("model.fga does not take %s as a dispatcher of %s", user, object)
			}
		}
	}
	if r, ok := RoleOfUserset("viewer"); ok || r != RoleNone {
		t.Errorf("RoleOfUserset(viewer) = %v, %v; want it refused", r, ok)
	}
}
