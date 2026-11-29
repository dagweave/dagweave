// Three keys on modelledSpecKeys that the IR only partly models. Being on the
// allowlist takes a key off the verbatim rescue, so whatever the compiler does
// not write back is dropped without a word: artifactGC kept its strategy and
// lost the service account it runs the deletion pod under, a lifecycle hook kept
// its template and lost the arguments handed to it, and a global parameter kept
// its value and lost the enum constraining it. None of the 221 corpus manifests
// writes any of those, which is why a clean corpus never saw it; all three come
// from argo-workflows' own test suites.

package decompiler

import (
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// roundTripSrc decompiles inline manifest source and compiles the IR back to a spec.
func roundTripSrc(t *testing.T, src string) wfv1.WorkflowSpec {
	t.Helper()
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}
	return w.Spec
}

// The GC pod's service account, and the rest of what artifactGC says past strategy.
func TestArtifactGCKeepsMoreThanStrategy(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: artifact-gc
spec:
  entrypoint: main
  artifactGC:
    strategy: OnWorkflowDeletion
    serviceAccountName: gc-sa
    forceFinalizerRemoval: true
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
`
	spec := roundTripSrc(t, src)
	gc := spec.ArtifactGC
	if gc == nil {
		t.Fatal("round-trip dropped spec.artifactGC entirely")
	}
	if gc.Strategy != "OnWorkflowDeletion" {
		t.Errorf("artifactGC.strategy = %q, want OnWorkflowDeletion", gc.Strategy)
	}
	if gc.ServiceAccountName != "gc-sa" {
		t.Errorf("artifactGC.serviceAccountName = %q, want gc-sa: the deletion pod runs as the wrong identity", gc.ServiceAccountName)
	}
	if !gc.ForceFinalizerRemoval {
		t.Error("artifactGC lost forceFinalizerRemoval: true, so a failed GC now blocks deletion forever")
	}
}

// A hook's arguments: without them the hook template's inputs go unsupplied.
func TestHookKeepsItsArguments(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: hook-args
spec:
  entrypoint: main
  hooks:
    exit:
      template: notify
      arguments:
        parameters:
        - name: msg
          value: done
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
  - name: notify
    inputs:
      parameters:
      - name: msg
    container:
      image: busybox
      command: [echo, "{{inputs.parameters.msg}}"]
`
	spec := roundTripSrc(t, src)
	h, ok := spec.Hooks["exit"]
	if !ok {
		t.Fatalf("round-trip dropped spec.hooks.exit: %+v", spec.Hooks)
	}
	if h.Template != "notify" {
		t.Errorf("hooks.exit.template = %q, want notify", h.Template)
	}
	if len(h.Arguments.Parameters) != 1 || h.Arguments.Parameters[0].Name != "msg" {
		t.Fatalf("hooks.exit.arguments = %+v, want the msg parameter: nothing supplies the hook template's input without it", h.Arguments)
	}
	if v := h.Arguments.Parameters[0].Value; v == nil || v.String() != "done" {
		t.Errorf("hooks.exit.arguments.parameters[0].value = %v, want done", v)
	}
}

// A global parameter's enum, default and globalName, none of which ir.Param holds.
func TestGlobalParameterKeepsEnumAndDefault(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: enum-param
spec:
  entrypoint: main
  arguments:
    parameters:
    - name: choice
      value: a
      default: a
      globalName: exported
      enum:
      - a
      - b
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
`
	spec := roundTripSrc(t, src)
	if len(spec.Arguments.Parameters) != 1 {
		t.Fatalf("spec.arguments.parameters = %d, want 1", len(spec.Arguments.Parameters))
	}
	p := spec.Arguments.Parameters[0]
	if len(p.Enum) != 2 {
		t.Errorf("parameter enum = %v, want two choices: the UI has nothing to offer and the CRD stops constraining the value", p.Enum)
	}
	if p.Default == nil || p.Default.String() != "a" {
		t.Errorf("parameter default = %v, want a", p.Default)
	}
	if p.GlobalName != "exported" {
		t.Errorf("parameter globalName = %q, want exported", p.GlobalName)
	}
}

// The paired rule: a workflow whose keys the IR fully models rescues nothing, so
// the guards above narrow the trust only where the IR really does fall short.
func TestFullyModelledSpecStillRescuesNothing(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: plain
spec:
  entrypoint: main
  artifactGC:
    strategy: OnWorkflowCompletion
  hooks:
    exit:
      template: notify
  arguments:
    parameters:
    - name: msg
      value: hello
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
  - name: notify
    container:
      image: busybox
      command: [echo]
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.SpecExtras) > 0 {
		t.Errorf("specExtras = %s, want none: these keys are modelled, so the typed emit owns them", wf.SpecExtras)
	}
}
