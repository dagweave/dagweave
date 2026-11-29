package fidelity

import (
	"strings"
	"testing"
)

// A leaf with nothing declared maps to a typed node and stays editable.
const plainLeaf = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: plain
spec:
  entrypoint: main
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`

func TestPlainLeafComesInWhole(t *testing.T) {
	rep := Assess([]byte(plainLeaf))
	if rep.Grade != GradeFull {
		t.Fatalf("grade = %q, want %q (lost %v, read-only %v, refusal %q)", rep.Grade, GradeFull, rep.LostPaths, rep.ReadOnlyTemplates, rep.Refusal)
	}
	if rep.Templates != 1 {
		t.Errorf("templates = %d, want 1", rep.Templates)
	}
}

// TestDeclaredInputsCostEditability pins the distinction the whole report exists
// for. Typing this leaf would reproduce the body and drop the arguments filling
// its declared input, so the importer keeps it verbatim instead. Nothing is lost
// and the workflow runs the same; what the author cannot do is edit it.
func TestDeclaredInputsCostEditability(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: parameterised
spec:
  entrypoint: main
  templates:
  - name: main
    inputs:
      parameters:
      - name: greeting
        default: hello
    container:
      image: busybox
      command: [echo]
      args: ["{{inputs.parameters.greeting}}"]
`
	rep := Assess([]byte(src))
	if rep.Grade != GradeReadOnly {
		t.Fatalf("grade = %q, want %q (lost %v, refusal %q)", rep.Grade, GradeReadOnly, rep.LostPaths, rep.Refusal)
	}
	if len(rep.LostPaths) != 0 {
		t.Errorf("read-only is not lossy, but this lost %v.\n"+
			"Round-trip fidelity and editability are separate claims and the report must not merge them.", rep.LostPaths)
	}
	if want := []string{"main"}; len(rep.ReadOnlyTemplates) != 1 || rep.ReadOnlyTemplates[0] != want[0] {
		t.Errorf("readOnlyTemplates = %v, want %v", rep.ReadOnlyTemplates, want)
	}
}

// TestServerFieldsAreNotALoss is the difference between a usable report and one
// that calls every object on every cluster lossy. Four metadata keys and the
// whole of status come off the API server, not off the author, and every object
// read with `kubectl get -o yaml` carries them.
func TestServerFieldsAreNotALoss(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: from-a-cluster
  namespace: argo
  uid: 4c1b2f2e-0f1a-4a1e-9a3d-8f2f6f0f7a11
  resourceVersion: "918273"
  generation: 3
  creationTimestamp: "2026-08-14T09:31:02Z"
spec:
  entrypoint: main
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`
	rep := Assess([]byte(src))
	if rep.Grade != GradeFull {
		t.Fatalf("an object read off a live cluster graded %q, losing %v.\n"+
			"Those keys belong to the API server. Counting them makes every manifest in every namespace lossy, "+
			"which buries the losses that are real.", rep.Grade, rep.LostPaths)
	}
	// The same walk still sees them, so this is the filter working and not the walk going blind.
	if !serverOwned("metadata.uid") || !serverOwned("status.phase") || serverOwned("metadata.finalizers[]") {
		t.Error("serverOwnedPaths no longer covers what it claims to, or has grown to cover a key an author writes")
	}
}

// TestLostFieldOutranksEverything pins the ordering the brief asks for: a key
// that went missing is the worst thing that can happen short of nothing
// importing, so it is what the headline says even when the manifest is also
// read-only and would also be refused.
func TestLostFieldOutranksEverything(t *testing.T) {
	// Two gates call one suspend template with different tags. Both dedup onto the
	// one emitted template and both sets of step arguments go with them, so the
	// template's declared input is left unsupplied and the result is refused.
	// This case is not fixed, so it stays a standing fixture for the ordering.
	// "announce" declares an input with a default and is called with no arguments,
	// so it imports verbatim (read-only) without masking the loss the way a second
	// surviving arguments block would.
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: two-gates-one-template
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: announce
        template: announce
    - - name: first
        template: gate
        arguments:
          parameters:
          - name: tag
            value: alpha
    - - name: second
        template: gate
        arguments:
          parameters:
          - name: tag
            value: beta
  - name: announce
    inputs:
      parameters:
      - name: text
        default: starting
    container:
      image: busybox
      command: [echo]
      args: ["{{inputs.parameters.text}}"]
  - name: gate
    inputs:
      parameters:
      - name: tag
    suspend: {}
`
	rep := Assess([]byte(src))
	if rep.Grade != GradeLossy {
		t.Fatalf("grade = %q, want %q (lost %v, refusal %q)", rep.Grade, GradeLossy, rep.LostPaths, rep.Refusal)
	}
	if len(rep.LostPaths) == 0 {
		t.Fatal("graded lossy with nothing in LostPaths")
	}
	if rep.SourceRefusal != "" {
		t.Fatalf("the source has to be admittable for this to prove anything, but it is refused: %s", rep.SourceRefusal)
	}
	// Both of the grades lossy outranks have to be in play, or the ordering is untested.
	if len(rep.ReadOnlyTemplates) == 0 {
		t.Error("the fixture no longer imports anything read-only, so it cannot show lossy outranking read-only")
	}
	if !strings.Contains(rep.Refusal, "not supplied") {
		t.Errorf("refusal = %q, want the admission message the loss causes.\n"+
			"The report has to carry the consequence, not just the missing path.", rep.Refusal)
	}
}

// TestSourceRefusalIsNotBlamedOnImport keeps the report accurate in the other
// direction. A manifest a cluster already will not admit is not made worse by
// importing it, so it does not get graded as though import broke it.
func TestSourceRefusalIsNotBlamedOnImport(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: already-broken
spec:
  entrypoint: main
  templates:
  - name: main
    inputs:
      parameters:
      - name: nobody-supplies-me
    container:
      image: busybox
      command: [echo]
      args: ["{{inputs.parameters.nobody-supplies-me}}"]
`
	rep := Assess([]byte(src))
	if rep.SourceRefusal == "" {
		t.Fatal("the fixture is supposed to be one Argo refuses on its own; it no longer is")
	}
	if rep.Grade == GradeRefused {
		t.Errorf("grade = %q. Import did not cause this refusal and must not claim it did; "+
			"the manifest is already unadmittable on the cluster it was read from.", rep.Grade)
	}
}

func TestUnparseableManifestFails(t *testing.T) {
	rep := Assess([]byte("this: is: not: a manifest\n"))
	if rep.Grade != GradeFailed {
		t.Fatalf("grade = %q, want %q", rep.Grade, GradeFailed)
	}
	if rep.Error == "" {
		t.Error("graded failed with no reason attached, which tells the user nothing")
	}
}
