// A template key the vendored wfv1 types cannot hold is rescued by the extras
// mechanism (decompiler/extras.go) and merged back by name (compiler/extras.go).
// Merging by name is where it comes apart: a typed leaf is re-emitted under a
// content-hash name that the extras do not feed into, so two source templates
// with the same body and different extras collapse onto one emitted template, and
// a leaf absorbed into a subflow is renamed inside a scope the merge never sees.
// No upstream corpus example carries an unmodellable template key on a leaf that
// types, so the coverage harness cannot reach any of this. Fixtures are inline.

package decompiler

import (
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

func roundTrip(t *testing.T, src string) string {
	t.Helper()
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return string(out)
}

// A raw node's body is a re-marshal of the same lossy struct, so only extras carry this.
func TestUnknownTemplateKeySurvivesRawPassthrough(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: extras-raw
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: hold
            template: gate
    - name: gate
      totallyUnknownKey: kept
      suspend:
        duration: "20"
`)
	if !strings.Contains(out, "totallyUnknownKey: kept") {
		t.Errorf("round-trip lost the raw template's unknown key:\n%s", out)
	}
}

// Identical bodies dedup onto one template, so one node's key must not stand in for the other's.
func TestUnknownTemplateKeysSurviveDedupedLeaves(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: extras-dedup
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: a
            template: work-one
          - name: b
            template: work-two
    - name: work-one
      totallyUnknownKey: first
      container:
        image: busybox
        command: [echo]
    - name: work-two
      totallyUnknownKey: second
      container:
        image: busybox
        command: [echo]
`)
	for _, want := range []string{"totallyUnknownKey: first", "totallyUnknownKey: second"} {
		if !strings.Contains(out, want) {
			t.Errorf("round-trip lost %q:\n%s", want, out)
		}
	}
}

// Only one of the two identical leaves carried the key, so the other must not gain it.
func TestUnknownTemplateKeyDoesNotSpreadAcrossDedupedLeaves(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: extras-spread
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: a
            template: work-one
          - name: b
            template: work-two
    - name: work-one
      totallyUnknownKey: first
      container:
        image: busybox
        command: [echo]
    - name: work-two
      container:
        image: busybox
        command: [echo]
`)
	if got := templateForTask(t, out, "b")["totallyUnknownKey"]; got != nil {
		t.Errorf("task b picked up %v from the template it was deduped onto:\n%s", got, out)
	}
	if got := templateForTask(t, out, "a")["totallyUnknownKey"]; got != "first" {
		t.Errorf("task a lost its unknown key, got %v:\n%s", got, out)
	}
}

// templateForTask returns the emitted template body the named entrypoint task references.
func templateForTask(t *testing.T, manifest, task string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(manifest), &doc); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	spec, _ := doc["spec"].(map[string]any)
	templates, _ := spec["templates"].([]any)
	var want string
	for _, tv := range templates {
		tmpl, _ := tv.(map[string]any)
		dag, _ := tmpl["dag"].(map[string]any)
		tasks, _ := dag["tasks"].([]any)
		for _, kv := range tasks {
			k, _ := kv.(map[string]any)
			if k["name"] == task {
				want, _ = k["template"].(string)
			}
		}
	}
	for _, tv := range templates {
		tmpl, _ := tv.(map[string]any)
		if tmpl["name"] == want {
			return tmpl
		}
	}
	t.Fatalf("no template named %q for task %q in:\n%s", want, task, manifest)
	return nil
}

// A leaf absorbed into a subflow is renamed in a nested scope the merge has to be told about.
func TestUnknownTemplateKeySurvivesInsideSubflow(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: extras-subflow
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: outer
            template: nested
    - name: nested
      dag:
        tasks:
          - name: inner
            template: work
    - name: work
      totallyUnknownKey: kept
      container:
        image: busybox
        command: [echo]
`)
	if !strings.Contains(out, "totallyUnknownKey: kept") {
		t.Errorf("round-trip lost the nested leaf's unknown key:\n%s", out)
	}
}
