package decompiler

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// TestRoundTrip is the DONE criterion: the golden YAML the compiler emits must
// decompile back to an IR that recompiles byte-for-byte to the same YAML.
func TestRoundTrip(t *testing.T) {
	golden, err := os.ReadFile("../compiler/testdata/hello-world.golden.yaml")
	if err != nil {
		t.Fatal(err)
	}

	wf, err := Decompile(golden)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	// Node identity: three nodes with the expected typeIds keyed by id.
	if len(wf.Nodes) != 3 {
		t.Fatalf("nodes = %d, want 3", len(wf.Nodes))
	}
	wantType := map[string]string{
		"checkout": "git-checkout",
		"edit":     "run-script",
		"push":     "git-commit-push",
	}
	for _, n := range wf.Nodes {
		if wantType[n.ID] != n.TypeID {
			t.Errorf("node %q typeId = %q, want %q", n.ID, n.TypeID, wantType[n.ID])
		}
	}

	// The two data edges (checkout->edit, edit->push) must be reconstructed.
	assertDataEdge(t, wf.Edges, "checkout", "repo", "edit", "repo")
	assertDataEdge(t, wf.Edges, "edit", "repo", "push", "repo")
	for _, e := range wf.Edges {
		if e.Kind != ir.EdgeData {
			t.Errorf("unexpected non-data edge: %+v", e)
		}
	}

	// Recompile: the emitted YAML must be identical to the golden.
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if string(got) != string(golden) {
		t.Errorf("round-trip mismatch.\n--- got ---\n%s\n--- want ---\n%s", got, golden)
	}
}

// TestSettingsRoundTrip: a template with a populated settings block must
// decompile back into ir.Settings and recompile byte-for-byte to the same YAML.
func TestSettingsRoundTrip(t *testing.T) {
	golden, err := os.ReadFile("../compiler/testdata/settings.golden.yaml")
	if err != nil {
		t.Fatal(err)
	}

	wf, err := Decompile(golden)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	s := wf.Settings
	if s == nil {
		t.Fatal("settings not recovered")
	}
	if s.Namespace != "ci" || s.ServiceAccountName != "argo-runner" {
		t.Errorf("placement wrong: namespace=%q sa=%q", s.Namespace, s.ServiceAccountName)
	}
	if s.Parallelism == nil || *s.Parallelism != 3 {
		t.Errorf("parallelism = %v, want 3", s.Parallelism)
	}
	if s.Semaphore == nil || s.Semaphore.ConfigMap != "workflow-limits" || s.Semaphore.Key != "deploy" {
		t.Errorf("semaphore wrong: %+v", s.Semaphore)
	}
	if s.Mutex == nil || s.Mutex.Name != "deploy-lock" {
		t.Errorf("mutex wrong: %+v", s.Mutex)
	}
	if s.TTLSecondsAfterCompletion == nil || *s.TTLSecondsAfterCompletion != 3600 {
		t.Errorf("ttl = %v, want 3600", s.TTLSecondsAfterCompletion)
	}

	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if string(got) != string(golden) {
		t.Errorf("round-trip mismatch.\n--- got ---\n%s\n--- want ---\n%s", got, golden)
	}
}

// TestStepsEntrypointImportsAsNodes: a steps entrypoint (coinflip.yaml) must
// import as visible nodes with sequential-group ordering recovered as control
// edges, instead of a zero-node raw-templates blob. Steps within a group run in
// parallel (no edge between them); every step in group N depends on group N-1.
func TestStepsEntrypointImportsAsNodes(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/coinflip.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	// flip-coin, heads, tails = 3 nodes.
	if len(wf.Nodes) != 3 {
		t.Fatalf("nodes = %d, want 3", len(wf.Nodes))
	}
	if len(wf.RawTemplates) != 0 {
		t.Fatalf("rawTemplates = %d, want 0 (fully modeled)", len(wf.RawTemplates))
	}
	// heads and tails each depend on flip-coin (group 2 after group 1) = 2 control edges.
	control := 0
	for _, e := range wf.Edges {
		if e.Kind == ir.EdgeControl {
			control++
			if e.From.NodeID != "flip-coin" {
				t.Errorf("control edge from %q, want flip-coin", e.From.NodeID)
			}
		}
	}
	if control != 2 {
		t.Errorf("control edges = %d, want 2", control)
	}

	// It must recompile without error (steps -> equivalent DAG topology).
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Compile(raw); err != nil {
		t.Fatalf("recompile: %v", err)
	}
}

// TestSingleTemplateEntrypointImportsAsOneNode: an entrypoint that is itself a
// leaf container template (hello-world.yaml) must import as exactly one node,
// not a zero-node raw-templates blob.
func TestSingleTemplateEntrypointImportsAsOneNode(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/hello-world.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	if len(wf.RawTemplates) != 0 {
		t.Fatalf("rawTemplates = %d, want 0 (fully modeled)", len(wf.RawTemplates))
	}

	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Compile(raw); err != nil {
		t.Fatalf("recompile: %v", err)
	}
}

