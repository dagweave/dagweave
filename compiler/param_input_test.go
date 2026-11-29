package compiler

import (
	"encoding/json"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/ir"
)

// TestScriptReadingSiblingResultDirectlyIsRefused: the mistake an author makes
// first. A leaf template's scope is its own inputs, so a script source naming
// {{tasks.X.…}} resolves against nothing and Argo refuses the whole workflow.
func TestScriptReadingSiblingResultDirectlyIsRefused(t *testing.T) {
	src := ir.Workflow{
		Name: "script-reads-sibling",
		Nodes: []ir.Node{
			{ID: "fetch", TypeID: "http-request", Config: json.RawMessage(`{"url":"https://example.invalid/rows","method":"GET"}`)},
			{ID: "reshape", TypeID: "run-script", Config: json.RawMessage(`{"language":"python","source":"import json\nprint(json.loads('''{{tasks.fetch.outputs.result}}'''))"}`)},
		},
		Edges: []ir.Edge{{
			ID: "e1", Kind: ir.EdgeControl,
			From: ir.Endpoint{NodeID: "fetch", Port: "run-after"},
			To:   ir.Endpoint{NodeID: "reshape", Port: "run-after"},
		}},
	}
	manifest := compileIR(t, src)
	err := ValidateArgoAccepts(manifest)
	if err == nil {
		t.Fatalf("a script body reading {{tasks.fetch.…}} must be refused, got nil:\n%s", manifest)
	}
	if !strings.Contains(err.Error(), "tasks.fetch") {
		t.Errorf("refusal should name the dead reference, got: %v", err)
	}
}

// TestScriptReadsHTTPResultThroughDeclaredParam is the working alternative: the
// consumer declares a param, the compiler binds the producer's result to it as a
// task argument, and the body reads it from its own inputs. An http-request
// producer is the case the working tree cannot serve, since an http template runs
// on the agent and has no artifact to hand anyone.
func TestScriptReadsHTTPResultThroughDeclaredParam(t *testing.T) {
	src := ir.Workflow{
		Name: "script-reads-http",
		Nodes: []ir.Node{
			{ID: "fetch", TypeID: "http-request", Name: "Pull rows", Config: json.RawMessage(`{"url":"https://example.invalid/rows","method":"GET"}`)},
			{ID: "reshape", TypeID: "run-script", Config: json.RawMessage(`{"language":"python","source":"import json\nprint(json.loads('''{{inputs.parameters.rows}}'''))","params":["rows"]}`)},
		},
		Edges: []ir.Edge{{
			ID: "e1", Kind: ir.EdgeData,
			From: ir.Endpoint{NodeID: "fetch", Port: "result"},
			To:   ir.Endpoint{NodeID: "reshape", Port: "rows"},
		}},
	}
	manifest := compileIR(t, src)
	if err := ValidateArgoAccepts(manifest); err != nil {
		t.Fatalf("ValidateArgoAccepts: %v\n%s", err, manifest)
	}

	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(manifest, &wft); err != nil {
		t.Fatalf("parse emitted YAML: %v", err)
	}
	dag := findDAG(t, &wft)
	var reshape *wfv1.DAGTask
	for i := range dag.Tasks {
		if dag.Tasks[i].Name == "reshape" {
			reshape = &dag.Tasks[i]
		}
	}
	if reshape == nil {
		t.Fatalf("no run-script task in:\n%s", manifest)
	}
	got, ok := reshape.Arguments.Parameters[0].Value, len(reshape.Arguments.Parameters) == 1
	if !ok {
		t.Fatalf("want one parameter argument, got %d", len(reshape.Arguments.Parameters))
	}
	const want = "{{tasks.pull-rows.outputs.result}}"
	if reshape.Arguments.Parameters[0].Name != "rows" || got.String() != want {
		t.Errorf("argument = %s=%s, want rows=%s", reshape.Arguments.Parameters[0].Name, got, want)
	}

	// The declared input is what puts the reference in the body's scope, and its
	// default is what keeps an unwired copy of the same template admissible.
	var tmpl *wfv1.Template
	for i := range wft.Spec.Templates {
		if wft.Spec.Templates[i].Name == reshape.Template {
			tmpl = &wft.Spec.Templates[i]
		}
	}
	if tmpl == nil {
		t.Fatalf("no template %q in:\n%s", reshape.Template, manifest)
	}
	if len(tmpl.Inputs.Parameters) != 1 || tmpl.Inputs.Parameters[0].Name != "rows" {
		t.Fatalf("template inputs = %+v, want one named rows", tmpl.Inputs.Parameters)
	}
	if tmpl.Inputs.Parameters[0].Default == nil || tmpl.Inputs.Parameters[0].Default.String() != "" {
		t.Errorf("declared input default = %v, want an empty string", tmpl.Inputs.Parameters[0].Default)
	}

	// Opening and saving the workflow must not lose the declaration.
	wf, err := decompiler.Decompile(manifest)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	back, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Compile(back)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if string(again) != string(manifest) {
		t.Errorf("round-trip changed the manifest:\n--- first ---\n%s\n--- again ---\n%s", manifest, again)
	}
}

