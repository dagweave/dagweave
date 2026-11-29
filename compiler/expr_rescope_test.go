package compiler

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/ir"
)

// Two steps in a row, the second guarded and looped by expressions on the first.
func exprWorkflow(shape string) []byte {
	cfg := json.RawMessage(`{"action":"apply","manifest":"kind: ConfigMap"}`)
	check := ir.Node{
		ID: "check", TypeID: "k8s-resource", Config: cfg,
		When:    `{{=tasks['build-image'].outputs.result == "tasks.x" && tasks.first.status == 'Succeeded'}}`,
		ForEach: &ir.ForEach{Items: `{{=toJson(jsonpath(tasks["build-image"].outputs.result, '$.items'))}}`},
	}
	raw, _ := json.Marshal(ir.Workflow{
		Name:            "e",
		EntrypointShape: shape,
		Nodes: []ir.Node{
			{ID: "first", TypeID: "k8s-resource", Config: cfg},
			{ID: "build-image", TypeID: "k8s-resource", Config: cfg},
			check,
		},
		Edges: []ir.Edge{
			{ID: "e1", Kind: ir.EdgeControl, From: ir.Endpoint{NodeID: "first", Port: "run-after"}, To: ir.Endpoint{NodeID: "build-image", Port: "run-after"}},
			{ID: "e2", Kind: ir.EdgeControl, From: ir.Endpoint{NodeID: "build-image", Port: "run-after"}, To: ir.Endpoint{NodeID: "check", Port: "run-after"}},
		},
	})
	return raw
}

func compiledEntrypoint(t *testing.T, shape string) wfv1.Template {
	t.Helper()
	out, err := Compile(exprWorkflow(shape))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatal(err)
	}
	for _, tmpl := range wft.Spec.Templates {
		if tmpl.Name == wft.Spec.Entrypoint {
			return tmpl
		}
	}
	t.Fatal("no entrypoint template")
	return wfv1.Template{}
}

// A DAG keeps tasks, because that is its own scope.
func TestExpressionsStayInTaskScopeInADag(t *testing.T) {
	tmpl := compiledEntrypoint(t, ir.ShapeDag)
	if tmpl.DAG == nil {
		t.Fatal("want a dag")
	}
	check := tmpl.DAG.Tasks[2]
	if check.When != `{{=tasks['build-image'].outputs.result == "tasks.x" && tasks.first.status == 'Succeeded'}}` {
		t.Errorf("when = %s", check.When)
	}
	if check.WithParam != `{{=toJson(jsonpath(tasks["build-image"].outputs.result, '$.items'))}}` {
		t.Errorf("withParam = %s", check.WithParam)
	}
}

// Steps read steps.x, so every tasks reference inside an expression moves with
// the plain ones. The quoted "tasks.x" is text and stays.
func TestExpressionsMoveToStepScopeInSteps(t *testing.T) {
	tmpl := compiledEntrypoint(t, ir.ShapeSteps)
	if len(tmpl.Steps) != 3 {
		t.Fatalf("want three step groups, got %d", len(tmpl.Steps))
	}
	check := tmpl.Steps[2].Steps[0]
	if check.When != `{{=steps['build-image'].outputs.result == "tasks.x" && steps.first.status == 'Succeeded'}}` {
		t.Errorf("when = %s", check.When)
	}
	if check.WithParam != `{{=toJson(jsonpath(steps["build-image"].outputs.result, '$.items'))}}` {
		t.Errorf("withParam = %s", check.WithParam)
	}
}

// withItems values are JSON, so an escaped quote in one must not stop the rewrite.
func TestWithItemsExpressionsMoveToStepScope(t *testing.T) {
	step := stepFromTask(wfv1.DAGTask{
		Name: "s",
		WithItems: []wfv1.Item{
			{Value: json.RawMessage(`"{{=tasks[\"a-b\"].outputs.result}}"`)},
			{Value: json.RawMessage(`{"k":"{{=tasks.a.id}}","n":1}`)},
			{Value: json.RawMessage(`"plain"`)},
		},
		Arguments: wfv1.Arguments{Parameters: []wfv1.Parameter{{
			Name:      "p",
			ValueFrom: &wfv1.ValueFrom{Expression: `tasks['a-b'].outputs.result + "tasks.x"`},
		}}},
	})
	for i, want := range []string{`"{{=steps[\"a-b\"].outputs.result}}"`, `{"k":"{{=steps.a.id}}","n":1}`, `"plain"`} {
		if got := string(step.WithItems[i].Value); got != want {
			t.Errorf("item %d = %s, want %s", i, got, want)
		}
	}
	if got := step.Arguments.Parameters[0].ValueFrom.Expression; got != `steps['a-b'].outputs.result + "tasks.x"` {
		t.Errorf("valueFrom.expression = %s", got)
	}
}