// TestPlainContainerImportsAsTypedContainer: a plain foreign container leaf
// (hello-world.yaml) imports as a typed `container` node, not an opaque
// raw-template passthrough. This is the direct proof the container blueprint moved
// plain containers from passthrough to typed/editable.
func TestPlainContainerImportsAsTypedContainer(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/hello-world.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	n := wf.Nodes[0]
	if n.TypeID != "container" {
		t.Fatalf("node typeId = %q, want %q (not %q)", n.TypeID, "container", registry.RawTemplateTypeID)
	}
	// The editable projection is populated off the source body.
	var cfg struct {
		Image   string   `json:"image"`
		Command []string `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.Unmarshal(n.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Image != "busybox" {
		t.Errorf("config image = %q, want %q", cfg.Image, "busybox")
	}
	if len(cfg.Command) != 1 || cfg.Command[0] != "echo" {
		t.Errorf("config command = %v, want [echo]", cfg.Command)
	}
	if len(cfg.Args) != 1 || cfg.Args[0] != "hello world" {
		t.Errorf("config args = %v, want [\"hello world\"]", cfg.Args)
	}
}

// TestContainerWithInputsStaysRaw guards the fidelity boundary of the container
// blueprint: a plain container is typed ONLY when it declares no template inputs.
// A container that DOES declare inputs is filled by per-task arguments, and typing
// it (the blueprint carries no input ports) would faithfully reproduce the body
// while DROPPING those arguments, and the coverage test would miss it
// because it compares template knobs, not task args. So such a container must stay
// a raw-template node, preserving the arguments verbatim through the round-trip.
func TestContainerWithInputsStaysRaw(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: greet
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: echo
        arguments:
          parameters:
          - name: message
            value: hello-A
  - name: echo
    inputs:
      parameters:
      - name: message
    container:
      image: busybox
      command: [echo]
      args: ["{{inputs.parameters.message}}"]
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	// The input-declaring leaf must NOT type as container, it stays raw.
	for _, n := range wf.Nodes {
		if n.TypeID == "container" {
			t.Fatalf("input-declaring container typed as %q; it must stay raw to keep its task arguments", n.TypeID)
		}
	}
	// And the per-task argument must survive the round-trip back to YAML.
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if !strings.Contains(string(out), "hello-A") {
		t.Errorf("per-task argument dropped on round-trip; output:\n%s", out)
	}
}

// TestPlainScriptImportsAsTypedScript: a plain foreign script leaf
// (scripts-bash.yaml's gen-random-int) imports as a typed `script` node, not an
// opaque raw-template passthrough. This is the direct proof the script blueprint
// moved plain scripts from passthrough to typed/editable.
func TestPlainScriptImportsAsTypedScript(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/scripts-bash.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	// gen-random-int is a plain script with no declared inputs; its stdout is
	// consumed by print-message via {{steps.generate.outputs.result}}, which is
	// Argo's implicit result capture (not an outputs.parameters/artifacts edge), so
	// it does not block typing. Find the node backed by that script.
	var gen *ir.Node
	for i := range wf.Nodes {
		if wf.Nodes[i].ID == "generate" {
			gen = &wf.Nodes[i]
		}
	}
	if gen == nil {
		t.Fatalf("no node with id %q; nodes: %+v", "generate", wf.Nodes)
	}
	if gen.TypeID != "script" {
		t.Fatalf("node typeId = %q, want %q (not %q)", gen.TypeID, "script", registry.RawTemplateTypeID)
	}
	// The editable projection is populated off the source body, the script source
	// being the most important editable field.
	var cfg struct {
		Image   string   `json:"image"`
		Command []string `json:"command"`
		Source  string   `json:"source"`
	}
	if err := json.Unmarshal(gen.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Image != "debian:9.4" {
		t.Errorf("config image = %q, want %q", cfg.Image, "debian:9.4")
	}
	if len(cfg.Command) != 1 || cfg.Command[0] != "bash" {
		t.Errorf("config command = %v, want [bash]", cfg.Command)
	}
	if !strings.Contains(cfg.Source, "od -N2 -An -i") {
		t.Errorf("config source did not carry the script body, got %q", cfg.Source)
	}
}

// TestScriptWithInputsStaysRaw guards the fidelity boundary of the script
// blueprint: a plain script is typed ONLY when it declares no template inputs. A
// script that DOES declare inputs is filled by per-task arguments, and typing it
// (the blueprint carries no input ports) would faithfully reproduce the body while
// DROPPING those arguments. So such a script must stay a raw-template
// node, preserving the arguments verbatim through the round-trip.
func TestScriptWithInputsStaysRaw(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: greet
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: gen
        arguments:
          parameters:
          - name: seed
            value: seed-A
  - name: gen
    inputs:
      parameters:
      - name: seed
    script:
      image: python:alpine3.6
      command: [python]
      source: |
        print("{{inputs.parameters.seed}}")
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	// The input-declaring leaf must NOT type as script, it stays raw.
	for _, n := range wf.Nodes {
		if n.TypeID == "script" {
			t.Fatalf("input-declaring script typed as %q; it must stay raw to keep its task arguments", n.TypeID)
		}
	}
	// And the per-task argument must survive the round-trip back to YAML.
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if !strings.Contains(string(out), "seed-A") {
		t.Errorf("per-task argument dropped on round-trip; output:\n%s", out)
	}
}

// TestPlainResourceImportsAsTypedResource: a plain foreign resource leaf
// (k8s-jobs.yaml's rand-num, action:create + a manifest + successCondition +
// setOwnerReference, no declared inputs) imports as a typed `resource` node, not
// an opaque raw-template passthrough. Direct proof the resource blueprint moved
// plain resources from passthrough to typed/editable.
func TestPlainResourceImportsAsTypedResource(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/k8s-jobs.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	n := wf.Nodes[0]
	if n.TypeID != "resource" {
		t.Fatalf("node typeId = %q, want %q (not %q)", n.TypeID, "resource", registry.RawTemplateTypeID)
	}
	// The editable projection is populated off the source body.
	var cfg struct {
		Action   string `json:"action"`
		Manifest string `json:"manifest"`
	}
	if err := json.Unmarshal(n.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Action != "create" {
		t.Errorf("config action = %q, want %q", cfg.Action, "create")
	}
	if !strings.Contains(cfg.Manifest, "kind: Job") {
		t.Errorf("config manifest did not carry the source manifest, got %q", cfg.Manifest)
	}
}

// TestResourceWithInputsStaysRaw guards the fidelity boundary of the resource
// blueprint: a plain resource is typed ONLY when it declares no template inputs. A
// resource that DOES declare inputs is filled by per-task arguments, and typing it
// (the blueprint carries no input ports) would faithfully reproduce the body while
// DROPPING those arguments. So such a resource must stay a raw-template
// node, preserving the arguments verbatim through the round-trip.
func TestResourceWithInputsStaysRaw(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: del
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: delete-res
        arguments:
          parameters:
          - name: name
            value: victim-A
  - name: delete-res
    inputs:
      parameters:
      - name: name
    resource:
      action: delete
      manifest: |
        apiVersion: v1
        kind: ConfigMap
        metadata:
          name: "{{inputs.parameters.name}}"
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	for _, n := range wf.Nodes {
		if n.TypeID == "resource" {
			t.Fatalf("input-declaring resource typed as %q; it must stay raw to keep its task arguments", n.TypeID)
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
	if !strings.Contains(string(out), "victim-A") {
		t.Errorf("per-task argument dropped on round-trip; output:\n%s", out)
	}
}

// TestPlainHTTPImportsAsTypedHTTP: a plain foreign http leaf (url + method + body,
// no declared inputs) imports as a typed `http` node, not an opaque raw-template
// passthrough. A synthetic workflow is used: every `http:` template
// in the upstream corpus either declares an input parameter (so it correctly stays
// raw, exercised by TestHTTPWithInputsStaysRaw) or is referenced only via a
// lifecycle hook rather than a task, so none is both input-free and task-referenced
// , there is no corpus http leaf that types. This is the direct proof the http
// blueprint moves a plain http from passthrough to typed/editable.
func TestPlainHTTPImportsAsTypedHTTP(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: ping
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: call
        template: post
  - name: post
    http:
      url: https://example.com/api
      method: POST
      body: '{"hello":"world"}'
      headers:
      - name: Content-Type
        value: application/json
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	n := wf.Nodes[0]
	if n.TypeID != "http" {
		t.Fatalf("node typeId = %q, want %q (not %q)", n.TypeID, "http", registry.RawTemplateTypeID)
	}
	var cfg struct {
		URL    string `json:"url"`
		Method string `json:"method"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(n.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.URL != "https://example.com/api" {
		t.Errorf("config url = %q, want the source url", cfg.URL)
	}
	if cfg.Method != "POST" {
		t.Errorf("config method = %q, want POST", cfg.Method)
	}
	if cfg.Body != `{"hello":"world"}` {
		t.Errorf("config body = %q, want the source body", cfg.Body)
	}
}

// TestHTTPWithInputsStaysRaw guards the fidelity boundary of the http blueprint: a
// plain http is typed ONLY when it declares no template inputs. http-hello-world's
// `http` template declares a url input filled by two tasks (good/bad) with distinct
// per-task values; typing it (the blueprint carries no input ports) would silently
// drop those values. So it must stay a raw-template node, and the per-task url must
// survive the round-trip.
func TestHTTPWithInputsStaysRaw(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/http-hello-world.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	for _, n := range wf.Nodes {
		if n.TypeID == "http" {
			t.Fatalf("input-declaring http typed as %q; it must stay raw to keep its task arguments", n.TypeID)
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
	// The per-task url argument (a commit sha unique to the "good" task) must survive.
	if !strings.Contains(string(out), "4e450e250168e6b4d51a126b784e90b11a0162bc") {
		t.Errorf("per-task url argument dropped on round-trip; output:\n%s", out)
	}
}

// TestWhenAndWithItemsRoundTrip: a DAG whose tasks use `when` and `withItems`
// must recover those as typed IR fields (node.When / node.WithItems), and
// recompile so the emitted YAML carries them back. This is the Phase 4 deliverable:
// the fan-out/conditional knobs are editable IR, not buried in a raw node.
func TestWhenAndWithItemsRoundTrip(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: loop-when
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: fan
        template: echo
        when: "{{workflow.parameters.run}} == yes"
        withItems:
        - hello
        - world
  - name: echo
    container:
      image: busybox
      command: [echo]
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	n := wf.Nodes[0]
	if n.When != "{{workflow.parameters.run}} == yes" {
		t.Errorf("node.When = %q, want the conditional expression", n.When)
	}
	if len(n.WithItems) != 2 {
		t.Fatalf("node.WithItems = %d items, want 2", len(n.WithItems))
	}
	if got := string(n.WithItems[0]); got != `"hello"` {
		t.Errorf("WithItems[0] = %s, want \"hello\"", got)
	}
	if n.ForEach != nil {
		t.Errorf("ForEach should be nil for a withItems fan-out, got %+v", n.ForEach)
	}

	// Recompile: the emitted YAML must carry when and withItems back.
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	got := string(out)
	for _, want := range []string{"when:", "withItems:", "- hello", "- world"} {
		if !strings.Contains(got, want) {
			t.Errorf("recompiled YAML missing %q:\n%s", want, got)
		}
	}
}

// TestWithSequenceRoundTrip: a task using withSequence recovers node.WithSequence
// with its count preserved as an integer, and recompiles emitting withSequence.
func TestWithSequenceRoundTrip(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: seq
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: fan
        template: echo
        withSequence:
          count: "3"
  - name: echo
    container:
      image: busybox
      command: [echo]
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	n := wf.Nodes[0]
	if n.WithSequence == nil || n.WithSequence.Count != "3" {
		t.Fatalf("node.WithSequence = %+v, want count 3", n.WithSequence)
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "withSequence:") || !strings.Contains(got, "count: 3") {
		t.Errorf("recompiled YAML missing withSequence count as integer:\n%s", got)
	}
}

// TestAdvancedRoundTrip is the DONE criterion for this issue: a node with a
// populated Advanced block must survive compile -> YAML -> decompile with its
// Advanced recovered exactly. It reuses the compiler's golden Advanced IR so the
// forward and reverse mappings are checked against the same fixture.
//
// env is the exception, and the only one. An Advanced block and a run-container's
// own config both compile into container.env, and nothing in the manifest says which
// of the two an entry came from. It comes back in the node's own env instead;
// TestAdvancedContainerEnvFoldsIntoConfig is that half.
func TestAdvancedRoundTrip(t *testing.T) {
	raw, err := os.ReadFile("../compiler/testdata/advanced.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	var orig ir.Workflow
	if err := json.Unmarshal(raw, &orig); err != nil {
		t.Fatalf("parse golden IR: %v", err)
	}
	want := orig.Nodes[0].Advanced
	if want == nil {
		t.Fatal("golden fixture has no Advanced block to test")
	}

	yamlOut, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	wf, err := Decompile(yamlOut)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	got := wf.Nodes[0].Advanced
	if got == nil {
		t.Fatal("Advanced not recovered on import")
	}
	want.Env = nil // see the doc comment: env folds into the node's own config.
	if !reflect.DeepEqual(got, want) {
		gb, _ := json.MarshalIndent(got, "", "  ")
		wb, _ := json.MarshalIndent(want, "", "  ")
		t.Errorf("Advanced round-trip mismatch.\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
	}
}

// TestAdvancedContainerEnvFoldsIntoConfig is the other half of the fold: the value
// is not lost, it moves to the node's own env, which compiles to the same
// container body. A second open and save changes nothing, so the move is one
// migration rather than a template name that walks on every save.
func TestAdvancedContainerEnvFoldsIntoConfig(t *testing.T) {
	raw, err := os.ReadFile("../compiler/testdata/advanced.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	first, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := Decompile(first)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	var cfg struct {
		Env []struct{ Name, Value string } `json:"env"`
	}
	if err := json.Unmarshal(wf.Nodes[0].Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Env) != 1 || cfg.Env[0].Name != "LOG_LEVEL" || cfg.Env[0].Value != "debug" {
		t.Fatalf("the Advanced env must land in the node's own env, got %+v", cfg.Env)
	}

	second := recompile(t, wf)
	again, err := Decompile(second)
	if err != nil {
		t.Fatalf("re-decompile: %v", err)
	}
	if third := recompile(t, again); string(second) != string(third) {
		t.Errorf("the fold did not settle after one save:\n--- second ---\n%s\n--- third ---\n%s", second, third)
	}
	if err := compiler.ValidateArgoAccepts(second); err != nil {
		t.Errorf("the folded manifest must still be admissible: %v", err)
	}
}

func recompile(t *testing.T, wf *ir.Workflow) []byte {
	t.Helper()
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return out
}

// TestVolumesRoundTrip proves workflow-level volumes (spec.volumes) and a node's
// container volumeMounts survive compile -> decompile -> recover. Volumes carry a
// verbatim source object (emptyDir, configMap, ...) and must round-trip losslessly
// without modeling the whole k8s volume union.
func TestVolumesRoundTrip(t *testing.T) {
	const src = `{
	  "workflowId": "w-vol",
	  "name": "with-volumes",
	  "settings": {
	    "volumes": [
	      { "name": "workdir", "source": { "emptyDir": {} } },
	      { "name": "cfg", "source": { "configMap": { "name": "app-config" } } }
	    ]
	  },
	  "nodes": [
	    {
	      "id": "run",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": {
	        "volumeMounts": [
	          { "name": "workdir", "mountPath": "/work" },
	          { "name": "cfg", "mountPath": "/etc/cfg", "subPath": "config.yaml", "readOnly": true }
	        ]
	      },
	      "position": { "x": 0, "y": 0 }
	    }
	  ],
	  "edges": []
	}`

	yamlOut, err := compiler.Compile([]byte(src))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	wf, err := Decompile(yamlOut)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	// Workflow-level volumes: names in order, sources semantically intact.
	if wf.Settings == nil || len(wf.Settings.Volumes) != 2 {
		t.Fatalf("volumes = %+v, want 2", wf.Settings)
	}
	wantSources := map[string]map[string]any{
		"workdir": {"emptyDir": map[string]any{}},
		"cfg":     {"configMap": map[string]any{"name": "app-config"}},
	}
	for _, v := range wf.Settings.Volumes {
		want, ok := wantSources[v.Name]
		if !ok {
			t.Errorf("unexpected volume %q", v.Name)
			continue
		}
		var got map[string]any
		if err := json.Unmarshal(v.Source, &got); err != nil {
			t.Errorf("volume %q source not JSON: %v", v.Name, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("volume %q source = %v, want %v", v.Name, got, want)
		}
	}

	// Node-level volumeMounts.
	if len(wf.Nodes) != 1 || wf.Nodes[0].Advanced == nil {
		t.Fatalf("nodes = %+v, want 1 with Advanced", wf.Nodes)
	}
	gotMounts := wf.Nodes[0].Advanced.VolumeMounts
	wantMounts := []ir.VolumeMount{
		{Name: "workdir", MountPath: "/work"},
		{Name: "cfg", MountPath: "/etc/cfg", SubPath: "config.yaml", ReadOnly: true},
	}
	if !reflect.DeepEqual(gotMounts, wantMounts) {
		t.Errorf("volumeMounts round-trip mismatch.\n got %+v\nwant %+v", gotMounts, wantMounts)
	}
}

// TestVolumeClaimTemplatesRoundTrip proves workflow-level PVC templates
// (spec.volumeClaimTemplates) survive compile -> decompile -> recover with their
// spec (accessModes, storage request, storageClassName) intact.
func TestVolumeClaimTemplatesRoundTrip(t *testing.T) {
	const src = `{
	  "workflowId": "w-pvc",
	  "name": "with-pvc",
	  "settings": {
	    "volumeClaimTemplates": [
	      {
	        "name": "workdir",
	        "spec": {
	          "accessModes": ["ReadWriteOnce"],
	          "storageClassName": "fast",
	          "resources": { "requests": { "storage": "1Gi" } }
	        }
	      }
	    ]
	  },
	  "nodes": [
	    {
	      "id": "run",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": { "volumeMounts": [{ "name": "workdir", "mountPath": "/work" }] },
	      "position": { "x": 0, "y": 0 }
	    }
	  ],
	  "edges": []
	}`

	yamlOut, err := compiler.Compile([]byte(src))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := Decompile(yamlOut)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || len(wf.Settings.VolumeClaimTemplates) != 1 {
		t.Fatalf("volumeClaimTemplates = %+v, want 1", wf.Settings)
	}
	vct := wf.Settings.VolumeClaimTemplates[0]
	if vct.Name != "workdir" {
		t.Errorf("name = %q, want workdir", vct.Name)
	}
	var got map[string]any
	if err := json.Unmarshal(vct.Spec, &got); err != nil {
		t.Fatalf("spec not JSON: %v", err)
	}
	want := map[string]any{
		"accessModes":      []any{"ReadWriteOnce"},
		"storageClassName": "fast",
		"resources":        map[string]any{"requests": map[string]any{"storage": "1Gi"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PVC spec round-trip mismatch.\n got %v\nwant %v", got, want)
	}
}

// TestLifecycleSettingsRoundTrip proves spec.activeDeadlineSeconds and spec.podGC
// (strategy + label selector) survive compile -> decompile -> recover.
func TestLifecycleSettingsRoundTrip(t *testing.T) {
	const src = `{
	  "workflowId": "w-life",
	  "name": "with-lifecycle",
	  "settings": {
	    "activeDeadlineSeconds": 300,
	    "podGC": {
	      "strategy": "OnWorkflowSuccess",
	      "labelSelector": { "should-be-deleted": "true" },
	      "deleteDelay": "30s"
	    }
	  },
	  "nodes": [
	    { "id": "run", "typeId": "run-container", "config": { "image": "busybox:1.36" }, "position": { "x": 0, "y": 0 } }
	  ],
	  "edges": []
	}`

	yamlOut, err := compiler.Compile([]byte(src))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := Decompile(yamlOut)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	s := wf.Settings
	if s == nil {
		t.Fatal("settings not recovered")
	}
	if s.ActiveDeadlineSeconds == nil || *s.ActiveDeadlineSeconds != 300 {
		t.Errorf("activeDeadlineSeconds = %v, want 300", s.ActiveDeadlineSeconds)
	}
	if s.PodGC == nil {
		t.Fatal("podGC not recovered")
	}
	if s.PodGC.Strategy != "OnWorkflowSuccess" {
		t.Errorf("podGC.strategy = %q, want OnWorkflowSuccess", s.PodGC.Strategy)
	}
	if s.PodGC.DeleteDelay != "30s" {
		t.Errorf("podGC.deleteDelay = %q, want 30s", s.PodGC.DeleteDelay)
	}
	if s.PodGC.LabelSelector["should-be-deleted"] != "true" {
		t.Errorf("podGC.labelSelector = %v, want should-be-deleted=true", s.PodGC.LabelSelector)
	}
}

// TestOnExitRoundTrip proves an exit handler (spec.onExit) and the templates it
// references, which live outside the entrypoint DAG, survive import and recompile.
func TestOnExitRoundTrip(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/exit-handlers.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || wf.Settings.OnExit != "exit-handler" {
		t.Fatalf("onExit = %v, want exit-handler", wf.Settings)
	}
	// The handler steps template plus the templates it calls (send-email, celebrate,
	// cry) are captured as raw passthrough so they round-trip.
	if len(wf.RawTemplates) < 4 {
		t.Errorf("captured %d exit-handler templates, want >= 4", len(wf.RawTemplates))
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	for _, want := range []string{"onExit: exit-handler", "name: exit-handler", "name: send-email", "name: celebrate", "name: cry"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("recompiled manifest missing %q\n---\n%s", want, out)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestDagParallelismRoundTrip proves the entrypoint template's parallelism and
// fail-fast survive the flatten-to-nodes / synthesize-wrapper round-trip.
func TestDagParallelismRoundTrip(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/loops-arbitrary-sequential-steps.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || wf.Settings.DagParallelism == nil || *wf.Settings.DagParallelism != 1 {
		t.Fatalf("dagParallelism = %v, want 1", wf.Settings)
	}
	if wf.Settings.DagFailFast == nil || *wf.Settings.DagFailFast != true {
		t.Fatalf("dagFailFast = %v, want true", wf.Settings.DagFailFast)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	for _, want := range []string{"parallelism: 1", "failFast: true"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("recompiled manifest missing %q", want)
		}
	}
}

// TestNodeAdvancedExtrasRoundTrip proves the pod-level Advanced knobs added on
// top of the originals (daemon, sidecars, tolerations, priorityClassName,
// serviceAccountName, securityContext, per-step metrics) survive a typed node's
// compile -> decompile -> recover.
func TestNodeAdvancedExtrasRoundTrip(t *testing.T) {
	const src = `{
	  "workflowId": "w-adv2",
	  "name": "adv-extras",
	  "nodes": [
	    {
	      "id": "run",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": {
	        "daemon": true,
	        "priorityClassName": "high",
	        "schedulerName": "custom",
	        "serviceAccountName": "runner",
	        "tolerations": "- key: gpu\n  operator: Exists\n  effect: NoSchedule\n",
	        "sidecars": "- name: proxy\n  image: envoy:1.29\n",
	        "securityContext": "runAsUser: 1000\n",
	        "metrics": "prometheus:\n  - name: c\n    help: h\n    counter:\n      value: \"1\"\n"
	      },
	      "position": { "x": 0, "y": 0 }
	    }
	  ],
	  "edges": []
	}`
	out, err := compiler.Compile([]byte(src))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 || wf.Nodes[0].Advanced == nil {
		t.Fatalf("nodes = %+v, want 1 with Advanced", wf.Nodes)
	}
	a := wf.Nodes[0].Advanced
	if a.Daemon == nil || !*a.Daemon {
		t.Errorf("daemon = %v, want true", a.Daemon)
	}
	if a.PriorityClassName != "high" || a.SchedulerName != "custom" || a.ServiceAccountName != "runner" {
		t.Errorf("scheduling fields wrong: %+v", a)
	}
	for name, got := range map[string]string{
		"tolerations":     a.Tolerations,
		"sidecars":        a.Sidecars,
		"securityContext": a.SecurityContext,
		"metrics":         a.Metrics,
	} {
		if got == "" {
			t.Errorf("%s not recovered", name)
		}
	}
}

// TestPlainTemplateHasNoAdvanced guards the nil-return: a template carrying no
// Advanced knobs must decompile to a node with no Advanced block, unchanged.
func TestPlainTemplateHasNoAdvanced(t *testing.T) {
	golden, err := os.ReadFile("../compiler/testdata/hello-world.golden.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(golden)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	for _, n := range wf.Nodes {
		if n.Advanced != nil {
			t.Errorf("node %q got unexpected Advanced: %+v", n.ID, n.Advanced)
		}
	}
}

func assertDataEdge(t *testing.T, edges []ir.Edge, fromNode, fromPort, toNode, toPort string) {
	t.Helper()
	for _, e := range edges {
		if e.Kind == ir.EdgeData &&
			e.From.NodeID == fromNode && e.From.Port == fromPort &&
			e.To.NodeID == toNode && e.To.Port == toPort {
			return
		}
	}
	t.Errorf("missing data edge %s.%s -> %s.%s", fromNode, fromPort, toNode, toPort)
}

// TestUnknownTemplateBecomesRawNode: a task referencing a template whose shape
// maps to no node type is not rejected. Phase 0 passthrough emits it as a
// raw-template node that carries the template verbatim, so the workflow still
// imports and round-trips. A foreign plugin template is such a template, the
// plugin node claims only its own emitted templates by name, never a foreign
// plugin structurally.
func TestUnknownTemplateBecomesRawNode(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: mystery
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: t1
        template: some-unknown-template
  - name: some-unknown-template
    plugin:
      acme-executor:
        action: launch
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	n := wf.Nodes[0]
	if n.TypeID != registry.RawTemplateTypeID {
		t.Errorf("node typeId = %q, want %q", n.TypeID, registry.RawTemplateTypeID)
	}
	if !strings.Contains(string(n.Raw), "some-unknown-template") {
		t.Errorf("raw template does not carry the original template: %s", n.Raw)
	}

	// It must recompile without error.
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Compile(raw); err != nil {
		t.Fatalf("recompile: %v", err)
	}
}

// TestForeignNameCollisionDoesNotHardFail guards the reverse index: a foreign
// leaf template whose name collides with one of dagweave's synthetic template
// names but whose SHAPE does not fit that blueprint must not be force-fed to the
// wrong blueprint. Before the guard, a container literally named "http-request"
// hard-failed the entire import ("missing url parameter") because the reverse
// index keys on name alone. It must instead fall through to the structural
// fallback (or raw), import cleanly, and recompile.
func TestForeignNameCollisionDoesNotHardFail(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: collision
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: http-request
  - name: http-request
    container:
      image: curlimages/curl:8.0
      command: [curl, https://example.com]
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile hard-failed on a foreign name collision: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	// It is a container, so it must not be misresolved as the http-request node
	// (whose ConfigFromArguments expects an HTTP body). It lands on the structural
	// container fallback or a raw passthrough, never http-request.
	if got := wf.Nodes[0].TypeID; got == "http-request" {
		t.Errorf("foreign container was misresolved to http-request via the name index")
	}

	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Compile(raw); err != nil {
		t.Fatalf("recompile: %v", err)
	}
}

// TestPlainDataImportsAsTypedData: a plain foreign data leaf
// (data-transformations.yaml's list-log-files, an artifactPaths S3 source plus a
// transformation expression, no declared inputs) imports as a typed `data` node,
// not an opaque raw-template passthrough. Direct proof the data blueprint moved
// plain data templates from passthrough to typed/editable.
func TestPlainDataImportsAsTypedData(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/data-transformations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	var found *ir.Node
	for i := range wf.Nodes {
		if wf.Nodes[i].ID == "list-log-files" {
			found = &wf.Nodes[i]
		}
	}
	if found == nil {
		t.Fatalf("list-log-files node not found in %d nodes", len(wf.Nodes))
	}
	if found.TypeID != "data" {
		t.Fatalf("node typeId = %q, want %q (not %q)", found.TypeID, "data", registry.RawTemplateTypeID)
	}
	// The editable projection is populated off the source body.
	var cfg struct {
		Transformation []string `json:"transformation"`
	}
	if err := json.Unmarshal(found.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Transformation) != 1 || !strings.Contains(cfg.Transformation[0], "main.log") {
		t.Errorf("config transformation did not carry the source expression, got %v", cfg.Transformation)
	}
}

// TestDataWithInputsStaysRaw guards the fidelity boundary of the data blueprint: a
// plain data template is typed ONLY when it declares no template inputs. A data
// template that DOES declare inputs is filled by per-task arguments, and typing it
// (the blueprint carries no input ports) would faithfully reproduce the body while
// DROPPING those arguments. So it must stay a raw-template node,
// preserving the arguments verbatim through the round-trip.
func TestDataWithInputsStaysRaw(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: dt
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: list-files
        arguments:
          parameters:
          - name: prefix
            value: logs/A
  - name: list-files
    inputs:
      parameters:
      - name: prefix
    data:
      source:
        artifactPaths:
          name: bucket
          s3:
            bucket: my-bucket
            key: "{{inputs.parameters.prefix}}"
      transformation:
      - expression: "filter(data, {# endsWith \".log\"})"
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	for _, n := range wf.Nodes {
		if n.TypeID == "data" {
			t.Fatalf("input-declaring data typed as %q; it must stay raw to keep its task arguments", n.TypeID)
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
	if !strings.Contains(string(out), "logs/A") {
		t.Errorf("per-task argument dropped on round-trip; output:\n%s", out)
	}
}

// TestPlainContainerSetImportsAsTyped: a plain foreign containerSet leaf (two
// containers with a dependency, no declared inputs) imports as a typed
// `container-set-plain` node, not an opaque raw-template passthrough. A synthetic
// workflow is used: the only `containerSet:` template in the upstream
// corpus (artifacts-workflowtemplate.yaml) declares an input artifact (so it
// correctly stays raw, exercised by TestContainerSetWithInputsStaysRaw). This is
// the direct proof the container-set-plain blueprint moves a plain containerSet
// from passthrough to typed/editable.
func TestPlainContainerSetImportsAsTyped(t *testing.T) {
	y := `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: cs
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: build
        template: pod
  - name: pod
    containerSet:
      volumeMounts:
      - name: out
        mountPath: /out
      containers:
      - name: setup
        image: argoproj/argosay:v2
        command: [sh, -c]
        args: ["mkdir -p /out"]
      - name: run
        image: busybox:1.36
        dependencies: [setup]
        args: ["echo done"]
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	n := wf.Nodes[0]
	if n.TypeID != "container-set-plain" {
		t.Fatalf("node typeId = %q, want %q (not %q)", n.TypeID, "container-set-plain", registry.RawTemplateTypeID)
	}
	var cfg struct {
		Images []string `json:"images"`
	}
	if err := json.Unmarshal(n.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Images) != 2 || cfg.Images[0] != "argoproj/argosay:v2" || cfg.Images[1] != "busybox:1.36" {
		t.Errorf("config images did not carry the source images, got %v", cfg.Images)
	}
	// The verbatim body (volumeMounts, dependencies) must survive a recompile.
	raw, _ := json.Marshal(wf)
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	for _, want := range []string{"volumeMounts", "dependencies", "busybox:1.36"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("expected %q to survive round-trip; output:\n%s", want, out)
		}
	}
}

// TestContainerSetWithInputsStaysRaw guards the fidelity boundary of the
// container-set-plain blueprint: the corpus containerSet (artifacts-workflowtemplate)
// declares an input artifact filled per-task; typing it (the blueprint carries no
// input ports) would silently drop that. So it must stay a raw-template node.
func TestContainerSetWithInputsStaysRaw(t *testing.T) {
	data, err := os.ReadFile("../corpus/upstream/artifacts-workflowtemplate.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	for _, n := range wf.Nodes {
		if n.TypeID == "container-set-plain" {
			t.Fatalf("input-declaring containerSet typed as %q; it must stay raw to keep its task arguments", n.TypeID)
		}
	}
}

// A field with the wrong shape is named in words, not as Go's JSON type error.
func TestWrongShapeIsSaidPlainly(t *testing.T) {
	_, err := Decompile([]byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: legacy\nspec:\n  entrypoint: main\n  templates: main\n"))
	if err == nil {
		t.Fatal("decompiled a manifest whose templates is text")
	}
	if want := "spec.templates has to be a list, not text"; !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to say %q", err, want)
	}
	if strings.Contains(err.Error(), "v1alpha1") || strings.Contains(err.Error(), "unmarshal") {
		t.Errorf("error still reads as Go: %q", err)
	}
}
