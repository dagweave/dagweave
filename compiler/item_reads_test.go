package compiler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/registry"
)

// loopingItemReads is one node per loop shape the compiler emits, each reading its
// item where that node type puts user text: args and env, a script body, and args.
func loopingItemReads(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "looping-item-reads.ir.json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Argo substitutes item into the task alone, so every read has to be on the task
// by the time the manifest leaves, with the template reading it as an input.
func TestALoopingNodeReadsItsItemThroughItsTask(t *testing.T) {
	out, err := Compile(loopingItemReads(t))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if err := ValidateArgoAccepts(out); err != nil {
		t.Errorf("Argo would refuse this: %v", err)
	}
	var wf wfv1.Workflow
	if err := yaml.Unmarshal(out, &wf); err != nil {
		t.Fatal(err)
	}
	byName := map[string]wfv1.Template{}
	for _, tmpl := range wf.Spec.Templates {
		byName[tmpl.Name] = tmpl
		if tmpl.Container == nil && tmpl.Script == nil {
			continue
		}
		body, _ := json.Marshal(tmpl)
		if m := registry.ItemRead.FindString(string(body)); m != "" {
			t.Errorf("template %s still reads %s, which Argo only substitutes on the task", tmpl.Name, m)
		}
	}
	want := map[string]map[string]string{
		"build": {"item-os": "{{item.os}}"},
		"shout": {"item": "{{item}}"},
		"count": {"item": "{{item}}"},
	}
	tasks := 0
	for _, tmpl := range wf.Spec.Templates {
		if tmpl.DAG == nil {
			continue
		}
		for _, task := range tmpl.DAG.Tasks {
			reads, ok := want[task.Name]
			if !ok {
				continue
			}
			tasks++
			for name, read := range reads {
				arg := task.Arguments.GetParameterByName(name)
				if arg == nil || arg.Value == nil || arg.Value.String() != read {
					t.Errorf("task %s should pass %s as argument %s, got %+v", task.Name, read, name, arg)
				}
				if inputs := byName[task.Template].Inputs; inputs.GetParameterByName(name) == nil {
					t.Errorf("template %s should declare input %s for the task to fill", task.Template, name)
				}
			}
		}
	}
	if tasks != len(want) {
		t.Fatalf("found %d of the %d looping tasks, so this checked less than it says", tasks, len(want))
	}
}

// Templates are shared by name, and a node that does not loop keeps its reads, so
// the two cannot share a template even when their config is the same.
func TestALoopingNodeKeepsATemplateOfItsOwn(t *testing.T) {
	const graph = `{"workflowId":"w","name":"x","nodes":[
		{"id":"looped","typeId":"run-container","name":"looped","position":{"x":0,"y":0},
		 "config":{"image":"alpine:3.20","command":"sh","args":["-c","echo {{item}}"]},"withItems":["a","b"]},
		{"id":"once","typeId":"run-container","name":"once","position":{"x":0,"y":0},
		 "config":{"image":"alpine:3.20","command":"sh","args":["-c","echo {{item}}"]}}
	],"edges":[]}`
	out, err := Compile([]byte(graph))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var wf wfv1.Workflow
	if err := yaml.Unmarshal(out, &wf); err != nil {
		t.Fatal(err)
	}
	used := map[string]string{}
	for _, tmpl := range wf.Spec.Templates {
		if tmpl.DAG != nil {
			for _, task := range tmpl.DAG.Tasks {
				used[task.Name] = task.Template
			}
		}
	}
	if used["looped"] == "" || used["looped"] == used["once"] {
		t.Errorf("looped and once must run different templates, got %q and %q", used["looped"], used["once"])
	}
}

// Moving the reads is the compiler's business, not the author's, so importing the
// manifest has to give back the node exactly as it was written.
func TestALoopingNodesItemReadsRoundTrip(t *testing.T) {
	ir := loopingItemReads(t)
	first, err := Compile(ir)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := decompiler.Decompile(first)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	var source struct {
		Nodes []struct {
			ID     string          `json:"id"`
			Config json.RawMessage `json:"config"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(ir, &source); err != nil {
		t.Fatal(err)
	}
	for _, s := range source.Nodes {
		var want, got any
		_ = json.Unmarshal(s.Config, &want)
		found := false
		for _, n := range wf.Nodes {
			if n.ID != s.ID {
				continue
			}
			found = true
			_ = json.Unmarshal(n.Config, &got)
		}
		if !found || !reflect.DeepEqual(want, got) {
			t.Errorf("node %s came back as %v, want %v", s.ID, got, want)
		}
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Compile(raw)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if string(first) != string(second) {
		t.Errorf("the round trip did not settle:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}
