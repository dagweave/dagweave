package authz

import (
	"context"
	"testing"
)

// roleTableFGA answers Check the way model.fga does for a team relation: the
// contextual role edge the checker sent decides, so the mapping in fgaRelation is
// what the test exercises and not a preset answer.
type roleTableFGA struct {
	fakeFGA
	holders map[string][]Role
}

func (f *roleTableFGA) Check(ctx context.Context, user, relation, object string, contextual []ContextualTuple) (bool, error) {
	f.fakeFGA.Check(ctx, user, relation, object, contextual)
	for _, r := range f.holders[relation] {
		if hasTuple(contextual, user, r.String(), object) {
			return true, nil
		}
	}
	return false, nil
}

// The live backend is OpenFGA, and it does not read actionCapability. Enrolling a
// cluster has to reach can_delete there as well, or editors enrol clusters on the
// backend that runs in production while the embedded one refuses them.
func TestFGAConnectorCreateDeniesEditorsAndAllowsAdmins(t *testing.T) {
	model := map[string][]Role{
		"can_read":   {RoleViewer, RoleEditor, RoleAdmin, RoleOwner},
		"can_write":  {RoleEditor, RoleAdmin, RoleOwner},
		"can_delete": {RoleAdmin, RoleOwner},
	}
	for _, tc := range []struct {
		role Role
		act  Action
		want bool
	}{
		{RoleViewer, ActionConnectorCreate, false},
		{RoleEditor, ActionConnectorCreate, false},
		{RoleAdmin, ActionConnectorCreate, true},
		{RoleOwner, ActionConnectorCreate, true},
		// The other way: a verb that stays on can_write is still open to editors, so
		// the denial above comes from the mapping and not from a backend that refuses all.
		{RoleEditor, ActionWorkflowCreate, true},
	} {
		fake := &roleTableFGA{holders: model}
		c := NewFGA(fake, staticMembers{role: tc.role}, staticOwner{team: "T"}, nil, true)
		obj := Object{Type: "connector"}
		if tc.act == ActionWorkflowCreate {
			obj = Object{Type: "workflow"}
		}
		got, err := c.Can(context.Background(), Subject{UserID: "U"}, tc.act, obj)
		if err != nil {
			t.Fatalf("role %q %v: Can: %v", tc.role, tc.act, err)
		}
		if got != tc.want {
			t.Fatalf("role %q %v on FGA = %v (relation %s), want %v", tc.role, tc.act, got, fake.relation, tc.want)
		}
		if tc.act == ActionConnectorCreate && RoleAllows(tc.role, tc.act) != got {
			t.Fatalf("role %q: FGA says %v and the role table says %v", tc.role, got, RoleAllows(tc.role, tc.act))
		}
	}
}
