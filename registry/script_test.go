package registry_test

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/dagweave/dagweave/registry"
)

// TestScriptFaithfulRoundTrip is the make-or-break test: a representative foreign
// script (image + interpreter command + a multiline source + env + workingDir +
// resource requests/limits) reconstructs byte-for-byte through
// Template(ConfigFromArguments(tmpl)), ignoring the name. This is exactly what
// makes a plain script import as a typed `script` node rather than raw.
func TestScriptFaithfulRoundTrip(t *testing.T) {
	bp, err := registry.Get("script")
	if err != nil {
		t.Fatal(err)
	}

	src := wfv1.Template{
		Name: "gen-random-int",
		Script: &wfv1.ScriptTemplate{
			Container: apiv1.Container{
				Image:      "python:alpine3.6",
				Command:    []string{"python"},
				WorkingDir: "/work",
				Env: []apiv1.EnvVar{
					{Name: "FOO", Value: "bar"},
					{Name: "BAZ", Value: "qux"},
				},
				Resources: apiv1.ResourceRequirements{
					Requests: apiv1.ResourceList{
						apiv1.ResourceCPU:    resource.MustParse("100m"),
						apiv1.ResourceMemory: resource.MustParse("128Mi"),
					},
					Limits: apiv1.ResourceList{
						apiv1.ResourceCPU:    resource.MustParse("250m"),
						apiv1.ResourceMemory: resource.MustParse("256Mi"),
					},
				},
			},
			Source: "import random\ni = random.randint(1, 100)\nprint(i)\n",
		},
	}

	config, err := bp.ConfigFromArguments(src, wfv1.Arguments{})
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}
	if _, err := bp.ConfigArguments(config); err != nil {
		t.Fatalf("ConfigArguments: %v", err)
	}
	got := bp.Template(config)

	if !templatesEqualIgnoringName(t, got, src) {
		gb, _ := json.MarshalIndent(got, "", "  ")
		sb, _ := json.MarshalIndent(src, "", "  ")
		t.Errorf("template did not round-trip faithfully:\n--- got ---\n%s\n--- want ---\n%s", gb, sb)
	}
	if got.Name == src.Name {
		t.Errorf("expected a content-hashed name distinct from the source, got %q", got.Name)
	}

	// The editable projection surfaces the source body, the most important field.
	var cfg struct {
		Image   string   `json:"image"`
		Command []string `json:"command"`
		Source  string   `json:"source"`
	}
	if err := json.Unmarshal(config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Source != src.Script.Source {
		t.Errorf("config source = %q, want %q", cfg.Source, src.Script.Source)
	}
	if cfg.Image != "python:alpine3.6" {
		t.Errorf("config image = %q, want %q", cfg.Image, "python:alpine3.6")
	}
	if len(cfg.Command) != 1 || cfg.Command[0] != "python" {
		t.Errorf("config command = %v, want [python]", cfg.Command)
	}
}

// TestScriptValueFromEnvStaysVerbatim: a script whose env sources a value from a
// Secret can't be projected into the editable form, but the verbatim body still
// reproduces it faithfully, so the leaf types rather than staying raw.
func TestScriptValueFromEnvStaysVerbatim(t *testing.T) {
	bp, err := registry.Get("script")
	if err != nil {
		t.Fatal(err)
	}
	src := wfv1.Template{
		Name: "secret-env",
		Script: &wfv1.ScriptTemplate{
			Container: apiv1.Container{
				Image:   "bash:5.2",
				Command: []string{"bash"},
				Env: []apiv1.EnvVar{{
					Name: "TOKEN",
					ValueFrom: &apiv1.EnvVarSource{
						SecretKeyRef: &apiv1.SecretKeySelector{
							LocalObjectReference: apiv1.LocalObjectReference{Name: "creds"},
							Key:                  "token",
						},
					},
				}},
			},
			Source: "echo \"$TOKEN\"\n",
		},
	}
	config, err := bp.ConfigFromArguments(src, wfv1.Arguments{})
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}
	if !templatesEqualIgnoringName(t, bp.Template(config), src) {
		t.Errorf("valueFrom env did not round-trip faithfully")
	}
}
