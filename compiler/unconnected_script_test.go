package compiler

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/registry"
	"sigs.k8s.io/yaml"
)

// The kind is Workflow because `dagweave run` refuses a WorkflowTemplate file.
func TestUnconnectedScriptDeclaresNoArtifacts(t *testing.T) {
	got, err := Compile(json.RawMessage(`{"workflowId":"one","name":"one","kind":"Workflow","nodes":[{"id":"one","typeId":"run-script","config":{"language":"sh","source":"echo hi","noFiles":true}}],"edges":[]}`))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var wf wfv1.Workflow
	if err := yaml.Unmarshal(got, &wf); err != nil {
		t.Fatal(err)
	}
	scripts := 0
	for _, tmpl := range wf.Spec.Templates {
		if tmpl.Script == nil {
			continue
		}
		scripts++
		if len(tmpl.Inputs.Artifacts)+len(tmpl.Outputs.Artifacts) != 0 {
			t.Errorf("template %s declares artifacts", tmpl.Name)
		}
	}
	if scripts != 1 {
		t.Errorf("script templates = %d, want 1", scripts)
	}

	const golden = "testdata/unconnected-script.golden.yaml"
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("output does not match golden.\n--- got ---\n%s", got)
	}
}

// A script new from the editor, wired between a checkout and a push, still hands files on.
func TestNewScriptInGitChainStillPassesRepo(t *testing.T) {
	raw, err := os.ReadFile("testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	const language = `"language": "bash",`
	if !bytes.Contains(raw, []byte(language)) {
		t.Fatal("hello-world.ir.json no longer has the bash script step")
	}
	got, err := Compile(bytes.Replace(raw, []byte(language), []byte(language+` "noFiles": true,`), 1))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(got, &wft); err != nil {
		t.Fatal(err)
	}
	scripts := 0
	passed := map[string]bool{}
	for _, tmpl := range wft.Spec.Templates {
		if tmpl.Script != nil {
			scripts++
			for side, arts := range map[string]wfv1.Artifacts{"in": tmpl.Inputs.Artifacts, "out": tmpl.Outputs.Artifacts} {
				if a := arts.GetArtifactByName("repo"); a == nil || a.Path != "/work" {
					t.Errorf("script %s artifacts = %+v, want repo at /work", side, arts)
				}
			}
		}
		if tmpl.DAG == nil {
			continue
		}
		for _, task := range tmpl.DAG.Tasks {
			if a := task.Arguments.Artifacts.GetArtifactByName("repo"); a != nil {
				passed[a.From] = true
			}
		}
	}
	if scripts != 1 {
		t.Errorf("script templates = %d, want 1", scripts)
	}
	for _, from := range []string{"{{tasks.checkout.outputs.artifacts.repo}}", "{{tasks.edit.outputs.artifacts.repo}}"} {
		if !passed[from] {
			t.Errorf("no task takes repo from %s; passed: %v", from, passed)
		}
	}
}

// A container step does the same, and reads back from its template as one that passes no files.
func TestUnconnectedContainerDeclaresNoArtifacts(t *testing.T) {
	got, err := Compile(json.RawMessage(`{"workflowId":"one","name":"one","kind":"Workflow","nodes":[{"id":"one","typeId":"run-container","config":{"image":"alpine:3.20","noFiles":true}}],"edges":[]}`))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var wf wfv1.Workflow
	if err := yaml.Unmarshal(got, &wf); err != nil {
		t.Fatal(err)
	}
	var args wfv1.Arguments
	for _, tmpl := range wf.Spec.Templates {
		if tmpl.DAG != nil {
			args = tmpl.DAG.Tasks[0].Arguments
		}
	}
	bp, err := registry.Resolve("run-container", "")
	if err != nil {
		t.Fatal(err)
	}
	containers := 0
	for _, tmpl := range wf.Spec.Templates {
		if tmpl.Container == nil {
			continue
		}
		containers++
		if len(tmpl.Inputs.Artifacts)+len(tmpl.Outputs.Artifacts) != 0 {
			t.Errorf("template %s declares artifacts", tmpl.Name)
		}
		config, err := bp.ConfigFromArguments(tmpl, args)
		if err != nil || !bytes.Contains(config, []byte(`"noFiles":true`)) {
			t.Errorf("config read back = %s, err %v, want noFiles", config, err)
		}
	}
	if containers != 1 {
		t.Errorf("container templates = %d, want 1", containers)
	}
}
