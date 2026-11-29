// The hand-over the podResources work turns on. The pinned Argo types decode the
// key, so the IR models it and the extras rescue must not hold a second copy. The
// symptom of a double-write is not a duplicate YAML key, since the merge folds both
// copies into the same map. It is quieter than that: a value the canvas removed
// comes back, so the edit looks like it did nothing.
//
// A template the IR cannot reproduce field for field stays a raw passthrough, and
// its podResources rides the verbatim body instead. That path is covered too.

package decompiler

import (
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
)

// `work` also carries pendingTimeout, which no IR field holds, so it stays raw.
const podResourcesSrc = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: pod-resources-handover
spec:
  entrypoint: main
  podResources:
    requests:
      cpu: 100m
    limits:
      memory: 512Mi
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: work
  - name: work
    pendingTimeout: 30s
    podResources:
      requests:
        memory: 100Mi
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`

// An authored graph, with no imported manifest behind it to fall back on.
const podResourcesIR = `{
  "workflowId": "w-pr",
  "name": "pr",
  "settings": { "podResources": { "cpuRequest": "100m", "memoryLimit": "512Mi" } },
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

func TestImportedPodResourcesLeaveTheRescue(t *testing.T) {
	wf, err := Decompile([]byte(podResourcesSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	if wf.Settings == nil || wf.Settings.PodResources == nil {
		t.Fatal("spec.podResources did not reach settings")
	}
	if got := *wf.Settings.PodResources; got != (ir.Resources{CPURequest: "100m", MemoryLimit: "512Mi"}) {
		t.Errorf("settings pod resources = %+v", got)
	}
	if s := string(wf.SpecExtras); strings.Contains(s, "podResources") {
		t.Errorf("specExtras still carries podResources, so it is held twice: %s", s)
	}
	if s := string(wf.TemplateExtras["work"]); strings.Contains(s, "podResources") {
		t.Errorf("templateExtras still carries podResources, so it is held twice: %s", s)
	}

	// Neither of `work`'s two keys may be lost just because the IR models one of them.
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	for _, want := range []string{"cpu: 100m", "memory: 512Mi", "memory: 100Mi", "pendingTimeout: 30s"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("round-trip lost %q:\n%s", want, out)
		}
	}
}

// Clearing a field on the canvas has to clear it in the YAML. A copy left on the
// rescue would be merged back over the edit, which is how a double-write shows up.
func TestEditedPodResourcesAreNotResurrected(t *testing.T) {
	wf, err := Decompile([]byte(podResourcesSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	wf.Settings.PodResources.MemoryLimit = ""

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	if strings.Contains(got, "memory: 512Mi") {
		t.Errorf("the cleared memory limit came back, so a rescued copy is still merged:\n%s", got)
	}
	if !strings.Contains(got, "cpu: 100m") {
		t.Errorf("clearing one quantity dropped the other:\n%s", got)
	}
}

// The editing loop that matters: a budget set on the canvas has to survive being
// written out and read back, or the next save silently drops it.
func TestAuthoredPodResourcesSurviveReimport(t *testing.T) {
	out, err := compiler.Compile([]byte(podResourcesIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	if wf.Settings == nil || wf.Settings.PodResources == nil {
		t.Fatal("spec.podResources did not survive the round trip")
	}
	if got := *wf.Settings.PodResources; got != (ir.Resources{CPURequest: "100m", MemoryLimit: "512Mi"}) {
		t.Errorf("settings pod resources = %+v", got)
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
	if run.Advanced == nil || run.Advanced.PodResources == nil {
		t.Fatal("template.podResources did not reach the node's advanced block")
	}
	if got := *run.Advanced.PodResources; got != (ir.Resources{CPULimit: "2", MemoryRequest: "1Gi"}) {
		t.Errorf("node pod resources = %+v", got)
	}
}

// ir.Resources holds cpu and memory and nothing else, so a GPU or a disk budget
// is only PART modelled. extras.go has to put the whole key back on the rescue
// when that happens: keeping the typed copy would let the diff conclude nothing
// was missing, and the compiler would then re-emit the cpu/memory half alone,
// dropping the accelerator without a word.
func TestRicherThanModelledPodResourcesSurvive(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: gpu-budget
spec:
  entrypoint: main
  podResources:
    requests:
      cpu: 100m
      ephemeral-storage: 2Gi
    limits:
      nvidia.com/gpu: "1"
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
	if !strings.Contains(string(wf.SpecExtras), "podResources") {
		t.Errorf("specExtras dropped podResources, so the half ir.Resources cannot hold has nowhere to ride: %s", wf.SpecExtras)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	for _, want := range []string{"nvidia.com/gpu", "ephemeral-storage: 2Gi", "cpu: 100m"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("round-trip lost %q:\n%s", want, out)
		}
	}
}

// A foreign leaf the IR cannot reproduce exactly stays read-only, so its budget
// travels on the verbatim template body rather than an advanced block.
func TestRawTemplatePodResourcesRoundTrip(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/pod-resources-template-override.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	if n := strings.Count(got, "podResources:"); n != 2 {
		t.Errorf("want podResources at spec and on `large`, got %d occurrence(s):\n%s", n, got)
	}
	for _, want := range []string{"cpu: \"1\"", "memory: 512Mi", "cpu: \"2\"", "memory: 1Gi"} {
		if !strings.Contains(got, want) {
			t.Errorf("round-trip lost %q:\n%s", want, got)
		}
	}
}
