// The manifest's own metadata.labels and metadata.annotations carry the things
// the Argo UI shows about a workflow: its title, its description, whether it is
// archived. The importer decoded them into ObjectMeta and then read nothing but
// the name, namespace and generateName off it, so every label and annotation was
// gone by the time the IR existed. They are settings now, so they come back out
// and can be edited like any other setting.

package decompiler

import (
	"os"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"sigs.k8s.io/yaml"
)

func TestManifestMetadataSurvivesRoundTrip(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/hello-world.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil {
		t.Fatal("import produced no settings at all")
	}
	if got := wf.Settings.Labels["workflows.argoproj.io/archive-strategy"]; got != "false" {
		t.Errorf("imported label archive-strategy = %q, want %q", got, "false")
	}
	if got := wf.Settings.Annotations["workflows.argoproj.io/description"]; got == "" {
		t.Errorf("import dropped the description annotation: annotations = %v", wf.Settings.Annotations)
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	if got := w.Labels["workflows.argoproj.io/archive-strategy"]; got != "false" {
		t.Errorf("round-trip dropped metadata.labels:\n%s", out)
	}
	if w.Annotations["workflows.argoproj.io/description"] == "" {
		t.Errorf("round-trip dropped metadata.annotations:\n%s", out)
	}
	// generateName shares the ObjectMeta with the labels and must survive too.
	if w.GenerateName != "hello-world-" {
		t.Errorf("generateName = %q, want %q", w.GenerateName, "hello-world-")
	}
}

// A CronWorkflow's labels hang off the cron object, not the embedded spec.
func TestCronWorkflowManifestMetadataSurvivesRoundTrip(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: CronWorkflow
metadata:
  name: nightly
  labels:
    team: platform
  annotations:
    workflows.argoproj.io/description: runs every night
spec:
  schedule: "0 2 * * *"
  workflowSpec:
    entrypoint: main
    templates:
    - name: main
      container:
        image: busybox
        command: [echo]
        args: ["night"]
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || wf.Settings.Labels["team"] != "platform" {
		t.Fatalf("import dropped the cron manifest's labels: settings = %+v", wf.Settings)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var c wfv1.CronWorkflow
	if err := yaml.Unmarshal(out, &c); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	if c.Labels["team"] != "platform" {
		t.Errorf("round-trip dropped the cron manifest's labels:\n%s", out)
	}
	if c.Annotations["workflows.argoproj.io/description"] != "runs every night" {
		t.Errorf("round-trip dropped the cron manifest's annotations:\n%s", out)
	}
}

// A canvas-authored workflow can set metadata without importing a manifest.
func TestManifestMetadataIsEditable(t *testing.T) {
	wf := &ir.Workflow{
		WorkflowID: "authored",
		Name:       "authored",
		Nodes:      []ir.Node{},
		Edges:      []ir.Edge{},
		Settings: &ir.Settings{
			Labels:      map[string]string{"owner": "platform"},
			Annotations: map[string]string{"workflows.argoproj.io/title": "Authored"},
		},
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	if w.Labels["owner"] != "platform" {
		t.Errorf("hand-set label not emitted:\n%s", out)
	}
	if w.Annotations["workflows.argoproj.io/title"] != "Authored" {
		t.Errorf("hand-set annotation not emitted:\n%s", out)
	}
}

// Every label comes back, not just the one the round-trip happens to look at.
func TestManifestMetadataKeepsEveryLabelItWasGiven(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: many-labels
  labels:
    a: "1"
    b: "2"
    c: "3"
spec:
  entrypoint: main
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
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	for k, v := range map[string]string{"a": "1", "b": "2", "c": "3"} {
		if w.Labels[k] != v {
			t.Errorf("label %q = %q, want %q:\n%s", k, w.Labels[k], v, out)
		}
	}
}
