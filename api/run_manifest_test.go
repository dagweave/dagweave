package api

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/corpus"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/store"
)

// specEntrypoint reads spec.entrypoint off a compiled manifest, so the corpus
// check can tell a manifest that pointed nowhere from one whose walk found nothing.
func specEntrypoint(t *testing.T, manifest []byte) string {
	t.Helper()
	var doc struct {
		Spec struct {
			Entrypoint string `json:"entrypoint"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatalf("parse compiled manifest: %v\n%s", err, manifest)
	}
	return doc.Spec.Entrypoint
}

// dagManifest is the shape dagweave's own compiler emits: a DAG whose task
// carries the image, and a reusable leaf template whose container.image is only
// a placeholder. Reading container.image here would report the placeholder.
func dagManifest(image, cpu string) string {
	return `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: pipeline-
spec:
  entrypoint: main
  serviceAccountName: argo-runner
  templates:
  - name: main
    dag:
      tasks:
      - name: run
        template: run-container-4df2
        arguments:
          parameters:
          - name: image
            value: ` + image + `
  - name: run-container-4df2
    inputs:
      parameters:
      - name: image
    container:
      image: '{{inputs.parameters.image}}'
      resources:
        requests:
          cpu: ` + cpu + `
`
}

// TestManifestDiffSeesANewImageTag: the workflow is otherwise identical and only the
// tag moved.
func TestManifestDiffSeesANewImageTag(t *testing.T) {
	// A retag is not an edit, so both sides share an IR hash and nothing is left uncompared.
	prev := store.Run{ID: "a", IRHash: "abc123", Manifest: dagManifest("busybox:1.36", "250m")}
	next := store.Run{ID: "b", IRHash: "abc123", Manifest: dagManifest("busybox:1.37", "250m")}

	d := diffRuns(prev, next)
	c, ok := changeFor(d, "image", "run")
	if !ok || c.From != "busybox:1.36" || c.To != "busybox:1.37" {
		t.Fatalf("image change = %+v (ok=%v), changes=%+v", c, ok, d.Changes)
	}
	if len(d.Unknown) != 0 {
		t.Fatalf("unknown = %v, want nothing uncomparable", d.Unknown)
	}
	if !containsReason(d.Compared, "container images") {
		t.Fatalf("compared = %v, want container images named", d.Compared)
	}
}

// TestManifestDiffQuietWhenNothingMoved: the placeholder must resolve to the same tag
// on both sides, not to itself.
func TestManifestDiffQuietWhenNothingMoved(t *testing.T) {
	m := dagManifest("busybox:1.36", "250m")
	d := diffRuns(store.Run{ID: "a", Manifest: m}, store.Run{ID: "b", Manifest: m})
	if len(d.Changes) != 0 {
		t.Fatalf("identical manifests reported changes: %+v", d.Changes)
	}
}

// TestManifestDiffFallsBackToDeclaredResources covers the gap the connector
// leaves: with no pod to read, the manifest still knows what we asked for.
func TestManifestDiffFallsBackToDeclaredResources(t *testing.T) {
	prev := store.Run{ID: "a", Manifest: dagManifest("busybox:1.36", "250m")}
	next := store.Run{ID: "b", Manifest: dagManifest("busybox:1.36", "500m")}

	d := diffRuns(prev, next)
	c, ok := changeFor(d, "requests", "run cpu")
	if !ok || c.From != "250m" || c.To != "500m" {
		t.Fatalf("declared cpu change = %+v (ok=%v), changes=%+v", c, ok, d.Changes)
	}
}

// TestManifestDiffPrefersWhatTheConnectorSaw keeps the observed resources
// authoritative, so a pod that got different resources than requested is not
// hidden by the manifest.
func TestManifestDiffPrefersWhatTheConnectorSaw(t *testing.T) {
	prev := store.Run{ID: "a", Manifest: dagManifest("busybox:1.36", "250m"),
		Nodes: nodesJSON(map[string]string{"run": "100m"})}
	next := store.Run{ID: "b", Manifest: dagManifest("busybox:1.36", "500m"),
		Nodes: nodesJSON(map[string]string{"run": "200m"})}

	d := diffRuns(prev, next)
	c, ok := changeFor(d, "requests", "run cpu")
	if !ok || c.From != "100m" || c.To != "200m" {
		t.Fatalf("want the observed 100m->200m, got %+v (ok=%v)", c, ok)
	}
}

// TestManifestDiffPodSpec covers the workflow-level fields, reported once, not once
// per step.
func TestManifestDiffPodSpec(t *testing.T) {
	prev := store.Run{ID: "a", Manifest: dagManifest("busybox:1.36", "250m")}
	next := store.Run{ID: "b", Manifest: strings.Replace(
		dagManifest("busybox:1.36", "250m"), "argo-runner", "argo-restricted", 1)}

	c, ok := changeFor(diffRuns(prev, next), "podspec", "service account")
	if !ok || c.From != "argo-runner" || c.To != "argo-restricted" {
		t.Fatalf("service account change = %+v (ok=%v)", c, ok)
	}
}

// TestManifestDiffDegradesForRunsWithoutOne: existing rows have no manifest and must
// be reported as uncomparable, never as unchanged.
func TestManifestDiffDegradesForRunsWithoutOne(t *testing.T) {
	withManifest := store.Run{ID: "b", Manifest: dagManifest("busybox:1.37", "250m")}
	legacy := store.Run{ID: "a"}

	d := diffRuns(legacy, withManifest)
	if len(d.Changes) != 0 {
		t.Fatalf("a run with no manifest invented changes: %+v", d.Changes)
	}
	if !containsReason(d.Unknown, "container images") {
		t.Fatalf("unknown = %v, want the images named as uncomparable", d.Unknown)
	}
	if containsReason(d.Compared, "container images") {
		t.Fatalf("compared = %v, must not claim images were compared", d.Compared)
	}
	if !containsReason(d.Unknown, "the earlier run") {
		t.Fatalf("unknown = %v, want the earlier run named as the side that has none", d.Unknown)
	}
}

// TestManifestDiffNamesTemplateRefSteps covers the catalog path, where the step body
// lives on the cluster and was never in our bytes.
func TestManifestDiffNamesTemplateRefSteps(t *testing.T) {
	m := `apiVersion: argoproj.io/v1alpha1
kind: Workflow
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: shared
        templateRef:
          name: build
          template: main
`
	d := diffRuns(store.Run{ID: "a", Manifest: m}, store.Run{ID: "b", Manifest: m})
	if !containsReason(d.Unknown, "WorkflowTemplate held on the cluster") {
		t.Fatalf("unknown = %v, want the templateRef step named", d.Unknown)
	}
	if !containsReason(d.Unknown, "shared") {
		t.Fatalf("unknown = %v, want the step name", d.Unknown)
	}
}

// TestParseManifestAcrossCorpus checks the projection on real Argo manifests, not
// just the two shapes the unit tests hand-write. It puts every upstream example
// through the same forceWorkflowKind-then-compile a dispatch does. Two shapes have
// no steps to find and are allowed not to project: one that is only a
// workflowTemplateRef, whose steps live on the cluster, and one that names no
// entrypoint. Anything else failing is a bug. The bound is on images left as a
// placeholder, because one of those compares equal on every run and would hide a
// retag.
func TestParseManifestAcrossCorpus(t *testing.T) {
	entries, err := fs.ReadDir(corpus.FS, ".")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var compiled, parsed, withImage, placeholders int
	for _, e := range entries {
		raw, err := fs.ReadFile(corpus.FS, e.Name())
		if err != nil {
			continue
		}
		w, err := decompiler.Decompile(raw)
		if err != nil {
			continue
		}
		irJSON, err := json.Marshal(w)
		if err != nil {
			continue
		}
		runIR, err := forceWorkflowKind(irJSON)
		if err != nil {
			continue
		}
		out, err := compiler.Compile(runIR)
		if err != nil {
			continue
		}
		compiled++
		spec, ok := parseManifest(string(out))
		if !ok {
			if !strings.Contains(string(out), "workflowTemplateRef") && specEntrypoint(t, out) != "" {
				t.Errorf("%s: compiled manifest did not project", e.Name())
			}
			continue
		}
		parsed++
		for _, s := range spec.Steps {
			if strings.Contains(s.Image, "{{") {
				placeholders++
				t.Logf("%s: unresolved image %q", e.Name(), s.Image)
			}
			if s.Image != "" && !strings.Contains(s.Image, "{{") {
				withImage++
			}
		}
	}
	if compiled == 0 {
		t.Fatal("no corpus example compiled; the check proved nothing")
	}
	if withImage == 0 {
		t.Fatal("no manifest yielded a resolved image; the projection resolves nothing")
	}
	if placeholders*20 > withImage {
		t.Errorf("%d steps kept an unresolved image against %d resolved", placeholders, withImage)
	}
	t.Logf("compiled=%d projected=%d resolvedImages=%d unresolved=%d",
		compiled, parsed, withImage, placeholders)
}
