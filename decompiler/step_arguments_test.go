package decompiler

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// The editor's Arguments section writes a raw or subflow step's arguments and a
// reference step's config.params. An edit to step B's value has to reach B's task
// on compile and leave the steps sharing its template alone.
func TestEditedStepArgumentReachesOnlyItsTask(t *testing.T) {
	cases := []struct {
		file, typeID string
	}{
		{"dag-diamond.yaml", registry.RawTemplateTypeID},
		{"dag-nested.yaml", registry.SubflowTypeID},
		{"workflow-template-dag.yaml", registry.CatalogRefTypeID},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			data, err := os.ReadFile("../corpus/upstream/" + c.file)
			if err != nil {
				t.Fatal(err)
			}
			wf, err := Decompile(data)
			if err != nil {
				t.Fatalf("decompile: %v", err)
			}
			for i := range wf.Nodes {
				n := &wf.Nodes[i]
				if n.TypeID != c.typeID {
					t.Fatalf("node %q: typeId = %q, want %q", n.ID, n.TypeID, c.typeID)
				}
				if n.ID == "B" {
					setMessage(t, n, "edited")
				}
			}
			raw, err := json.Marshal(wf)
			if err != nil {
				t.Fatal(err)
			}
			out, err := compiler.Compile(raw)
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			var compiled wfv1.Workflow
			if err := yaml.Unmarshal(out, &compiled); err != nil {
				t.Fatalf("parse compiled: %v", err)
			}
			entry := templateByName(t, &compiled.Spec, compiled.Spec.Entrypoint)
			want := map[string]string{"A": "A", "B": "edited", "D": "D"}
			for _, task := range entry.DAG.Tasks {
				w, ok := want[task.Name]
				if !ok {
					continue
				}
				p := task.Arguments.GetParameterByName("message")
				if p == nil || p.Value == nil || p.Value.String() != w {
					t.Errorf("task %s: message = %v, want %q", task.Name, p, w)
				}
				delete(want, task.Name)
			}
			if len(want) != 0 {
				t.Errorf("compiled entrypoint is missing tasks %v", want)
			}
		})
	}
}

// setMessage sets the message argument where the editor keeps it for this kind of step.
func setMessage(t *testing.T, n *ir.Node, v string) {
	t.Helper()
	if n.TypeID == registry.CatalogRefTypeID {
		var cfg ir.CatalogRefConfig
		if err := json.Unmarshal(n.Config, &cfg); err != nil {
			t.Fatal(err)
		}
		cfg.Params["message"] = v
		b, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		n.Config = b
		return
	}
	var args wfv1.Arguments
	if err := json.Unmarshal(n.Arguments, &args); err != nil {
		t.Fatal(err)
	}
	// GetParameterByName hands back a copy, so the edit goes through the index.
	i := slices.IndexFunc(args.Parameters, func(p wfv1.Parameter) bool { return p.Name == "message" })
	if i < 0 {
		t.Fatalf("node %q passes no message: %s", n.ID, n.Arguments)
	}
	args.Parameters[i].Value = wfv1.AnyStringPtr(v)
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	n.Arguments = b
}
