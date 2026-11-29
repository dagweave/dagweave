package compiler

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/ir"
)

// Argo refuses a DAG task name past 128 characters: workflowFieldMaxLength in
// workflow/validate/validate.go at 4.1.2. A node name gets the same cut as the
// workflow's own, so two nodes sharing a 127-character name cannot come out as
// that name and that name plus -2, which is 129.
func TestALongNodeNameCompilesToATaskNameArgoTakes(t *testing.T) {
	const limit = 128
	fits := strings.Repeat("x", limit-1)
	past := strings.Repeat("y", 300)
	names := compiledTaskNames(t, fits, fits, past+" north", past+" south", "short")
	if len(names) != 5 {
		t.Fatalf("five nodes compiled to %d task names: %q", len(names), names)
	}

	// Argo's workflowFieldNameFmt.
	taskName := regexp.MustCompile(`^[a-zA-Z0-9][-a-zA-Z0-9]*$`)
	seen := map[string]bool{}
	for _, name := range names {
		if len(name) > limit {
			t.Errorf("compiled to a %d-character task name, and Argo refuses one past %d: %q", len(name), limit, name)
		}
		if !taskName.MatchString(name) || strings.Contains(name, "--") {
			t.Errorf("compiled to %q, which is not a task name Argo takes", name)
		}
		if seen[name] {
			t.Errorf("two nodes compiled to the one task name %q", name)
		}
		seen[name] = true
	}
	if !seen[fits] || !seen["short"] {
		t.Errorf("a name that already fits came out changed: %q", names)
	}
}

func compiledTaskNames(t *testing.T, nodeNames ...string) []string {
	t.Helper()
	var nodes []ir.Node
	for i, name := range nodeNames {
		nodes = append(nodes, ir.Node{
			ID:     fmt.Sprintf("n%d", i),
			TypeID: "run-script",
			Name:   name,
			Config: []byte(`{"language":"bash","source":"echo hi"}`),
		})
	}
	out := compileIR(t, ir.Workflow{Name: "tasks", Kind: "Workflow", Nodes: nodes, Edges: []ir.Edge{}})
	var wf wfv1.Workflow
	if err := yaml.Unmarshal(out, &wf); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tmpl := range wf.Spec.Templates {
		if tmpl.DAG != nil {
			for _, task := range tmpl.DAG.Tasks {
				names = append(names, task.Name)
			}
		}
	}
	return names
}

// The API server takes a name up to 253 characters and Argo does not. Its validate
// refuses a Workflow or template name past 63, and a CronWorkflow name past 52 so
// the -<unix time> on each scheduled run still fits (Argo 4.1.2). A 64-character
// Workflow fails and a 53-character cron never runs.
func TestALongCanvasNameCompilesToANameArgoTakes(t *testing.T) {
	for kind, limit := range map[string]int{
		"Workflow":                63,
		"WorkflowTemplate":        63,
		"ClusterWorkflowTemplate": 63,
		"CronWorkflow":            52,
	} {
		t.Run(kind, func(t *testing.T) {
			// The space lands on the last character the cut keeps.
			long := strings.Repeat("x", limit-14) + " " + strings.Repeat("y", 250)
			north := compiledName(t, kind, long+" north")
			south := compiledName(t, kind, long+" south")

			if len(north) > limit {
				t.Errorf("compiled to %d characters, and Argo refuses a %s name past %d: %q", len(north), kind, limit, north)
			}
			if errs := validation.IsDNS1123Label(north); len(errs) > 0 {
				t.Errorf("compiled to %q, which is not a name Kubernetes takes: %v", north, errs)
			}
			if strings.Contains(north, "--") {
				t.Errorf("compiled to %q, and the sanitizer never emits a double dash", north)
			}
			if north == south {
				t.Errorf("two names that differ only past the cut both compiled to %q", north)
			}

			fits := strings.Repeat("z", limit)
			if got := compiledName(t, kind, fits); got != fits {
				t.Errorf("a name that already fits compiled to %q, want it unchanged", got)
			}
		})
	}
}

func compiledName(t *testing.T, kind, name string) string {
	t.Helper()
	out := compileIR(t, ir.Workflow{
		Name: name,
		Kind: kind,
		Nodes: []ir.Node{{
			ID:     "only",
			TypeID: "run-script",
			Config: []byte(`{"language":"bash","source":"echo hi"}`),
		}},
		Edges: []ir.Edge{},
	})
	var doc struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Metadata.Name
}
