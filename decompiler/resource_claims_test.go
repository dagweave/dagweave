// resourceClaims is carried by ir.Settings and ir.NodeAdvanced, the same footing as
// podResources and with the same hazard: a copy left on the extras rescue would be
// merged back over an edit, so removing a device on the canvas would look like it
// did nothing.

package decompiler

import (
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
)

// The leaf is named the way dagweave names its own, so it takes the name match:
// the one import path with no faithfulness gate, where a key the IR does not
// carry is not written back.
const resourceClaimsSrc = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: resource-claims-handover
spec:
  entrypoint: main
  resourceClaims:
  - name: accelerator
    resourceClaimTemplateName: example-device-claim-template
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: container-gpu
  - name: container-gpu
    resourceClaims:
    - name: accelerator
      resourceClaimName: shared-accelerator
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`

// An authored graph, with no imported manifest behind it to fall back on.
const resourceClaimsIR = `{
  "workflowId": "w-rc",
  "name": "rc",
  "settings": {
    "resourceClaims": [
      { "name": "accelerator", "resourceClaimTemplateName": "example-device-claim-template" }
    ]
  },
  "nodes": [
    {
      "id": "run",
      "typeId": "run-container",
      "config": { "image": "busybox:1.36" },
      "advanced": {
        "resourceClaims": [
          { "name": "big-accelerator", "resourceClaimName": "shared-accelerator" }
        ]
      },
      "position": { "x": 0, "y": 0 }
    }
  ],
  "edges": []
}`

func TestImportedResourceClaimsLeaveTheRescue(t *testing.T) {
	wf, err := Decompile([]byte(resourceClaimsSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	if wf.Settings == nil || len(wf.Settings.ResourceClaims) != 1 {
		t.Fatalf("spec.resourceClaims did not reach settings: %+v", wf.Settings)
	}
	want := ir.ResourceClaim{Name: "accelerator", ResourceClaimTemplateName: "example-device-claim-template"}
	if got := wf.Settings.ResourceClaims[0]; got != want {
		t.Errorf("settings resource claim = %+v, want %+v", got, want)
	}
	if len(wf.Nodes) != 1 || wf.Nodes[0].Advanced == nil {
		t.Fatalf("template.resourceClaims did not reach the node's advanced block: %+v", wf.Nodes)
	}
	wantNode := ir.ResourceClaim{Name: "accelerator", ResourceClaimName: "shared-accelerator"}
	if got := wf.Nodes[0].Advanced.ResourceClaims; len(got) != 1 || got[0] != wantNode {
		t.Errorf("node resource claims = %+v, want %+v", got, wantNode)
	}
	if s := string(wf.SpecExtras); strings.Contains(s, "resourceClaims") {
		t.Errorf("specExtras still carries resourceClaims, so it is held twice: %s", s)
	}
	if s := string(wf.TemplateExtras["container-gpu"]); strings.Contains(s, "resourceClaims") {
		t.Errorf("templateExtras still carries resourceClaims, so it is held twice: %s", s)
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	for _, w := range []string{
		"resourceClaimTemplateName: example-device-claim-template",
		"resourceClaimName: shared-accelerator",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("round-trip lost %q, so the pod starts without its device:\n%s", w, got)
		}
	}
	// The workflow's list and the step's, and no third copy of either.
	if n := strings.Count(got, "resourceClaims:"); n != 2 {
		t.Errorf("want resourceClaims at spec and on the leaf, got %d occurrence(s):\n%s", n, got)
	}
}

// Detaching a device on the canvas has to detach it in the YAML. A copy left on
// the rescue would be merged back over the edit, which is how a double-write shows up.
func TestEditedResourceClaimsAreNotResurrected(t *testing.T) {
	wf, err := Decompile([]byte(resourceClaimsSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	wf.Settings.ResourceClaims = nil
	wf.Nodes[0].Advanced.ResourceClaims[0].ResourceClaimName = "other-accelerator"

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	if strings.Contains(got, "example-device-claim-template") {
		t.Errorf("the removed workflow-level claim came back, so a rescued copy is still merged:\n%s", got)
	}
	if strings.Contains(got, "resourceClaimName: shared-accelerator") {
		t.Errorf("the replaced claim reference came back alongside the new one:\n%s", got)
	}
	if !strings.Contains(got, "resourceClaimName: other-accelerator") {
		t.Errorf("the edited claim reference never reached the YAML:\n%s", got)
	}
}

// The editing loop that matters: a device attached on the canvas has to survive
// being written out and read back, or the next save silently drops it.
func TestAuthoredResourceClaimsSurviveReimport(t *testing.T) {
	out, err := compiler.Compile([]byte(resourceClaimsIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	if wf.Settings == nil || len(wf.Settings.ResourceClaims) != 1 {
		t.Fatalf("spec.resourceClaims did not survive the round trip: %+v", wf.Settings)
	}
	want := ir.ResourceClaim{Name: "accelerator", ResourceClaimTemplateName: "example-device-claim-template"}
	if got := wf.Settings.ResourceClaims[0]; got != want {
		t.Errorf("settings resource claim = %+v, want %+v", got, want)
	}

	var run *ir.Node
	for i := range wf.Nodes {
		if wf.Nodes[i].TypeID == "run-container" {
			run = &wf.Nodes[i]
		}
	}
	if run == nil {
		t.Fatal("the authored node did not come back as a typed node")
	}
	if run.Advanced == nil || len(run.Advanced.ResourceClaims) != 1 {
		t.Fatalf("template.resourceClaims did not reach the node's advanced block: %+v", run.Advanced)
	}
	wantNode := ir.ResourceClaim{Name: "big-accelerator", ResourceClaimName: "shared-accelerator"}
	if got := run.Advanced.ResourceClaims[0]; got != wantNode {
		t.Errorf("node resource claim = %+v, want %+v", got, wantNode)
	}
}

// A pod claim reserves a device and container.resources.claims is what hands it
// over, so the container's list has to round-trip too. If it were not modelled,
// a dagweave-named leaf carrying one would be rebuilt without it: the device stays
// reserved and the container stops seeing it.
const containerClaimsSrc = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: container-claims-handover
spec:
  entrypoint: main
  resourceClaims:
  - name: accelerator
    resourceClaimTemplateName: example-device-claim-template
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: container-gpu
  - name: container-gpu
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
      resources:
        claims:
        - name: accelerator
`

