// A round-trip may drop a template, but it must never emit a manifest that still
// points at one it no longer contains: Argo rejects the whole document at submit
// time, so a dangling reference is worse than the loss that produced it. Pinned
// from inline YAML because no upstream example combines the shapes involved.
//
// The shape that first motivated the file, a ref workflow whose onExit names a
// local template, is one Argo refuses whole (compiler.checkTemplateRefAlone), so
// there is no manifest left to check and import is pinned against the IR instead.

package decompiler

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// roundTripYAML decompiles and recompiles an inline manifest.
func roundTripYAML(t *testing.T, src string) []byte {
	t.Helper()
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return out
}

// assertNoDanglingTemplates fails when the manifest names a local template it does not define.
func assertNoDanglingTemplates(t *testing.T, out []byte) {
	t.Helper()
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}
	defined := map[string]bool{}
	for i := range w.Spec.Templates {
		defined[w.Spec.Templates[i].Name] = true
	}

	referenced := map[string]bool{}
	add := func(name string) {
		if name != "" {
			referenced[name] = true
		}
	}
	var walk func(tmpl *wfv1.Template)
	walk = func(tmpl *wfv1.Template) {
		if tmpl.DAG != nil {
			for i := range tmpl.DAG.Tasks {
				task := &tmpl.DAG.Tasks[i]
				if task.TemplateRef == nil {
					add(task.Template)
				}
				add(task.OnExit)
				for _, h := range task.Hooks {
					if h.TemplateRef == nil {
						add(h.Template)
					}
				}
				if task.Inline != nil {
					walk(task.Inline)
				}
			}
		}
		for _, group := range tmpl.Steps {
			for i := range group.Steps {
				step := &group.Steps[i]
				if step.TemplateRef == nil {
					add(step.Template)
				}
				add(step.OnExit)
				for _, h := range step.Hooks {
					if h.TemplateRef == nil {
						add(h.Template)
					}
				}
				if step.Inline != nil {
					walk(step.Inline)
				}
			}
		}
	}
	for i := range w.Spec.Templates {
		walk(&w.Spec.Templates[i])
	}
	add(w.Spec.OnExit)
	for _, h := range w.Spec.Hooks {
		if h.TemplateRef == nil {
			add(h.Template)
		}
	}
	// Behind a ref the entrypoint names a template of the referenced spec, not a local one.
	if w.Spec.WorkflowTemplateRef == nil {
		add(w.Spec.Entrypoint)
	}

	var dangling []string
	for name := range referenced {
		if !defined[name] {
			dangling = append(dangling, name)
		}
	}
	sort.Strings(dangling)
	if len(dangling) > 0 {
		t.Errorf("manifest references templates it does not define: %v\n%s", dangling, out)
	}
}

// Import keeps every local template a workflowTemplateRef workflow arrived with,
// including the one spec.onExit names. Nothing may be dropped on the way in: the
// compile refuses this pair and tells the author to clear the reference, and that
// advice is no good if clearing it uncovers a workflow we already gutted.
func TestWorkflowTemplateRefKeepsLocalTemplates(t *testing.T) {
	wf, err := Decompile([]byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: ref-with-exit-
spec:
  entrypoint: print-message
  onExit: cleanup
  workflowTemplateRef:
    name: workflow-template-submittable
  templates:
  - name: cleanup
    container:
      image: alpine:latest
      command: [echo, "bye"]
  - name: notify
    container:
      image: alpine:latest
      command: [echo, "notified"]
`))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || wf.Settings.WorkflowTemplateRef == nil || wf.Settings.WorkflowTemplateRef.Name != "workflow-template-submittable" {
		t.Fatalf("settings.workflowTemplateRef = %+v, want it preserved", wf.Settings)
	}
	if wf.Settings.OnExit != "cleanup" {
		t.Errorf("settings.onExit = %q, want cleanup", wf.Settings.OnExit)
	}
	if wf.Entrypoint != "print-message" {
		t.Errorf("entrypoint = %q, want print-message", wf.Entrypoint)
	}
	// notify is referenced by nothing local, and is still the caller's to keep.
	got := map[string]bool{}
	for _, raw := range wf.RawTemplates {
		var tmpl struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &tmpl); err != nil {
			t.Fatalf("parse carried template: %v", err)
		}
		got[tmpl.Name] = true
	}
	if !got["cleanup"] || !got["notify"] {
		t.Errorf("carried templates = %v, want both cleanup and notify", got)
	}
	if !strings.Contains(string(wf.RawTemplates[0]), "bye") {
		t.Errorf("the cleanup template lost its body: %s", wf.RawTemplates[0])
	}

	// And the pair itself is refused, naming both ways out of it.
	_, err = compiler.Compile(mustJSON(t, wf))
	if err == nil {
		t.Fatal("compiling a ref alongside local templates should be refused")
	}
	for _, want := range []string{"workflow-template-submittable", "cleanup", "notify", "Advanced"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
}

// A source that names no entrypoint must not gain one either. The template here
// is a library the author never pointed an entrypoint at, so a defaulted "main"
// names nothing the document defines. Five documents in the vendored corpus have
// this shape, and none of them was visible until the corpus harness learned to
// read past the first document of a file.
func TestTemplateLibraryGainsNoEntrypoint(t *testing.T) {
	out := roundTripYAML(t, `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: workflow-template-random-fail-template
spec:
  templates:
  - name: random-fail-template
    container:
      image: python:alpine3.6
      command: [python, -c]
      args: ["import sys; sys.exit(1)"]
`)
	assertNoDanglingTemplates(t, out)
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}
	if w.Spec.Entrypoint != "" {
		t.Errorf("spec.entrypoint = %q, want empty: the source named none and no template is called %q:\n%s",
			w.Spec.Entrypoint, w.Spec.Entrypoint, out)
	}
	// The entrypoint goes, the template it never named stays.
	if len(w.Spec.Templates) != 1 || w.Spec.Templates[0].Name != "random-fail-template" {
		t.Errorf("templates = %+v, want just random-fail-template:\n%s", w.Spec.Templates, out)
	}
}

// A workflow that is nothing but the reference must not make the compiler invent
// an entrypoint: the template it starts at belongs to the referenced spec, and a
// defaulted "main" would name nothing this document defines.
func TestWorkflowTemplateRefGainsNoEntrypoint(t *testing.T) {
	out := roundTripYAML(t, `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: ref-no-entrypoint-
spec:
  workflowTemplateRef:
    name: workflow-template-submittable
`)
	assertNoDanglingTemplates(t, out)
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}
	if w.Spec.Entrypoint != "" {
		t.Errorf("spec.entrypoint = %q, want empty:\n%s", w.Spec.Entrypoint, out)
	}
}
