package registry_test

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/dagweave/dagweave/registry"
)

// templatesEqualIgnoringName mirrors the decompiler's faithfulness gate: marshal
// both templates with the Name blanked and byte-compare. This is the exact test
// the decompiler applies to decide whether a foreign leaf types faithfully.
func templatesEqualIgnoringName(t *testing.T, a, b wfv1.Template) bool {
	t.Helper()
	a.Name = ""
	b.Name = ""
	ab, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(ab) == string(bb)
}

// TestContainerFaithfulRoundTrip is the make-or-break test: a representative
// foreign container (image + exec-array command + args + env + workingDir +
// resource requests/limits) reconstructs byte-for-byte through
// Template(ConfigFromArguments(tmpl)), ignoring the name. This is exactly what
// makes a plain container import as a typed `container` node rather than raw.
func TestContainerFaithfulRoundTrip(t *testing.T) {
	bp, err := registry.Get("container")
	if err != nil {
		t.Fatal(err)
	}

	src := wfv1.Template{
		Name: "hello",
		Container: &apiv1.Container{
			Image:      "busybox:1.36",
			Command:    []string{"sh", "-c"},
			Args:       []string{"echo hello world"},
			WorkingDir: "/data",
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
}

// TestContainerValueFromEnvStaysVerbatim: a container whose env sources a value
// from a Secret can't be projected into the editable form, but the verbatim body
// still reproduces it faithfully, so the leaf types rather than staying raw.
func TestContainerValueFromEnvStaysVerbatim(t *testing.T) {
	bp, err := registry.Get("container")
	if err != nil {
		t.Fatal(err)
	}
	src := wfv1.Template{
		Name: "secret-env",
		Container: &apiv1.Container{
			Image: "busybox:1.36",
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
	}
	config, err := bp.ConfigFromArguments(src, wfv1.Arguments{})
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}
	if !templatesEqualIgnoringName(t, bp.Template(config), src) {
		t.Errorf("valueFrom env did not round-trip faithfully")
	}
}