// TestContainerReadsResultThroughDeclaredParam is the same lane for the node type
// whose args and env are baked into the body instead of a script source.
func TestContainerReadsResultThroughDeclaredParam(t *testing.T) {
	src := ir.Workflow{
		Name: "container-reads-result",
		Nodes: []ir.Node{
			{ID: "count", TypeID: "run-script", Config: json.RawMessage(`{"language":"bash","source":"echo 12"}`)},
			{ID: "load", TypeID: "run-container", Config: json.RawMessage(`{"image":"alpine:3.20","command":"sh","args":["-c","echo \"$ROWS\""],"env":[{"name":"ROWS","value":"{{inputs.parameters.rows}}"}],"params":["rows"]}`)},
		},
		Edges: []ir.Edge{{
			ID: "e1", Kind: ir.EdgeData,
			From: ir.Endpoint{NodeID: "count", Port: "result"},
			To:   ir.Endpoint{NodeID: "load", Port: "rows"},
		}},
	}
	manifest := compileIR(t, src)
	if err := ValidateArgoAccepts(manifest); err != nil {
		t.Fatalf("ValidateArgoAccepts: %v\n%s", err, manifest)
	}
	if !strings.Contains(string(manifest), "{{tasks.count.outputs.result}}") {
		t.Errorf("no binding to the producer's result in:\n%s", manifest)
	}
	// No second copy of env, so nothing can carry the reference into the caller.
	if strings.Contains(string(manifest), "name: env") {
		t.Errorf("env must not travel as an argument or an input:\n%s", manifest)
	}
}

// TestDeclaredParamCannotShadowNodeConfig: run-container spends five input
// parameters on its own config, and a declared param taking one of those names
// would replace that value with an upstream one instead of failing.
func TestDeclaredParamCannotShadowNodeConfig(t *testing.T) {
	src := ir.Workflow{
		Name: "shadowed-param",
		Nodes: []ir.Node{
			{ID: "load", TypeID: "run-container", Config: json.RawMessage(`{"image":"alpine:3.20","params":["image"]}`)},
		},
		Edges: []ir.Edge{},
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compile(raw); err == nil {
		t.Fatal("a params entry named image must be refused")
	} else if !strings.Contains(err.Error(), "image") {
		t.Errorf("refusal should name the clash, got: %v", err)
	}
}

// TestArgumentReadingAnUndeclaredInputIsRefused is the second half of the same
// scope rule. A task argument is substituted in the caller's scope, where a leaf's
// own inputs mean nothing, so an argument naming a declared param of the callee
// is refused. The compiler does not emit such an argument for run-container,
// so the manifest here is written out by hand.
func TestArgumentReadingAnUndeclaredInputIsRefused(t *testing.T) {
	const leaked = `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: leaked-input
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: leaf
        arguments:
          parameters:
          - name: env
            value: '[{"name":"ROWS","value":"{{inputs.parameters.rows}}"}]'
          - name: rows
            value: hello
  - name: leaf
    inputs:
      parameters:
      - name: env
      - name: rows
    container:
      image: alpine:3.20
`
	err := ValidateArgoAccepts([]byte(leaked))
	if err == nil {
		t.Fatal("an argument reading an input the enclosing template does not declare must be refused")
	}
	if !strings.Contains(err.Error(), "inputs.parameters.rows") {
		t.Errorf("refusal should name the dead reference, got: %v", err)
	}

	// The same reference is fine once the template around it declares the input.
	declared := strings.Replace(leaked,
		"  - name: main\n    dag:",
		"  - name: main\n    inputs:\n      parameters:\n      - name: rows\n    dag:", 1)
	if err := ValidateArgoAccepts([]byte(declared)); err != nil {
		t.Errorf("a declared input must pass: %v", err)
	}
}

func compileIR(t *testing.T, wf ir.Workflow) []byte {
	t.Helper()
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return out
}

// The compiler produces this shape from an ordinary run-script node: a source with
// {{inputs.parameters.rows}} typed into it and no params entry compiled and passed
// the gate, and the cluster refused the whole submission.
func TestScriptBodyReadingAnUndeclaredInputIsRefused(t *testing.T) {
	src := ir.Workflow{
		Name: "body-reads-undeclared-input",
		Kind: "Workflow",
		Nodes: []ir.Node{
			{ID: "reshape", TypeID: "run-script", Config: json.RawMessage(`{"language":"bash","source":"echo {{inputs.parameters.rows}}"}`)},
		},
		Edges: []ir.Edge{},
	}
	manifest := compileIR(t, src)
	err := ValidateArgoAccepts(manifest)
	if err == nil {
		t.Fatalf("a script body reading an input it does not declare must be refused, got nil:\n%s", manifest)
	}
	if !strings.Contains(err.Error(), "failed to resolve {{inputs.parameters.rows}}") {
		t.Errorf("refusal should quote Argo's own message, got: %v", err)
	}
}

// The other scope, same node type, same absence of a declaration. A run is
// dispatched as a bare Workflow (api/runs.go forceWorkflowKind), which is the
// kind Argo asks this question of.
func TestScriptBodyReadingAnUndeclaredWorkflowParameterIsRefused(t *testing.T) {
	src := ir.Workflow{
		Name: "body-reads-undeclared-wf-param",
		Kind: "Workflow",
		Nodes: []ir.Node{
			{ID: "reshape", TypeID: "run-script", Config: json.RawMessage(`{"language":"bash","source":"echo {{workflow.parameters.nope}}"}`)},
		},
		Edges: []ir.Edge{},
	}
	manifest := compileIR(t, src)
	err := ValidateArgoAccepts(manifest)
	if err == nil {
		t.Fatalf("a script body reading an undeclared workflow parameter must be refused, got nil:\n%s", manifest)
	}
	if !strings.Contains(err.Error(), "failed to resolve {{workflow.parameters.nope}}") {
		t.Errorf("refusal should quote Argo's own message, got: %v", err)
	}
}
