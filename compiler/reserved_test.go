package compiler

import (
	"strings"
	"testing"
)

// An author can write a dagweave.com/ key in any of the places Argo turns into
// labels or annotations. None of them may survive the compile, or an admission
// policy trusting dagweave.com/triggered-by would trust whoever wrote the canvas.
func TestCompileStripsReservedMetadata(t *testing.T) {
	ir := []byte(`{
	  "workflowId": "w-res",
	  "name": "res",
	  "kind": "Workflow",
	  "nodes": [
	    {"id": "run", "typeId": "run-container", "config": {"image": "busybox:1.36"}, "position": {"x": 0, "y": 0}}
	  ],
	  "edges": [],
	  "settings": {
	    "labels": {"dagweave.com/team": "someone-else", "acme.example.com/env": "pr-1"},
	    "annotations": {"dagweave.com/triggered-by": "user:boss@example.com"},
	    "podMetadata": {"annotations": {"dagweave.com/run-id": "forged"}},
	    "workflowMetadata": {"labels": {"dagweave.com/trigger-type": "cron"}, "labelsFrom": {"dagweave.com/team": "workflow.name"}}
	  }
	}`)
	out, err := Compile(ir)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	if strings.Contains(got, ReservedMetadataPrefix) {
		t.Fatalf("a reserved key survived the compile:\n%s", got)
	}
	if !strings.Contains(got, "acme.example.com/env: pr-1") {
		t.Fatalf("the author's own label was dropped too:\n%s", got)
	}
	// Emptied by the strip, so gone rather than left as a bare key. The manifest's own
	// annotations keep the step types the compiler writes, and nothing else.
	if strings.Count(got, "annotations:") != 1 || !strings.Contains(got, "dagweave/step-types:") {
		t.Errorf("annotations hold more than the step types:\n%s", got)
	}
	for _, bare := range []string{"podMetadata", "workflowMetadata"} {
		if strings.Contains(got, bare+":") {
			t.Errorf("%s left behind empty:\n%s", bare, got)
		}
	}
}

func TestStripReservedMetadataLeavesCleanBytesAlone(t *testing.T) {
	in := []byte("kind: WorkflowTemplate\nmetadata:\n  labels:\n    app: x\n")
	out, err := StripReservedMetadata(in)
	if err != nil || string(out) != string(in) {
		t.Fatalf("got %q, %v; want the input back", out, err)
	}
	forged := []byte("kind: WorkflowTemplate\nspec:\n  workflowMetadata:\n    annotations:\n      dagweave.com/triggered-by: x\n")
	out, err = StripReservedMetadata(forged)
	if err != nil || strings.Contains(string(out), ReservedMetadataPrefix) {
		t.Fatalf("got %q, %v; want the reserved key gone", out, err)
	}
}
