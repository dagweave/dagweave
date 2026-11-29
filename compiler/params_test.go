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

// TestGlobalParamsCompileAndRoundTrip: a workflow with a global param emits
// spec.arguments.parameters and survives a decompile round-trip.
func TestGlobalParamsCompileAndRoundTrip(t *testing.T) {
	targets := `["a","b"]`
	src := ir.Workflow{
		Name: "params",
		Params: []ir.Param{
			{Name: "targets", Value: &targets, Description: "hosts to deploy"},
		},
		Nodes: []ir.Node{
			{
				ID:     "checkout",
				TypeID: "git-checkout",
				Config: json.RawMessage(`{"repoUrl":"{{workflow.parameters.targets}}","revision":"main"}`),
			},
			{
				ID:     "edit",
				TypeID: "run-script",
				Config: json.RawMessage(`{"language":"bash","source":"echo hi"}`),
			},
		},
		Edges: []ir.Edge{{
			ID:   "e1",
			Kind: ir.EdgeData,
			From: ir.Endpoint{NodeID: "checkout", Port: "repo"},
			To:   ir.Endpoint{NodeID: "edit", Port: "repo"},
		}},
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}

	out, err := Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	// The emitted YAML must carry the parameter under spec.arguments.
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatalf("parse emitted YAML: %v", err)
	}
	if len(wft.Spec.Arguments.Parameters) != 1 {
		t.Fatalf("spec.arguments.parameters = %d, want 1", len(wft.Spec.Arguments.Parameters))
	}
	got := wft.Spec.Arguments.Parameters[0]
	if got.Name != "targets" || got.Value == nil || got.Value.String() != `["a","b"]` {
		t.Errorf("param = %+v, want name=targets value=[\"a\",\"b\"]", got)
	}
	if !strings.Contains(string(out), "arguments:") {
		t.Errorf("expected spec.arguments block in YAML:\n%s", out)
	}

	// Round-trip: decompile then recompile must reproduce the same YAML.
	wf, err := decompiler.Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Params) != 1 || wf.Params[0].Name != "targets" ||
		wf.Params[0].Value == nil || *wf.Params[0].Value != targets {
		t.Fatalf("decompiled params = %+v, want one 'targets' param", wf.Params)
	}
	if wf.Params[0].Description != "hosts to deploy" {
		t.Errorf("param description = %q, want %q", wf.Params[0].Description, "hosts to deploy")
	}
	back, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := Compile(back)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if string(got2) != string(out) {
		t.Errorf("round-trip mismatch.\n--- first ---\n%s\n--- second ---\n%s", out, got2)
	}
}
