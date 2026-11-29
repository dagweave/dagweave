// Pins grantableRelations against authz.ModelDSL, the model the checker enforces.
// If the two drift apart the API can accept a runner grant on a template: the type
// check and the relation check each pass on their own, and the embedded tuple store
// writes what it is given.
package api

import (
	"strings"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

// modelRelations maps each type in the DSL to the relations it defines.
func modelRelations(t *testing.T) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	current := ""
	for _, line := range strings.Split(authz.ModelDSL, "\n") {
		trimmed := strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(trimmed, "type "); ok {
			current = strings.TrimSpace(name)
			out[current] = map[string]bool{}
			continue
		}
		if rel, ok := strings.CutPrefix(trimmed, "define "); ok && current != "" {
			name, _, found := strings.Cut(rel, ":")
			if found {
				out[current][strings.TrimSpace(name)] = true
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("parsed no types out of authz.ModelDSL, so this test proves nothing")
	}
	return out
}

func TestGrantableRelationsExistInTheModel(t *testing.T) {
	model := modelRelations(t)

	for objType, relations := range grantableRelations {
		if _, ok := model[objType]; !ok {
			t.Errorf("grantable type %q is not a type in the model", objType)
			continue
		}
		for relation := range relations {
			if !model[objType][relation] {
				t.Errorf("%s is grantable with relation %q, which the model does not define on it",
					objType, relation)
			}
		}
	}
}

// Every type the share routes mount must carry a relation table, or the pair
// check silently refuses every grant on it.
func TestEveryGrantableTypeHasRelations(t *testing.T) {
	for objType := range grantableTypes {
		if len(grantableRelations[objType]) == 0 {
			t.Errorf("grantable type %q has no relations, so no grant on it can succeed", objType)
		}
	}
	for objType := range grantableRelations {
		if !grantableTypes[objType] {
			t.Errorf("relations declared for %q, which is not a grantable type", objType)
		}
	}
}

// The regression this file guards: run is a workflow-only relation.
func TestRunnerIsWorkflowOnly(t *testing.T) {
	if !grantableRelations["workflow"][authz.RelationRunner] {
		t.Error("workflow should be grantable with runner")
	}
	for _, objType := range []string{"template", "connector"} {
		if grantableRelations[objType][authz.RelationRunner] {
			t.Errorf("%s is grantable with runner, which the model defines only on workflow", objType)
		}
	}
}
