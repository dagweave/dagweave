// podResources rides the typed marshal, from ir.Settings at spec level and from a
// node's Advanced block at template level. These cover the authoring direction: a
// workflow built from scratch here, with no rescued keys behind it, still has to
// reach the YAML at both levels.

package compiler

import (
	"strings"
	"testing"
)

// A workflow authored from scratch, with no rescued keys to fall back on.
const podResourcesIR = `{
  "workflowId": "w-pr",
  "name": "pr",
  "settings": {
    "podResources": { "cpuRequest": "100m", "memoryLimit": "512Mi" }
  },
  "nodes": [
    {
      "id": "run",
      "typeId": "run-container",
      "config": { "image": "busybox:1.36" },
      "advanced": { "podResources": { "cpuLimit": "2", "memoryRequest": "1Gi" } },
      "position": { "x": 0, "y": 0 }
    }
  ],
  "edges": []
}`

func TestAuthoredPodResourcesReachYAML(t *testing.T) {
	out, err := Compile([]byte(podResourcesIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	for _, want := range []string{
		"podResources:",
		"cpu: 100m",
		"memory: 512Mi",
		"cpu: \"2\"",
		"memory: 1Gi",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("authored podResources lost %q:\n%s", want, got)
		}
	}
	// Once for the spec, once for the node's template.
	if n := strings.Count(got, "podResources:"); n != 2 {
		t.Errorf("want podResources at spec and template level, got %d occurrence(s):\n%s", n, got)
	}
}

// A quantity typo has to be reported, not swallowed: Compile runs inside HTTP
// handlers with no recover, so ParseQuantity must not reach its panicking form.
func TestAuthoredPodResourcesRejectBadQuantity(t *testing.T) {
	bad := strings.Replace(podResourcesIR, `"memoryLimit": "512Mi"`, `"memoryLimit": "512MB"`, 1)
	if _, err := Compile([]byte(bad)); err == nil {
		t.Fatal("want an error for a malformed pod resource quantity, got none")
	}
}

// Two instances of one node type with different pod budgets are different pods, so
// the dedup that shares a template body by name must not collapse them.
func TestPodResourcesVaryTemplateName(t *testing.T) {
	const ir = `{
	  "workflowId": "w-pr2",
	  "name": "pr2",
	  "nodes": [
	    {
	      "id": "small",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": { "podResources": { "memoryLimit": "256Mi" } },
	      "position": { "x": 0, "y": 0 }
	    },
	    {
	      "id": "large",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": { "podResources": { "memoryLimit": "4Gi" } },
	      "position": { "x": 0, "y": 180 }
	    }
	  ],
	  "edges": []
	}`
	out, err := Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	for _, want := range []string{"memory: 256Mi", "memory: 4Gi"} {
		if !strings.Contains(got, want) {
			t.Errorf("shared template body swallowed %q:\n%s", want, got)
		}
	}
}
