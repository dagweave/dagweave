package compiler_test

import (
	"encoding/json"
	"os"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
)

// At run time a task only sees its ancestors' outputs (Argo's dag.go,
// buildLocalScopeFromTask). The validator takes all three shapes, so depends,
// which comes from the canvas edges, is what decides whether the read resolves.
func TestReferencedStepIsADependencyOnlyWhenDrawn(t *testing.T) {
	const say = `{"name":"say","script":{"image":"alpine:3.20","command":["sh"],"source":"echo hi"}}`
	node := func(id, when string) string {
		n := `{"id":"` + id + `","typeId":"raw-template","raw":` + say + `,"position":{"x":0,"y":0}`
		if when != "" {
			n += `,"when":"` + when + `"`
		}
		return n + `}`
	}
	edge := func(from, to string) string {
		return `{"id":"` + from + to + `","kind":"control","from":{"nodeId":"` + from + `","port":"run-after"},"to":{"nodeId":"` + to + `","port":"run-after"}}`
	}
	const reads = "{{tasks.a.outputs.result}} == hi"
	cases := []struct {
		name, nodes, edges, depends string
	}{
		{"a step drawn straight into the one reading it", node("a", "") + "," + node("b", reads), edge("a", "b"), "a"},
		{"a step upstream through another", node("a", "") + "," + node("c", "") + "," + node("b", reads), edge("a", "c") + "," + edge("c", "b"), "c"},
		// The editor draws this line amber and offers Run after a.
		{"a step with no line into the one reading it", node("a", "") + "," + node("b", reads), "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := `{"workflowId":"refs","name":"refs","kind":"Workflow","nodes":[` + c.nodes + `],"edges":[` + c.edges + `]}`
			out, err := compiler.Compile([]byte(doc))
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			if got := argoRefuses(t, out, nil, nil); got != "" {
				t.Errorf("Argo refuses: %s\n%s", got, out)
			}
			var wf wfv1.Workflow
			if err := yaml.Unmarshal(out, &wf); err != nil {
				t.Fatal(err)
			}
			for _, tmpl := range wf.Spec.Templates {
				for _, task := range dagTasks(tmpl) {
					if task.Name == "b" && task.Depends != c.depends {
						t.Errorf("b depends = %q, want %q", task.Depends, c.depends)
					}
				}
			}
		})
	}
}

func dagTasks(t wfv1.Template) []wfv1.DAGTask {
	if t.DAG == nil {
		return nil
	}
	return t.DAG.Tasks
}

// An imported workflow's references come back with the dependencies that make them resolve.
func TestImportedReferencesKeepTheirDependencies(t *testing.T) {
	for _, f := range []string{"dag-conditional-parameters.yaml", "parameter-aggregation-dag.yaml"} {
		t.Run(f, func(t *testing.T) {
			data, err := os.ReadFile("../corpus/upstream/" + f)
			if err != nil {
				t.Fatal(err)
			}
			wf, err := decompiler.Decompile(data)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(wf)
			if err != nil {
				t.Fatal(err)
			}
			out, err := compiler.Compile(raw)
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			if got := argoRefuses(t, out, nil, nil); got != "" {
				t.Errorf("Argo refuses the round trip: %s", got)
			}
		})
	}
}