// An authored graph: nothing imported behind it, so Advanced owns the claim.
const containerClaimsIR = `{
  "workflowId": "w-cc",
  "name": "cc",
  "settings": {
    "resourceClaims": [
      { "name": "accelerator", "resourceClaimTemplateName": "example-device-claim-template" }
    ]
  },
  "nodes": [
    {
      "id": "run",
      "typeId": "run-container",
      "config": { "image": "busybox:1.36" },
      "advanced": { "containerClaims": ["accelerator"] },
      "position": { "x": 0, "y": 0 }
    }
  ],
  "edges": []
}`

func TestAuthoredContainerClaimsSurviveReimport(t *testing.T) {
	out, err := compiler.Compile([]byte(containerClaimsIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	var run *ir.Node
	for i := range wf.Nodes {
		if wf.Nodes[i].TypeID == "run-container" {
			run = &wf.Nodes[i]
		}
	}
	if run == nil || run.Advanced == nil {
		t.Fatalf("the authored node did not come back as a typed node: %+v", wf.Nodes)
	}
	if got := run.Advanced.ContainerClaims; len(got) != 1 || got[0] != "accelerator" {
		t.Fatalf("container claims = %+v, want [accelerator]; the next save reserves the device and drops it", got)
	}

	// Detaching it on the canvas has to detach it in the YAML.
	run.Advanced.ContainerClaims = nil
	again, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if got := string(again); strings.Contains(got, "claims:") {
		t.Errorf("the detached claim came back, so a second copy is still merged:\n%s", got)
	}
}

// A blueprint whose config holds the container verbatim already carries the
// claim, so Advanced must not carry it too, two copies and an edit to one of
// them silently loses.
func TestImportedContainerClaimsAreNotHeldTwice(t *testing.T) {
	wf, err := Decompile([]byte(containerClaimsSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("want one node, got %+v", wf.Nodes)
	}
	if adv := wf.Nodes[0].Advanced; adv != nil && len(adv.ContainerClaims) > 0 {
		t.Errorf("the verbatim container and Advanced both carry the claim: %+v", adv.ContainerClaims)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "claims:") {
		t.Errorf("round-trip dropped the container's claim, so the device is reserved and unused:\n%s", got)
	}
	if n := strings.Count(got, "- name: accelerator"); n != 2 {
		t.Errorf("want the pod claim and the container's reference to it, got %d:\n%s", n, got)
	}
}

// ir.ResourceClaim keeps the two references as plain strings, so an entry that
// writes one as the empty string is only PART modelled: the compiler would emit
// the name alone and the empty key would be gone. extras.go has to put the whole
// list back on the rescue when that happens, at both levels.
func TestUnrepresentableResourceClaimsSurvive(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: blank-claim-reference
spec:
  entrypoint: main
  resourceClaims:
  - name: accelerator
    resourceClaimName: ""
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: container-gpu
  - name: container-gpu
    resourceClaims:
    - name: accelerator
      resourceClaimTemplateName: ""
    container:
      image: busybox
      command: [echo]
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if !strings.Contains(string(wf.SpecExtras), "resourceClaims") {
		t.Errorf("specExtras dropped resourceClaims, so the half ir.ResourceClaim cannot hold has nowhere to ride: %s", wf.SpecExtras)
	}
	if !strings.Contains(string(wf.TemplateExtras["container-gpu"]), "resourceClaims") {
		t.Errorf("templateExtras dropped resourceClaims on the leaf: %s", wf.TemplateExtras["container-gpu"])
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	for _, w := range []string{`resourceClaimName: ""`, `resourceClaimTemplateName: ""`} {
		if !strings.Contains(string(out), w) {
			t.Errorf("round-trip lost %q:\n%s", w, out)
		}
	}
}
