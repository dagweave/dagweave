// spec.priority orders workflows when the controller is capped to a fixed number
// of parallel runs. Nothing in the IR modelled it, so an imported workflow came
// back out with no priority at all and moved to the back of the queue.
// A priority of 0 is a value an author can pick, so it has to stay distinct from
// unset, hence a pointer rather than a plain int32.

package decompiler

import (
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"sigs.k8s.io/yaml"
)

func TestSpecPrioritySurvivesRoundTrip(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: prioritised
spec:
  entrypoint: main
  priority: 42
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
      args: ["hello"]
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || wf.Settings.Priority == nil {
		t.Fatalf("import dropped spec.priority: settings = %+v", wf.Settings)
	}
	if *wf.Settings.Priority != 42 {
		t.Errorf("priority = %d, want 42", *wf.Settings.Priority)
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	if w.Spec.Priority == nil {
		t.Fatalf("round-trip dropped spec.priority:\n%s", out)
	}
	if *w.Spec.Priority != 42 {
		t.Errorf("emitted priority = %d, want 42:\n%s", *w.Spec.Priority, out)
	}
}

func TestZeroPriorityIsNotDroppedAsUnset(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: zero-priority
spec:
  entrypoint: main
  priority: 0
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || wf.Settings.Priority == nil || *wf.Settings.Priority != 0 {
		t.Fatalf("import dropped an explicit priority: 0: settings = %+v", wf.Settings)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if !strings.Contains(string(out), "priority: 0") {
		t.Errorf("round-trip dropped an explicit priority: 0 as marshal noise:\n%s", out)
	}
}
