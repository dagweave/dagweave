package decompiler

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// subflowConfig decodes a subflow node's config, failing the test if the node is
// not a subflow.
func subflowConfig(t *testing.T, n ir.Node) ir.SubflowConfig {
	t.Helper()
	if n.TypeID != registry.SubflowTypeID {
		t.Fatalf("node %q: typeId = %q, want %q", n.ID, n.TypeID, registry.SubflowTypeID)
	}
	var cfg ir.SubflowConfig
	if err := json.Unmarshal(n.Config, &cfg); err != nil {
		t.Fatalf("node %q: unmarshal subflow config: %v", n.ID, err)
	}
	return cfg
}

// templateByName finds a template in a compiled manifest by name.
func templateByName(t *testing.T, spec *wfv1.WorkflowSpec, name string) wfv1.Template {
	t.Helper()
	for i := range spec.Templates {
		if spec.Templates[i].Name == name {
			return spec.Templates[i]
		}
	}
	t.Fatalf("compiled manifest has no template %q", name)
	return wfv1.Template{}
}

// A nested template or the entrypoint can hand on a file no edge shows, and so can a hook or an
// argument whose token the import draws no edge for. The step it comes from still declares the file.
func TestFilesReadWithoutAnEdgeStayDeclared(t *testing.T) {
	const script = `
  - name: run-script-aaaaaaaaaaaa
    outputs: {artifacts: [{name: repo, path: /work}]}
    script: {image: "alpine:3.20", command: [sh], workingDir: /work, source: echo hi}`
	for name, templates := range map[string]string{
		"nested outputs": `
  - name: main
    dag: {tasks: [{name: sub, template: nest}]}
  - name: nest
    outputs: {artifacts: [{name: repo, from: "{{tasks.inner.outputs.artifacts.repo}}"}]}
    dag: {tasks: [{name: inner, template: run-script-aaaaaaaaaaaa}]}`,
		"nested steps outputs": `
  - name: main
    dag: {tasks: [{name: sub, template: nest}]}
  - name: nest
    outputs: {artifacts: [{name: repo, from: "{{steps.inner.outputs.artifacts.repo}}"}]}
    steps: [[{name: inner, template: run-script-aaaaaaaaaaaa}]]`,
		"entrypoint outputs": `
  - name: main
    outputs: {artifacts: [{name: repo, from: "{{tasks.inner.outputs.artifacts.repo}}"}]}
    dag: {tasks: [{name: inner, template: run-script-aaaaaaaaaaaa}]}`,
		"entrypoint expression": `
  - name: main
    outputs: {artifacts: [{name: repo, fromExpression: "tasks['inner'].outputs.artifacts.repo"}]}
    dag: {tasks: [{name: inner, template: run-script-aaaaaaaaaaaa}]}`,
		"spaced argument": `
  - name: main
    dag:
      tasks:
      - {name: inner, template: run-script-aaaaaaaaaaaa}
      - {name: use, template: list, depends: inner, arguments: {artifacts: [{name: src, from: "{{ tasks.inner.outputs.artifacts.repo }}"}]}}
  - name: list
    inputs: {artifacts: [{name: src, path: /src}]}
    container: {image: "alpine:3.20", command: [ls, /src]}`,
		"bracketed expression": `
  - name: main
    outputs: {artifacts: [{name: repo, fromExpression: "tasks['inner']['outputs']['artifacts']['repo']"}]}
    dag: {tasks: [{name: inner, template: run-script-aaaaaaaaaaaa}]}`,
		"optional chain": `
  - name: main
    outputs: {artifacts: [{name: repo, fromExpression: "tasks?.inner?.outputs?.artifacts?.repo"}]}
    dag: {tasks: [{name: inner, template: run-script-aaaaaaaaaaaa}]}`,
		"argument expression": `
  - name: main
    dag:
      tasks:
      - {name: inner, template: run-script-aaaaaaaaaaaa}
      - {name: use, template: list, depends: inner, arguments: {artifacts: [{name: src, fromExpression: "tasks.inner.outputs.artifacts['repo']"}]}}
  - name: list
    inputs: {artifacts: [{name: src, path: /src}]}
    container: {image: "alpine:3.20", command: [ls, /src]}`,
		"hook": `
  - name: main
    dag: {tasks: [{name: inner, template: run-script-aaaaaaaaaaaa, hooks: {exit: {template: list, arguments: {artifacts: [{name: src, from: "{{tasks.inner.outputs.artifacts.repo}}"}]}}}}]}
  - name: list
    inputs: {artifacts: [{name: src, path: /src}]}
    container: {image: "alpine:3.20", command: [ls, /src]}`,
	} {
		t.Run(name, func(t *testing.T) {
			wf, err := Decompile([]byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata: {name: w}\nspec:\n  entrypoint: main\n  templates:" + templates + script + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			out, err := compiler.Compile(mustJSON(t, wf))
			if err != nil {
				t.Fatal(err)
			}
			var got wfv1.Workflow
			if err := yaml.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
			for _, tmpl := range got.Spec.Templates {
				if tmpl.Script != nil && tmpl.Outputs.Artifacts.GetArtifactByName("repo") == nil {
					t.Errorf("the script lost the output something reads:\n%s", out)
				}
			}
			if err := compiler.ValidateArgoAccepts(out); err != nil {
				t.Errorf("Argo would refuse it: %v\n%s", err, out)
			}
		})
	}
}

// A file read from one step leaves a step nothing reads without files.
func TestUnreadStepBesideAReadOneDeclaresNoFiles(t *testing.T) {
	wf, err := Decompile([]byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata: {name: w}
spec:
  entrypoint: main
  templates:
  - name: main
    outputs: {artifacts: [{name: repo, from: "{{tasks.inner.outputs.artifacts.repo}}"}]}
    dag: {tasks: [{name: inner, template: run-script-aaaaaaaaaaaa}, {name: alone, template: run-script-bbbbbbbbbbbb}]}
  - name: run-script-aaaaaaaaaaaa
    outputs: {artifacts: [{name: repo, path: /work}]}
    script: {image: "alpine:3.20", command: [sh], workingDir: /work, source: echo inner}
  - name: run-script-bbbbbbbbbbbb
    script: {image: "alpine:3.20", command: [sh], source: echo alone}
`))
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatal(err)
	}
	var got wfv1.Workflow
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	declares := map[string]bool{}
	for _, tmpl := range got.Spec.Templates {
		if tmpl.Script != nil {
			declares[tmpl.Script.Source] = len(tmpl.Inputs.Artifacts)+len(tmpl.Outputs.Artifacts) > 0
		}
	}
	if len(declares) != 2 || !declares["echo inner"] || declares["echo alone"] {
		t.Errorf("declares files = %v, want only the step whose files are read:\n%s", declares, out)
	}
}

// TestNestedDagImportsAsEditableSubflow is the headline authoring-P0 proof: a task
// that references a NESTED (non-entrypoint) DAG template imports as an editable
// subflow, its inner tasks become their own editable nodes and edges, instead of
// a single read-only raw passthrough node. dag-nested.yaml's entrypoint `diamond`
// has four tasks (A..D) that each reference the nested `nested-diamond` DAG, which
// itself is a four-task diamond.
func TestNestedDagImportsAsEditableSubflow(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/dag-nested.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	// Four top-level tasks, each an editable subflow node, NOT a raw node.
	if len(wf.Nodes) != 4 {
		t.Fatalf("top-level nodes = %d, want 4", len(wf.Nodes))
	}
	for _, n := range wf.Nodes {
		cfg := subflowConfig(t, n)
		if cfg.Kind != "dag" {
			t.Errorf("node %q: kind = %q, want dag", n.ID, cfg.Kind)
		}
		// The nested diamond has four inner tasks (A..D). They must be editable inner
		// nodes, not a single raw blob.
		if len(cfg.Nodes) != 4 {
			t.Errorf("node %q: inner nodes = %d, want 4 (editable, not one raw blob)", n.ID, len(cfg.Nodes))
		}
		// A..D diamond => 4 control edges (A->B, A->C, B->D, C->D).
		if len(cfg.Edges) != 4 {
			t.Errorf("node %q: inner edges = %d, want 4", n.ID, len(cfg.Edges))
		}
		// The subflow must NOT collapse into a single raw node.
		if n.TypeID == registry.RawTemplateTypeID {
			t.Errorf("node %q imported as a raw passthrough: nested DAG must be editable", n.ID)
		}
	}

	// Recompile: the nested-diamond DAG template must be reproduced (a DAG with four
	// tasks) and referenced by the parent tasks.
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	var compiled wfv1.Workflow
	if err := yaml.Unmarshal(out, &compiled); err != nil {
		t.Fatalf("parse compiled: %v", err)
	}
	nested := templateByName(t, &compiled.Spec, "nested-diamond")
	if nested.DAG == nil {
		t.Fatalf("nested-diamond is not a DAG template after round-trip")
	}
	if len(nested.DAG.Tasks) != 4 {
		t.Errorf("nested-diamond tasks = %d, want 4", len(nested.DAG.Tasks))
	}
	// Its inputs contract is preserved verbatim on the shell.
	if len(nested.Inputs.Parameters) != 1 || nested.Inputs.Parameters[0].Name != "message" {
		t.Errorf("nested-diamond inputs not preserved: %+v", nested.Inputs.Parameters)
	}
}

// dag-diamond-steps.yaml's echo-thrice is a nested steps template, referenced four times.
func TestNestedStepsImportsAsEditableSubflow(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/dag-diamond-steps.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 4 {
		t.Fatalf("top-level nodes = %d, want 4", len(wf.Nodes))
	}
	for _, n := range wf.Nodes {
		cfg := subflowConfig(t, n)
		if cfg.Kind != "steps" {
			t.Errorf("node %q: kind = %q, want steps", n.ID, cfg.Kind)
		}
		if len(cfg.Nodes) != 1 {
			t.Errorf("node %q: inner nodes = %d, want 1 (the echo step)", n.ID, len(cfg.Nodes))
		}
	}

	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	var compiled wfv1.Workflow
	if err := yaml.Unmarshal(out, &compiled); err != nil {
		t.Fatalf("parse compiled: %v", err)
	}
	// The nested template was steps and stays steps; the parent stays a dag.
	nested := templateByName(t, &compiled.Spec, "echo-thrice")
	if nested.DAG != nil || len(nested.Steps) != 1 || len(nested.Steps[0].Steps) != 1 {
		t.Fatalf("echo-thrice not reproduced as a 1-step steps template: %+v", nested)
	}
	parent := templateByName(t, &compiled.Spec, "diamond")
	if parent.DAG == nil || len(parent.Steps) > 0 {
		t.Fatalf("the dag parent of a steps subflow was re-emitted as steps: %+v", parent)
	}
}

// TestNestedStepsOutputsRescoped guards the nested steps->DAG output rescoping: a
// nested steps template that declares `outputs` referencing {{steps.NAME...}} (its
// own inner steps) must have those references re-scoped to {{tasks.NAME...}} on the
// shell, since the body is re-synthesized as a DAG. nested-workflow.yaml's
// `nested-wf` template is exactly this shape (inputs + outputs, params + artifacts).
func TestNestedStepsOutputsRescoped(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/nested-workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	var sub *ir.Node
	for i := range wf.Nodes {
		if wf.Nodes[i].TypeID == registry.SubflowTypeID {
			sub = &wf.Nodes[i]
			break
		}
	}
	if sub == nil {
		t.Fatal("expected a subflow node for nested-wf, found none")
	}
	cfg := subflowConfig(t, *sub)
	// The shell's outputs must reference tasks.*, never steps.*, after rescoping.
	shellStr := string(cfg.Shell)
	if strings.Contains(shellStr, "{{steps.") {
		t.Errorf("subflow shell still carries a {{steps.} reference:\n%s", shellStr)
	}
	if !strings.Contains(shellStr, "{{tasks.generate") {
		t.Errorf("subflow shell outputs not rescoped to {{tasks.generate...}}:\n%s", shellStr)
	}

	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	var compiled wfv1.Workflow
	if err := yaml.Unmarshal(out, &compiled); err != nil {
		t.Fatalf("parse compiled: %v", err)
	}
	nested := templateByName(t, &compiled.Spec, "nested-wf")
	// Its input + output contract (params AND artifacts) round-trips on the shell.
	if len(nested.Inputs.Parameters) != 1 || len(nested.Inputs.Artifacts) != 1 {
		t.Errorf("nested-wf inputs not preserved: %+v", nested.Inputs)
	}
	if len(nested.Outputs.Parameters) != 1 || len(nested.Outputs.Artifacts) != 1 {
		t.Errorf("nested-wf outputs not preserved: %+v", nested.Outputs)
	}
}

// TestRecursiveTemplateStaysRaw documents the deferral: a self-recursive
// nested template cannot be flattened into a finite subflow, so it remains a raw
// passthrough node (the pre-existing behaviour). recursive-for-loop.yaml's `loop`
// step template references itself.
func TestRecursiveTemplateStaysRaw(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/recursive-for-loop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	for _, n := range wf.Nodes {
		if n.TypeID == registry.SubflowTypeID {
			t.Errorf("recursive template unexpectedly imported as a subflow node %q", n.ID)
		}
	}
	// It must still import (as raw) and recompile.
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Compile(raw); err != nil {
		t.Fatalf("recompile: %v", err)
	}
}

// TestSubflowInnerDataEdgeRoundTrips is a hand-built proof that a data edge INSIDE
// a nested DAG (one inner node's output wired to another inner node's input) becomes
// an editable inner data edge and round-trips. The nested `pipeline` DAG has a
// producer script whose stdout feeds a consumer container.
func TestSubflowInnerDataEdgeRoundTrips(t *testing.T) {
	src := []byte(`
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: nested-data
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: run
        template: pipeline
  - name: pipeline
    dag:
      tasks:
      - name: produce
        template: gen
      - name: consume
        template: printer
        depends: produce
        arguments:
          parameters:
          - name: msg
            value: "{{tasks.produce.outputs.parameters.out}}"
  - name: gen
    container:
      image: alpine:3.7
      command: [sh, -c]
      args: ["echo hi > /tmp/out.txt"]
    outputs:
      parameters:
      - name: out
        valueFrom:
          path: /tmp/out.txt
  - name: printer
    inputs:
      parameters:
      - name: msg
    container:
      image: alpine:3.7
      command: [echo, "{{inputs.parameters.msg}}"]
`)
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("top-level nodes = %d, want 1 (the pipeline subflow)", len(wf.Nodes))
	}
	cfg := subflowConfig(t, wf.Nodes[0])
	if len(cfg.Nodes) != 2 {
		t.Fatalf("inner nodes = %d, want 2 (produce, consume)", len(cfg.Nodes))
	}
	// The producer->consumer wiring must be recovered as an editable DATA edge, not a
	// bare control edge.
	var dataEdges int
	for _, e := range cfg.Edges {
		if e.Kind == ir.EdgeData {
			dataEdges++
		}
	}
	if dataEdges != 1 {
		t.Errorf("inner data edges = %d, want 1", dataEdges)
	}

	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	// The recompiled nested DAG must re-express the wiring as a tasks.* token.
	if !strings.Contains(string(out), "{{tasks.produce.outputs.parameters.out}}") {
		t.Errorf("inner data edge not reproduced as a tasks.* token:\n%s", out)
	}
}

// subflowCorpus pairs each nested-template corpus file with literal substrings of
// its source that a faithful round-trip has to re-emit.
var subflowCorpus = []struct {
	file string
	want []string
}{
	// Inner `when` on a step of the nested coinflip template.
	{"dag-coinflip.yaml", []string{"when: '{{steps.flip-coin.outputs.result}} == tails'"}},
	// Inner step's arguments and fan-out inside the echo-thrice subflow.
	{"dag-diamond-steps.yaml", []string{"value: '{{inputs.parameters.message}}{{item}}'", "withItems:"}},
	// An inner task argument that reads the subflow shell's own input.
	{"dag-nested.yaml", []string{"value: '{{inputs.parameters.message}}D'"}},
	// globalName exports on a leaf reached through a nested steps template.
	{"global-outputs.yaml", []string{"globalName: my-global-param", "globalName: my-global-art"}},
	// The subflow shell's own output, rescoped on import and restored on emit.
	{"nested-workflow.yaml", []string{"parameter: '{{steps.generate.outputs.parameters.out-parameter}}'"}},
	// A template-level knob on the shell, plus an inner task argument.
	{"parallelism-nested-dag.yaml", []string{"parallelism: 2", "value: '{{inputs.parameters.msg}} c3'"}},
	// withSequence bounds on an inner step of the hello-hello subflow.
	{"withsequence-nested-result.yaml", []string{"end: '{{steps.hello-b.outputs.result}}'"}},
	// An inner step's literal param and a daemon leaf the nested steps reach.
	{"influxdb-ci.yaml", []string{"value: tsdb/engine/tsm1", "daemon: true"}},
}

// TestSubflowRoundTripIdempotent checks that a second decompile->compile cycle
// reproduces the first cycle's bytes for the nested-template corpus files. The
// source manifest is never an operand, both sides descend from c1, so whatever
// the first decompile dropped is missing from both and they agree regardless.
// That makes this a fixed-point check and not a faithfulness one;
// TestSubflowRoundTripKeepsSourceContent is the half that reads the source.
func TestSubflowRoundTripIdempotent(t *testing.T) {
	for _, tc := range subflowCorpus {
		f := tc.file
		t.Run(f, func(t *testing.T) {
			data, err := os.ReadFile("../corpus/upstream/" + f)
			if err != nil {
				t.Fatal(err)
			}
			wf1, err := Decompile(data)
			if err != nil {
				t.Fatalf("decompile1: %v", err)
			}
			r1, _ := json.Marshal(wf1)
			c1, err := compiler.Compile(r1)
			if err != nil {
				t.Fatalf("compile1: %v", err)
			}
			wf2, err := Decompile(c1)
			if err != nil {
				t.Fatalf("decompile2: %v", err)
			}
			r2, _ := json.Marshal(wf2)
			c2, err := compiler.Compile(r2)
			if err != nil {
				t.Fatalf("compile2: %v", err)
			}
			if string(c1) != string(c2) {
				t.Errorf("round-trip not idempotent for %s", f)
			}
		})
	}
}

// TestSubflowRoundTripKeepsSourceContent is the half the idempotency check cannot
// do: it compares the compiled output against the SOURCE. Each want is a literal
// the source's nested templates carry, an inner task's arguments, its fan-out,
// its `when`, a subflow shell's outputs, and the round-trip has to re-emit it.
// re-decoding the output first would launder
// the very loss being hunted (the technique argo41_fields_test.go uses).
func TestSubflowRoundTripKeepsSourceContent(t *testing.T) {
	for _, tc := range subflowCorpus {
		t.Run(tc.file, func(t *testing.T) {
			src, err := os.ReadFile("../corpus/upstream/" + tc.file)
			if err != nil {
				t.Fatal(err)
			}
			wf, err := Decompile(src)
			if err != nil {
				t.Fatalf("decompile: %v", err)
			}
			out, err := compiler.Compile(mustJSON(t, wf))
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(out), want) {
					t.Errorf("round-trip lost %q:\n%s", want, out)
				}
			}
		})
	}
}
