package decompiler

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// TestWorkflowTemplateRefDecompilesToOneNode: a workflow whose spec is just a
// spec.workflowTemplateRef (no local templates) decompiles to exactly ONE
// workflow-template-ref display node carrying the referenced template's name,
// cluster scope, entrypoint and passed arguments, instead of the blank canvas
// (zero nodes) it produced before. The ref also stays in Settings so the compiler
// can emit it.
func TestWorkflowTemplateRefDecompilesToOneNode(t *testing.T) {
	y := `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: hello-
spec:
  entrypoint: print-message
  arguments:
    parameters:
      - name: message
        value: "hello world"
  workflowTemplateRef:
    name: cluster-workflow-template-print-message
    clusterScope: true
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1 (the workflow-template-ref node)", len(wf.Nodes))
	}
	n := wf.Nodes[0]
	if n.TypeID != registry.WorkflowTemplateRefTypeID {
		t.Fatalf("node typeId = %q, want %q", n.TypeID, registry.WorkflowTemplateRefTypeID)
	}
	var cfg ir.WorkflowTemplateRefConfig
	if err := json.Unmarshal(n.Config, &cfg); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if cfg.Name != "cluster-workflow-template-print-message" || !cfg.ClusterScope {
		t.Errorf("config = %+v, want name=cluster-workflow-template-print-message clusterScope=true", cfg)
	}
	if cfg.Entrypoint != "print-message" {
		t.Errorf("config entrypoint = %q, want print-message", cfg.Entrypoint)
	}
	if len(cfg.Parameters) != 1 || cfg.Parameters[0].Name != "message" ||
		cfg.Parameters[0].Value == nil || *cfg.Parameters[0].Value != "hello world" {
		t.Errorf("config parameters = %+v, want [{message hello world}]", cfg.Parameters)
	}
	// The ref stays authoritative in Settings, that is what the compiler emits from.
	if wf.Settings == nil || wf.Settings.WorkflowTemplateRef == nil ||
		wf.Settings.WorkflowTemplateRef.Name != "cluster-workflow-template-print-message" ||
		!wf.Settings.WorkflowTemplateRef.ClusterScope {
		t.Errorf("settings.workflowTemplateRef = %+v, want the ref preserved", wf.Settings)
	}
}

// TestWorkflowTemplateRefRoundTrips: the workflow-template-ref node compiles back to
// an equivalent spec.workflowTemplateRef (same name + clusterScope) with NO local
// templates and no synthesized wrapper DAG, the ref-only workflow round-trips
// exactly as it did before the display node existed.
func TestWorkflowTemplateRefRoundTrips(t *testing.T) {
	for _, tc := range []struct {
		name         string
		refName      string
		clusterScope bool
	}{
		{"namespaced", "workflow-template-submittable", false},
		{"cluster", "cluster-workflow-template-submittable", true},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			cfg := ir.WorkflowTemplateRefConfig{Name: tc.refName, ClusterScope: tc.clusterScope}
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatalf("marshal cfg: %v", err)
			}
			wf := ir.Workflow{
				WorkflowID: "w",
				Name:       "w",
				Settings:   &ir.Settings{WorkflowTemplateRef: &ir.WorkflowTemplateRef{Name: tc.refName, ClusterScope: tc.clusterScope}},
				Nodes: []ir.Node{{
					ID:     "workflow-template-ref",
					TypeID: registry.WorkflowTemplateRefTypeID,
					Name:   tc.refName,
					Config: raw,
				}},
				Edges: []ir.Edge{},
			}
			irJSON, err := json.Marshal(wf)
			if err != nil {
				t.Fatalf("marshal IR: %v", err)
			}
			out, err := compiler.Compile(irJSON)
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			var wft wfv1.WorkflowTemplate
			if err := yaml.Unmarshal(out, &wft); err != nil {
				t.Fatalf("parse: %v", err)
			}
			// The display node contributes NO local template, the ref supplies them.
			if len(wft.Spec.Templates) != 0 {
				t.Errorf("templates = %d, want 0 (ref-only workflow):\n%s", len(wft.Spec.Templates), out)
			}
			if wft.Spec.Entrypoint != "" {
				t.Errorf("entrypoint = %q, want empty (ref-only workflow)", wft.Spec.Entrypoint)
			}
			if wft.Spec.WorkflowTemplateRef == nil ||
				wft.Spec.WorkflowTemplateRef.Name != tc.refName ||
				wft.Spec.WorkflowTemplateRef.ClusterScope != tc.clusterScope {
				t.Fatalf("spec.workflowTemplateRef = %+v, want {Name:%s ClusterScope:%v}", wft.Spec.WorkflowTemplateRef, tc.refName, tc.clusterScope)
			}
		})
	}
}
