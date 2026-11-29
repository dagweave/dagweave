// Argo has two orchestration shapes: an ordered list of parallel groups
// (steps:) and explicit per-task dependencies (dag:). The importer flattened
// both into DAG tasks and the compiler only ever emitted dag:, so a steps
// template the user owns came back out as a dag. Close enough to run, but not
// the file they committed, which wrecks GitOps diffs and code review. The shape
// now rides on the IR and the emitter honours it, falling back to dag whenever
// the dependency graph is not a clean series of layers.

package decompiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"sigs.k8s.io/yaml"
)

// roundTripCorpus decompiles a vendored example and compiles it straight back.
func roundTripCorpus(t *testing.T, name string) (*ir.Workflow, *wfv1.Workflow, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "corpus", "upstream", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("%s: decompile: %v", name, err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("%s: compile: %v", name, err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("%s: unmarshal compiled output: %v", name, err)
	}
	return wf, &w, out
}

func templateNamed(w *wfv1.Workflow, name string) *wfv1.Template {
	for i := range w.Spec.Templates {
		if w.Spec.Templates[i].Name == name {
			return &w.Spec.Templates[i]
		}
	}
	return nil
}

// Reduce the grouping to names so a test can assert the shape, not just its presence.
func stepNames(groups []wfv1.ParallelSteps) [][]string {
	out := make([][]string, 0, len(groups))
	for _, g := range groups {
		names := make([]string, 0, len(g.Steps))
		for _, s := range g.Steps {
			names = append(names, s.Name)
		}
		out = append(out, names)
	}
	return out
}

func sameGrouping(got, want [][]string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if len(got[i]) != len(want[i]) {
			return false
		}
		for j := range got[i] {
			if got[i][j] != want[i][j] {
				return false
			}
		}
	}
	return true
}

func TestStepsEntrypointReEmitsAsSteps(t *testing.T) {
	wf, w, out := roundTripCorpus(t, "steps.yaml")
	if wf.EntrypointShape != ir.ShapeSteps {
		t.Fatalf("import dropped the steps shape: entrypointShape = %q", wf.EntrypointShape)
	}
	tmpl := templateNamed(w, "hello-hello-hello")
	if tmpl == nil {
		t.Fatalf("entrypoint template missing from the output:\n%s", out)
	}
	if tmpl.DAG != nil {
		t.Errorf("a steps entrypoint was re-emitted as a dag:\n%s", out)
	}
	got := stepNames(tmpl.Steps)
	want := [][]string{{"hello1"}, {"hello2a", "hello2b"}}
	if !sameGrouping(got, want) {
		t.Errorf("grouping = %v, want %v:\n%s", got, want, out)
	}
}

// The flatten re-scopes {{steps.X}} to {{tasks.X}}; emitting steps has to put it back.
func TestStepScopeIsRestoredWhenStepsAreReEmitted(t *testing.T) {
	for _, c := range []struct{ file, template, want string }{
		{"coinflip.yaml", "coinflip", "{{steps.flip-coin.outputs.result}} == heads"},
		{"output-parameter.yaml", "output-parameter", "{{steps.generate-parameter.outputs.parameters.hello-param}}"},
	} {
		t.Run(c.file, func(t *testing.T) {
			_, w, out := roundTripCorpus(t, c.file)
			tmpl := templateNamed(w, c.template)
			if tmpl == nil || len(tmpl.Steps) == 0 {
				t.Fatalf("%s did not re-emit a steps template:\n%s", c.file, out)
			}
			body, err := yaml.Marshal(tmpl)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(body), c.want) {
				t.Errorf("re-emitted steps template lost %q:\n%s", c.want, body)
			}
			if strings.Contains(string(body), "{{tasks.") {
				t.Errorf("re-emitted steps template still carries a {{tasks. reference:\n%s", body)
			}
		})
	}
}

// The shape is preserved in both directions, not converted towards steps.
func TestDagEntrypointStillEmitsDag(t *testing.T) {
	wf, w, out := roundTripCorpus(t, "dag-diamond.yaml")
	if wf.EntrypointShape == ir.ShapeSteps {
		t.Fatal("a dag entrypoint was recorded as steps")
	}
	tmpl := templateNamed(w, "diamond")
	if tmpl == nil {
		t.Fatalf("entrypoint template missing from the output:\n%s", out)
	}
	if tmpl.DAG == nil || len(tmpl.Steps) > 0 {
		t.Errorf("a dag entrypoint was re-emitted as steps:\n%s", out)
	}
}

// A nested steps template imports as a subflow node, whose kind must survive back out.
func TestNestedStepsTemplateReEmitsAsSteps(t *testing.T) {
	_, w, out := roundTripCorpus(t, "parallelism-nested.yaml")
	tmpl := templateNamed(w, "seq-worker")
	if tmpl == nil {
		t.Fatalf("nested template seq-worker missing from the output:\n%s", out)
	}
	if tmpl.DAG != nil {
		t.Errorf("a nested steps template was re-emitted as a dag:\n%s", out)
	}
	got := stepNames(tmpl.Steps)
	want := [][]string{{"seq-step"}}
	if !sameGrouping(got, want) {
		t.Errorf("nested grouping = %v, want %v:\n%s", got, want, out)
	}
}

// A task depending on a strict subset of the group before it has no steps form.
func TestUnlayerableGraphFallsBackToDag(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "corpus", "upstream", "steps.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.EntrypointShape != ir.ShapeSteps {
		t.Fatalf("import dropped the steps shape: entrypointShape = %q", wf.EntrypointShape)
	}
	// Drop hello1 -> hello2b, leaving hello2b a second root beside hello1.
	kept := make([]ir.Edge, 0, len(wf.Edges))
	for _, e := range wf.Edges {
		if e.To.NodeID == "hello2b" {
			continue
		}
		kept = append(kept, e)
	}
	if len(kept) == len(wf.Edges) {
		t.Fatalf("expected an edge into hello2b to drop, edges = %+v", wf.Edges)
	}
	wf.Edges = kept

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	tmpl := templateNamed(&w, "hello-hello-hello")
	if tmpl == nil {
		t.Fatalf("entrypoint template missing from the output:\n%s", out)
	}
	if len(tmpl.Steps) > 0 {
		t.Errorf("an unlayerable graph was forced into steps, changing what runs when:\n%s", out)
	}
	if tmpl.DAG == nil {
		t.Fatalf("no dag emitted for the fallback:\n%s", out)
	}
}

// IR authored before the shape existed carries none, and still compiles to a dag.
func TestUnsetShapeStillCompilesToDag(t *testing.T) {
	const raw = `{"workflowId":"w","name":"w","nodes":[` +
		`{"id":"a","typeId":"run-script","config":{"language":"bash","source":"echo hi"},"position":{"x":0,"y":0}},` +
		`{"id":"b","typeId":"run-script","config":{"language":"bash","source":"echo bye"},"position":{"x":0,"y":120}}],` +
		`"edges":[{"id":"e","from":{"nodeId":"a","port":"out"},"to":{"nodeId":"b","port":"in"},"kind":"control"}]}`
	out, err := compiler.Compile([]byte(raw))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatal(err)
	}
	tmpl := templateNamed(&w, "main")
	if tmpl == nil || tmpl.DAG == nil {
		t.Fatalf("an IR with no shape recorded did not compile to a dag:\n%s", out)
	}
}
