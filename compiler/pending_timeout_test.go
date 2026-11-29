// pendingTimeout rides the typed marshal from a node's Advanced block. These cover
// the authoring direction: a node built from scratch here, with no rescued keys
// behind it, still has to reach the YAML.

package compiler

import (
	"strings"
	"testing"
)

// A workflow authored from scratch, with no rescued keys to fall back on.
const pendingTimeoutIR = `{
  "workflowId": "w-pt",
  "name": "pt",
  "nodes": [
    {
      "id": "run",
      "typeId": "run-container",
      "config": { "image": "busybox:1.36" },
      "advanced": { "pendingTimeout": "30s" },
      "position": { "x": 0, "y": 0 }
    }
  ],
  "edges": []
}`

func TestAuthoredPendingTimeoutReachesYAML(t *testing.T) {
	out, err := Compile([]byte(pendingTimeoutIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if got := string(out); !strings.Contains(got, "pendingTimeout: 30s") {
		t.Errorf("authored pendingTimeout never reached the YAML:\n%s", got)
	}
}

// Two instances of one node type with different pending budgets are different
// templates, so the dedup that shares a body by name must not collapse them.
func TestPendingTimeoutVariesTemplateName(t *testing.T) {
	const ir = `{
	  "workflowId": "w-pt2",
	  "name": "pt2",
	  "nodes": [
	    {
	      "id": "quick",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": { "pendingTimeout": "30s" },
	      "position": { "x": 0, "y": 0 }
	    },
	    {
	      "id": "patient",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": { "pendingTimeout": "10m" },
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
	for _, want := range []string{"pendingTimeout: 30s", "pendingTimeout: 10m"} {
		if !strings.Contains(got, want) {
			t.Errorf("shared template body swallowed %q:\n%s", want, got)
		}
	}
}
