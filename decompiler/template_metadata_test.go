// An Argo template can carry its own metadata block, which Argo puts on the pods
// that template runs. It is not spec.podMetadata and not the manifest's own
// labels. Three routes carry a template through a round-trip and only one of them
// keeps it: a raw passthrough node holds the whole template verbatim, and
// so does a subflow shell, but the entrypoint wrapper is rebuilt from scratch on
// compile and a typed leaf is rebuilt from its blueprint. Both of those dropped it.
// The fixtures are inline because no upstream corpus example has a template
// metadata block, so the coverage harness cannot see this at all.

package decompiler

import (
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"sigs.k8s.io/yaml"
)

const entrypointMetadataSrc = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: tmpl-meta
spec:
  entrypoint: main
  templates:
    - name: main
      metadata:
        labels:
          lane: entry
        annotations:
          owner: platform
      dag:
        tasks:
          - name: hello
            template: whalesay
    - name: whalesay
      container:
        image: docker/whalesay:latest
        command: [cowsay]
        args: ["hi"]
`

func TestEntrypointTemplateMetadataSurvivesRoundTrip(t *testing.T) {
	wf, err := Decompile([]byte(entrypointMetadataSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.EntrypointMetadata) == 0 {
		t.Fatal("import dropped the entrypoint template's metadata block")
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	main := templateNamed(&w, "main")
	if main == nil {
		t.Fatalf("compiled output has no template named main:\n%s", out)
	}
	if got := main.Metadata.Labels["lane"]; got != "entry" {
		t.Errorf("entrypoint template label lane = %q, want %q:\n%s", got, "entry", out)
	}
	if got := main.Metadata.Annotations["owner"]; got != "platform" {
		t.Errorf("entrypoint template annotation owner = %q, want %q:\n%s", got, "platform", out)
	}
	// The workflow object's own metadata is a different block and must not pick it up.
	if w.Labels["lane"] != "" {
		t.Errorf("template metadata leaked onto the manifest's own labels:\n%s", out)
	}
}

// A leaf named the way dagweave emits them is typed by the name-match tier, which rebuilds it from the blueprint instead of keeping the source body.
const leafMetadataSrc = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: leaf-meta
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: hello
            template: container-4ef65ea0364a
    - name: container-4ef65ea0364a
      metadata:
        labels:
          app: keep
        annotations:
          note: keep-me
      container:
        image: docker/whalesay:latest
        command: [cowsay]
        args: ["hi"]
`

func TestTypedLeafTemplateMetadataSurvivesRoundTrip(t *testing.T) {
	wf, err := Decompile([]byte(leafMetadataSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	adv := wf.Nodes[0].Advanced
	if adv == nil || adv.PodMetadata == nil {
		t.Fatalf("import dropped the leaf template's metadata block: advanced = %+v", adv)
	}
	if got := adv.PodMetadata.Labels["app"]; got != "keep" {
		t.Errorf("node podMetadata label app = %q, want %q", got, "keep")
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	var found *wfv1.Template
	for i := range w.Spec.Templates {
		if w.Spec.Templates[i].Container != nil {
			found = &w.Spec.Templates[i]
		}
	}
	if found == nil {
		t.Fatalf("compiled output has no container template:\n%s", out)
	}
	if got := found.Metadata.Labels["app"]; got != "keep" {
		t.Errorf("leaf template label app = %q, want %q:\n%s", got, "keep", out)
	}
	if got := found.Metadata.Annotations["note"]; got != "keep-me" {
		t.Errorf("leaf template annotation note = %q, want %q:\n%s", got, "keep-me", out)
	}
}
