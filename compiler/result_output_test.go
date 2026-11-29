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

// TestRunScriptResultFeedsWithParam: a run-script node emits stdout to Argo's
// implicit outputs.result, which a downstream node fans out over via withParam.
// Exercises the new run-script `result` output port and round-trips.
func TestRunScriptResultFeedsWithParam(t *testing.T) {
	const items = "{{tasks.split.outputs.result}}"
	src := ir.Workflow{
		Name: "fanout-over-result",
		Nodes: []ir.Node{
			{
				ID:     "split",
				TypeID: "run-script",
				Config: json.RawMessage(`{"language":"bash","source":"echo '[\"a\",\"b\"]'"}`),
			},
			{
				ID:      "work",
				TypeID:  "run-script",
				Config:  json.RawMessage(`{"language":"bash","source":"echo item"}`),
				ForEach: &ir.ForEach{Items: items},
			},
		},
		Edges: []ir.Edge{{
			ID:   "e1",
			Kind: ir.EdgeControl,
			From: ir.Endpoint{NodeID: "split", Port: "run-after"},
			To:   ir.Endpoint{NodeID: "work", Port: "run-after"},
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

	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatalf("parse emitted YAML: %v", err)
	}
	dag := findDAG(t, &wft)
	var work *wfv1.DAGTask
	for i := range dag.Tasks {
		if dag.Tasks[i].WithParam != "" {
			work = &dag.Tasks[i]
		}
	}
	if work == nil {
		t.Fatalf("no task with withParam in:\n%s", out)
	}
	if work.WithParam != items {
		t.Errorf("withParam = %q, want %q", work.WithParam, items)
	}

	// Round-trip: decompile then recompile reproduces the same YAML.
	wf, err := decompiler.Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	back, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Compile(back)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if string(got) != string(out) {
		t.Errorf("round-trip mismatch.\n--- first ---\n%s\n--- second ---\n%s", out, got)
	}
}

// TestAutoResultBindsToOutputsResult: a data edge from an auto-result port must
// reference Argo's implicit outputs.result, not outputs.parameters.<name> (which
// never resolves for a stdout-captured result). Guards the http-request/eaf.5 fix.
func TestAutoResultBindsToOutputsResult(t *testing.T) {
	src := ir.Workflow{
		Name: "auto-result",
		Nodes: []ir.Node{
			{
				ID:     "producer",
				TypeID: "run-script",
				Config: json.RawMessage(`{"language":"bash","source":"echo hi"}`),
			},
			{
				ID:     "consumer",
				TypeID: "k8s-resource",
				Config: json.RawMessage(`{"action":"apply","manifest":"kind: ConfigMap"}`),
			},
		},
		Edges: []ir.Edge{{
			ID:   "e1",
			Kind: ir.EdgeData,
			From: ir.Endpoint{NodeID: "producer", Port: "result"},
			To:   ir.Endpoint{NodeID: "consumer", Port: "value"},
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
	s := string(out)
	if !strings.Contains(s, ".outputs.result}}") {
		t.Errorf("expected an outputs.result reference in:\n%s", s)
	}
	if strings.Contains(s, "outputs.parameters.result") {
		t.Errorf("auto-result must not bind via outputs.parameters.result:\n%s", s)
	}
}
