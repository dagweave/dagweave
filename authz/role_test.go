package authz

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"testing"

	transformer "github.com/openfga/language/pkg/go/transformer"
)

// TestParseRole pins the one door into the type, and in particular what it does
// with a string that is not a role. "" and "member" both come back false: an
// absent role is not a role either, so a handler refusing on !ok refuses a
// missing role as well as an undefined one.
func TestParseRole(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Role
		ok   bool
	}{
		{"owner", RoleOwner, true},
		{"admin", RoleAdmin, true},
		{"editor", RoleEditor, true},
		{"viewer", RoleViewer, true},
		// A role name no model defines, which would fail every gated action on the account.
		{"member", RoleNone, false},
		{"", RoleNone, false},
		{"Owner", RoleNone, false},
		{" owner", RoleNone, false},
		{"superadmin", RoleNone, false},
	} {
		got, ok := ParseRole(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseRole(%q) = %v, %v; want %v, %v", tc.in, got, ok, tc.want, tc.ok)
		}
		if ok && got.String() != tc.in {
			t.Errorf("ParseRole(%q).String() = %q, which does not round-trip", tc.in, got.String())
		}
	}
}

// TestRoleNamesAreAssignableTeamRelations is what lets authz/fga.go send a role
// straight to OpenFGA with nothing in between. Every value the type can hold is
// checked, not just the four constants, because Can() sends whatever String()
// returns; an unnamed value has to render as nothing rather than as a relation
// type team would refuse.
func TestRoleNamesAreAssignableTeamRelations(t *testing.T) {
	assignable := assignableTeamRelations()
	for r := 0; r <= math.MaxUint8; r++ {
		name := Role(r).String()
		if name == "" {
			continue
		}
		if !assignable[name] {
			t.Errorf("Role(%d) renders as %q, which model.fga does not mark [user] on type team, so a contextual tuple naming it errors the Check", r, name)
		}
	}
	// The other direction: a relation the model accepts and no role names is a
	// role somebody added to model.fga and not to ParseRole.
	for name := range assignable {
		if _, ok := ParseRole(name); !ok {
			t.Errorf("model.fga accepts %q on type team and ParseRole does not know it", name)
		}
	}
}

// assignableTeamRelations reads out of model.fga the relations type team takes a
// direct [user] tuple on. "member" is in that model as a computed rollup and is
// not one of them.
func assignableTeamRelations() map[string]bool {
	raw, err := transformer.TransformDSLToJSON(ModelDSL)
	if err != nil {
		panic("model.fga does not transform: " + err.Error())
	}
	var model struct {
		TypeDefinitions []struct {
			Type     string `json:"type"`
			Metadata struct {
				Relations map[string]struct {
					DirectlyRelatedUserTypes []struct {
						Type string `json:"type"`
					} `json:"directly_related_user_types"`
				} `json:"relations"`
			} `json:"metadata"`
		} `json:"type_definitions"`
	}
	if err := json.Unmarshal([]byte(raw), &model); err != nil {
		panic("transformed model.fga does not parse: " + err.Error())
	}
	out := map[string]bool{}
	for _, td := range model.TypeDefinitions {
		if td.Type != "team" {
			continue
		}
		for name, meta := range td.Metadata.Relations {
			for _, u := range meta.DirectlyRelatedUserTypes {
				if u.Type == "user" {
					out[name] = true
				}
			}
		}
	}
	return out
}

// relation_tuples.relation is unconstrained TEXT and ListObjects hands whatever
// it holds to relationAllows, which is the one place left that turns a string
// into a role. A name that is neither a role nor one of the object-only
// relations has to enumerate nothing; treating it as the cheapest role would
// hand out reads on the strength of a row nobody can account for.
func TestListObjectsIgnoresARelationNobodyDefines(t *testing.T) {
	c := NewEmbedded(nil, fakeMembers{}, fakeOwners{}, nil)
	c.tuples = listTuples{
		{ObjectID: "wf-undefined", Relation: "member"},
		{ObjectID: "wf-blank", Relation: ""},
		{ObjectID: "wf-miscased", Relation: "Editor"},
		{ObjectID: "wf-real", Relation: RoleEditor.String()},
	}
	got, err := c.ListObjects(context.Background(), Subject{UserID: "u2"}, ActionWorkflowRead, "workflow")
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if !slices.Equal(got, []string{"wf-real"}) {
		t.Errorf("ListObjects = %v, want [wf-real]; a relation the model does not define enumerated an object anyway", got)
	}
}
