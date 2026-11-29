// template.pendingTimeout caps how long a pod may sit Pending before Argo gives up,
// a different budget from timeout. The pinned Argo types decode it, so the IR models
// it on a node's Advanced block and the extras rescue must not keep a second copy.
// The symptom of a double-write is not a duplicate YAML key, since the merge folds
// both copies into one map. It is quieter: a value the canvas cleared comes back.
//
// `large` keeps a sidecar, which no Advanced block claims here, so it stays a raw
// passthrough and its pendingTimeout rides the verbatim body instead.

package decompiler

import (
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
)

// Two tasks point at `work`, so the claim has to reach both of them.
const pendingTimeoutSrc = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: pending-timeout-handover
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: work
      - name: b
        template: both
      - name: c
        template: large
      - name: d
        template: work
  - name: work
    pendingTimeout: 30s
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
  - name: both
    pendingTimeout: 5m
    podResources:
      requests:
        memory: 100Mi
    container:
      image: busybox
      command: [echo]
      args: ["two"]
  - name: large
    pendingTimeout: 10m
    container:
      image: busybox
      command: [echo]
      args: ["big"]
    sidecars:
    - name: helper
      image: busybox
      command: [sleep, "10"]
`

// advancedOf returns the advanced block of the first node imported from a source
// template, failing rather than panicking so one gap does not take the package down.
func advancedOf(t *testing.T, wf *ir.Workflow, source string) *ir.NodeAdvanced {
	t.Helper()
	for i := range wf.Nodes {
		if wf.Nodes[i].SourceTemplate == source {
			if wf.Nodes[i].Advanced == nil {
				t.Fatalf("the %q node has no advanced block", source)
			}
			return wf.Nodes[i].Advanced
		}
	}
	t.Fatalf("no node imported from the %q template", source)
	return nil
}

func TestImportedPendingTimeoutReachesTheAdvancedBlock(t *testing.T) {
	wf, err := Decompile([]byte(pendingTimeoutSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}

	if got := advancedOf(t, wf, "work").PendingTimeout; got != "30s" {
		t.Errorf("template.pendingTimeout did not reach the advanced block, got %q", got)
	}
	if s := string(wf.TemplateExtras["work"]); strings.Contains(s, "pendingTimeout") {
		t.Errorf("templateExtras still carries pendingTimeout, so it is held twice: %s", s)
	}

	// Modelling one key must not disturb the other; `both` carries the pair.
	both := advancedOf(t, wf, "both")
	if both.PendingTimeout != "5m" || both.PodResources == nil {
		t.Errorf("the two keys did not both land: %+v", both)
	}
	if s := string(wf.TemplateExtras["both"]); s != "" {
		t.Errorf("both keys are modelled, so nothing should be rescued: %s", s)
	}
}

// Clearing the box on the canvas has to clear the key in the YAML. A copy left on
// the rescue would be merged back over the edit, which is how a double-write shows.
func TestEditedPendingTimeoutIsNotResurrected(t *testing.T) {
	wf, err := Decompile([]byte(pendingTimeoutSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	// Both tasks on `work` are cleared; leaving one set would rightly keep the key.
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		if n.SourceTemplate != "work" && n.SourceTemplate != "both" {
			continue
		}
		if n.Advanced == nil {
			t.Fatalf("the %q node has no advanced block", n.SourceTemplate)
		}
		n.Advanced.PendingTimeout = ""
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := string(out)
	for _, gone := range []string{"pendingTimeout: 30s", "pendingTimeout: 5m"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q came back after being cleared, so a second copy is still merged:\n%s", gone, got)
		}
	}
	if !strings.Contains(got, "pendingTimeout: 10m") {
		t.Errorf("the raw template's pendingTimeout went missing:\n%s", got)
	}
	if !strings.Contains(got, "memory: 100Mi") {
		t.Errorf("clearing pendingTimeout took the podResources claim with it:\n%s", got)
	}
}

// The shared-template rule, both halves. Several tasks on one source template must
// agree on the value going in, and collapse back to a single emitted template going
// out. Editing one of them is what makes them diverge, and then they must not share.
func TestSharedTemplatePendingTimeoutReachesEveryNode(t *testing.T) {
	wf, err := Decompile([]byte(pendingTimeoutSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	seen := 0
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		if n.SourceTemplate != "work" {
			continue
		}
		seen++
		if n.Advanced == nil || n.Advanced.PendingTimeout != "30s" {
			t.Errorf("node %q missed the value its sibling got: %+v", n.ID, n.Advanced)
		}
	}
	if seen != 2 {
		t.Fatalf("want two tasks on the `work` template, got %d", seen)
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if n := strings.Count(string(out), "pendingTimeout: 30s"); n != 1 {
		t.Errorf("two tasks that still agree must share one template, got %d copies:\n%s", n, out)
	}

	// Now they disagree, so the dedup must stop sharing the body.
	for i := range wf.Nodes {
		if n := &wf.Nodes[i]; n.ID == "d" {
			n.Advanced.PendingTimeout = "9m"
		}
	}
	out, err = compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	for _, want := range []string{"pendingTimeout: 30s", "pendingTimeout: 9m"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the shared template body swallowed %q:\n%s", want, out)
		}
	}
}

// A leaf carrying something no Advanced block claims stays a read-only passthrough,
// and its pendingTimeout travels on the verbatim body rather than being modelled.
func TestRawTemplatePendingTimeoutRoundTrips(t *testing.T) {
	wf, err := Decompile([]byte(pendingTimeoutSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	for i := range wf.Nodes {
		if n := &wf.Nodes[i]; n.SourceTemplate == "large" {
			t.Fatalf("`large` keeps a sidecar, so it should not have been typed: %+v", n)
		}
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if !strings.Contains(string(out), "pendingTimeout: 10m") {
		t.Errorf("the raw template lost its pendingTimeout:\n%s", out)
	}
}

// Argo wants a duration string. A bare number is coerced to one by the typed decode,
// before any of this runs, so it must still come back rather than going missing.
func TestNumericPendingTimeoutRoundTrips(t *testing.T) {
	src := strings.Replace(pendingTimeoutSrc, "pendingTimeout: 30s", "pendingTimeout: 30", 1)
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if got := advancedOf(t, wf, "work").PendingTimeout; got != "30" {
		t.Errorf("a numeric pendingTimeout came through as %q", got)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if !strings.Contains(string(out), `pendingTimeout: "30"`) {
		t.Errorf("the numeric pendingTimeout went missing:\n%s", out)
	}
}
