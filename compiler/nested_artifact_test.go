package compiler_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
)

const nestedOutputsYAML = `
apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: nested-outputs
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: sub
            template: nested
          - name: use
            depends: sub
            template: TYPED
            arguments:
              artifacts:
                - name: repo
                  from: "{{tasks.sub.outputs.artifacts.repo}}"
              parameters:
                - name: sha
                  value: "{{tasks.sub.outputs.parameters.sha}}"
          - name: raw
            depends: sub
            template: reader
            arguments:
              artifacts:
                - name: repo
                  from: "{{tasks.sub.outputs.artifacts.repo}}"
              parameters:
                - name: sha
                  value: "{{tasks.sub.outputs.parameters.sha}}"
    - name: nested
      outputs:
        artifacts:
          - name: repo
            from: "{{tasks.make.outputs.artifacts.repo}}"
        parameters:
          - name: sha
            valueFrom:
              parameter: "{{tasks.make.outputs.parameters.sha}}"
      dag:
        tasks:
          - name: make
            template: maker
    - name: maker
      container:
        image: alpine:3.20
      outputs:
        artifacts:
          - name: repo
            path: /work
        parameters:
          - name: sha
            valueFrom:
              path: /tmp/sha
    - name: reader
      inputs:
        artifacts:
          - name: repo
            path: /work
        parameters:
          - name: sha
      resource:
        action: create
        manifest: "{}"
    - name: TYPED
      inputs:
        artifacts:
          - name: repo
            path: /work
        parameters:
          - name: sha
      outputs:
        artifacts:
          - name: repo
            path: /work
      BODY
`

func TestNestedWorkflowOutputsReachATypedStep(t *testing.T) {
	for typeID, body := range map[string]string{
		"run-script":    "script:\n        image: alpine:3.20\n        command: [sh]\n        workingDir: /work\n        source: ls",
		"run-container": "container:\n        image: alpine:3.20\n        command: [ls]\n        workingDir: /work",
	} {
		t.Run(typeID, func(t *testing.T) {
			name := typeID + "-aaaaaaaaaaaa"
			src := strings.NewReplacer("TYPED", name, "BODY", body).Replace(nestedOutputsYAML)
			res, err := decompiler.Decompile([]byte(src))
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range res.Nodes {
				if n.ID == "use" && n.TypeID != typeID {
					t.Fatalf("use imported as %s", n.TypeID)
				}
			}
			body, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			out, err := compiler.Compile(body)
			if err != nil {
				t.Fatal(err)
			}
			var wf wfv1.Workflow
			if err := yaml.Unmarshal(out, &wf); err != nil {
				t.Fatal(err)
			}
			tmpls := map[string]wfv1.Template{}
			for _, tm := range wf.Spec.Templates {
				tmpls[tm.Name] = tm
			}
			seen := 0
			for _, task := range tmpls["main"].DAG.Tasks {
				if task.Name != "use" && task.Name != "raw" {
					continue
				}
				seen++
				got := map[string][]string{}
				for _, a := range task.Arguments.Artifacts {
					got[a.Name] = append(got[a.Name], a.From)
				}
				for _, p := range task.Arguments.Parameters {
					if p.Name == "sha" {
						got[p.Name] = append(got[p.Name], p.Value.String())
					}
				}
				want := map[string][]string{
					"repo": {"{{tasks.sub.outputs.artifacts.repo}}"},
					"sha":  {"{{tasks.sub.outputs.parameters.sha}}"},
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("task %s arguments = %v, want %v", task.Name, got, want)
				}
				for _, a := range tmpls[task.Template].Inputs.Artifacts {
					if a.Name == "repo" && a.Optional {
						t.Errorf("task %s: repo input is optional", task.Name)
					}
				}
			}
			if seen != 2 {
				t.Fatalf("found %d consuming tasks, want 2", seen)
			}
		})
	}
}

// A raw producer into typed consumers, on the names that could be bound wrongly:
// a value and a file both called repo, a value the consumer already holds, a
// templateRef step that names no inputs, and an output or port that does not exist.
func TestRawOutputsBindByLaneAndOnce(t *testing.T) {
	const doc = `{
	  "name": "w",
	  "nodes": [
	    {"id": "make", "typeId": "raw-template", "raw": {"name": "maker", "container": {"image": "alpine"},
	      "outputs": {"artifacts": [{"name": "tree", "path": "/w"}], "parameters": [{"name": "url", "valueFrom": {"path": "/u"}}]}}},
	    {"id": "param", "typeId": "run-container", "config": {"image": "alpine", "params": ["repo"]}},
	    {"id": "both", "typeId": "run-container", "config": {"image": "alpine", "params": ["repo"]}},
	    {"id": "held", "typeId": "catalog-ref", "config": {"wftName": "t", "template": "m", "params": {"url": "kept"}}},
	    {"id": "ref", "typeId": "catalog-ref", "config": {"wftName": "t", "template": "m"}}
	  ],
	  "edges": [
	    {"id": "1", "kind": "data", "from": {"nodeId": "make", "port": "url"}, "to": {"nodeId": "param", "port": "repo"}},
	    {"id": "2", "kind": "data", "from": {"nodeId": "make", "port": "url"}, "to": {"nodeId": "both", "port": "repo"}},
	    {"id": "3", "kind": "data", "from": {"nodeId": "make", "port": "tree"}, "to": {"nodeId": "both", "port": "repo"}},
	    {"id": "4", "kind": "data", "from": {"nodeId": "make", "port": "url"}, "to": {"nodeId": "held", "port": "url"}},
	    {"id": "5", "kind": "data", "from": {"nodeId": "make", "port": "gone"}, "to": {"nodeId": "param", "port": "repo"}},
	    {"id": "6", "kind": "data", "from": {"nodeId": "make", "port": "url"}, "to": {"nodeId": "param", "port": "nope"}},
	    {"id": "7", "kind": "data", "from": {"nodeId": "make", "port": "tree"}, "to": {"nodeId": "both", "port": "repo"}},
	    {"id": "8", "kind": "data", "from": {"nodeId": "make", "port": "url"}, "to": {"nodeId": "ref", "port": "url"}},
	    {"id": "9", "kind": "data", "from": {"nodeId": "make", "port": "tree"}, "to": {"nodeId": "ref", "port": "repo"}},
	    {"id": "10", "kind": "data", "from": {"nodeId": "make", "port": "gone"}, "to": {"nodeId": "ref", "port": "nope"}}
	  ]
	}`
	out, err := compiler.Compile([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	var wf wfv1.Workflow
	if err := yaml.Unmarshal(out, &wf); err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, tm := range wf.Spec.Templates {
		if tm.DAG == nil {
			continue
		}
		for _, task := range tm.DAG.Tasks {
			for _, a := range task.Arguments.Artifacts {
				got[task.Name] = append(got[task.Name], a.Name+"="+a.From)
			}
			for _, p := range task.Arguments.Parameters {
				if p.Name == "repo" || p.Name == "url" || p.Name == "nope" {
					got[task.Name] = append(got[task.Name], p.Name+"="+p.Value.String())
				}
			}
		}
	}
	want := map[string][]string{
		"param": {"repo={{tasks.make.outputs.parameters.url}}"},
		"both":  {"repo={{tasks.make.outputs.artifacts.tree}}", "repo={{tasks.make.outputs.parameters.url}}"},
		"held":  {"url=kept"},
		"ref":   {"repo={{tasks.make.outputs.artifacts.tree}}", "url={{tasks.make.outputs.parameters.url}}"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("arguments = %v, want %v", got, want)
	}
}
