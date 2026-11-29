package decompiler

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"sigs.k8s.io/yaml"
)

const sharedSayTemplate = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: hello
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: say
      - name: b
        template: say
        depends: a
  - name: say
    container:
      image: alpine
      command: [echo, hi]
`

func compileAgain(t *testing.T, src []byte) (*ir.Workflow, wfv1.WorkflowTemplate) {
	t.Helper()
	wf, err := Decompile(src)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatal(err)
	}
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatal(err)
	}
	return wf, wft
}

func TestImportedTemplateNamesSurviveTheRoundTrip(t *testing.T) {
	wf, wft := compileAgain(t, []byte(sharedSayTemplate))
	for _, n := range wf.Nodes {
		if n.TypeID == "raw-template" {
			t.Errorf("node %q came in raw, so this is not testing the typed path", n.ID)
		}
	}
	var names []string
	for _, tmpl := range wft.Spec.Templates {
		names = append(names, tmpl.Name)
	}
	if len(names) != 2 || names[0] != "main" || names[1] != "say" {
		t.Errorf("templates = %v, want [main say]", names)
	}
	for _, task := range wft.Spec.Templates[0].DAG.Tasks {
		if task.Template != "say" {
			t.Errorf("task %q calls %q, want say", task.Name, task.Template)
		}
	}

	out, err := yaml.Marshal(wft)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := compileAgain(t, out)
	for _, n := range again.Nodes {
		if n.TypeID == "raw-template" {
			t.Errorf("node %q went raw on the second import", n.ID)
		}
	}
	if _, kept := wft.Annotations[ir.StepTypesAnnotation]; !kept {
		t.Errorf("the compiled manifest does not say what type %q is", "say")
	}
	if again.Settings != nil && again.Settings.Annotations[ir.StepTypesAnnotation] != "" {
		t.Errorf("the step types annotation was carried into the workflow's own annotations")
	}
}

func TestCanvasStepsAreNamedAfterTheirLabels(t *testing.T) {
	src := `{"workflowId":"w","name":"labels","nodes":[
		{"id":"node_abc123_1","typeId":"run-script","label":"Script","config":{"language":"sh","source":"echo 1"},"position":{"x":0,"y":0}},
		{"id":"node_abc123_2","typeId":"run-script","label":"Script","config":{"language":"sh","source":"echo 2"},"position":{"x":0,"y":0}},
		{"id":"node_abc123_3","typeId":"run-script","name":"Build image","label":"Script","config":{"language":"sh","source":"echo 3"},"position":{"x":0,"y":0}},
		{"id":"node_abc123_4","typeId":"run-script","name":"Build again","label":"Script","config":{"language":"sh","source":"echo 3"},"position":{"x":0,"y":0}}
	],"edges":[]}`
	out, err := compiler.Compile([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatal(err)
	}
	tasks := map[string]string{}
	for _, task := range wft.Spec.Templates[0].DAG.Tasks {
		tasks[task.Name] = task.Template
	}
	want := map[string]string{"script": "script", "script-2": "script-2", "build-image": "build-image", "build-again": "build-image"}
	for task, tmpl := range want {
		if tasks[task] != tmpl {
			t.Errorf("task %q calls %q, want %q (all tasks: %v)", task, tasks[task], tmpl, tasks)
		}
	}
}
