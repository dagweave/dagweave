package compiler

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/ir"
)

// TestForEachCompilesToWithParam: a node with a ForEach emits withParam on its
// DAG task and round-trips through decompile.
func TestForEachCompilesToWithParam(t *testing.T) {
	const items = "{{workflow.parameters.targets}}"
	src := ir.Workflow{
		Name: "fanout",
		Nodes: []ir.Node{{
			ID:      "deploy",
			TypeID:  "k8s-resource",
			Config:  json.RawMessage(`{"action":"apply","manifest":"kind: ConfigMap"}`),
			ForEach: &ir.ForEach{Items: items},
		}},
		Edges: []ir.Edge{},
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
	if len(dag.Tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(dag.Tasks))
	}
	if got := dag.Tasks[0].WithParam; got != items {
		t.Errorf("withParam = %q, want %q", got, items)
	}

	// Round-trip: decompile recovers the forEach.
	wf, err := decompiler.Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	fe := wf.Nodes[0].ForEach
	if fe == nil || fe.Items != items {
		t.Fatalf("forEach = %+v, want items=%q", fe, items)
	}
}

// TestNodeVersionPinResolves: an explicit matching pin compiles; a bad pin errors.
func TestNodeVersionPinResolves(t *testing.T) {
	good := ir.Workflow{
		Name: "pin",
		Nodes: []ir.Node{{
			ID:          "deploy",
			TypeID:      "k8s-resource",
			Config:      json.RawMessage(`{"action":"apply","manifest":"kind: ConfigMap"}`),
			NodeVersion: "1.0.0",
		}},
		Edges: []ir.Edge{},
	}
	raw, _ := json.Marshal(good)
	if _, err := Compile(raw); err != nil {
		t.Fatalf("compile with matching pin: %v", err)
	}

	bad := good
	bad.Nodes = []ir.Node{{
		ID:          "deploy",
		TypeID:      "k8s-resource",
		Config:      json.RawMessage(`{"action":"apply","manifest":"kind: ConfigMap"}`),
		NodeVersion: "9.9.9",
	}}
	raw, _ = json.Marshal(bad)
	if _, err := Compile(raw); err == nil {
		t.Fatal("expected error compiling with unavailable version pin, got nil")
	}
}

func findDAG(t *testing.T, wft *wfv1.WorkflowTemplate) *wfv1.DAGTemplate {
	t.Helper()
	for i := range wft.Spec.Templates {
		if d := wft.Spec.Templates[i].DAG; d != nil {
			return d
		}
	}
	t.Fatal("no DAG template found")
	return nil
}
