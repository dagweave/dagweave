// memoize caches a template's outputs against a key held in a ConfigMap, so a
// re-run that hits the cache skips the work entirely. Nothing in the IR carried
// it: a memoized template could only arrive as a raw passthrough node, and a
// dagweave node could not declare one at all. These tests pin the authoring
// direction, a typed node with a memoize block compiles to the Argo shape and
// comes back with the same block on import.

package decompiler

import (
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"sigs.k8s.io/yaml"
)

const memoizedNodeIR = `{
  "workflowId": "w-memo",
  "name": "memoized",
  "nodes": [
    {
      "id": "run",
      "typeId": "run-container",
      "config": { "image": "busybox:1.36" },
      "advanced": {
        "memoizeKey": "{{inputs.parameters.env}}",
        "memoizeMaxAge": "10s",
        "memoizeCacheConfigMap": "cache-config"
      },
      "position": { "x": 0, "y": 0 }
    }
  ],
  "edges": []
}`

func TestMemoizeRoundTrip(t *testing.T) {
	out, err := compiler.Compile([]byte(memoizedNodeIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	var found *wfv1.Memoize
	for i := range w.Spec.Templates {
		if m := w.Spec.Templates[i].Memoize; m != nil {
			found = m
		}
	}
	if found == nil {
		t.Fatalf("no template carries a memoize block:\n%s", out)
	}
	if found.Key != "{{inputs.parameters.env}}" {
		t.Errorf("memoize key = %q, want the authored one", found.Key)
	}
	if found.MaxAge != "10s" {
		t.Errorf("memoize maxAge = %q, want 10s", found.MaxAge)
	}
	if found.Cache == nil || found.Cache.ConfigMap == nil || found.Cache.ConfigMap.Name != "cache-config" {
		t.Errorf("memoize cache = %+v, want the cache-config ConfigMap:\n%s", found.Cache, out)
	}

	wf, err := Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 || wf.Nodes[0].Advanced == nil {
		t.Fatalf("nodes = %+v, want 1 with Advanced", wf.Nodes)
	}
	a := wf.Nodes[0].Advanced
	if a.MemoizeKey != "{{inputs.parameters.env}}" || a.MemoizeMaxAge != "10s" ||
		a.MemoizeCacheConfigMap != "cache-config" {
		t.Errorf("memoize not recovered on import: %+v", a)
	}
}

func TestMemoizeWithoutACacheIsNotEmitted(t *testing.T) {
	const src = `{
	  "workflowId": "w-memo-partial",
	  "name": "memo-partial",
	  "nodes": [
	    {
	      "id": "run",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": { "memoizeKey": "k" },
	      "position": { "x": 0, "y": 0 }
	    }
	  ],
	  "edges": []
	}`
	out, err := compiler.Compile([]byte(src))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	for i := range w.Spec.Templates {
		if w.Spec.Templates[i].Memoize != nil {
			t.Fatalf("emitted a memoize with no cache, which Argo rejects:\n%s", out)
		}
	}
}
