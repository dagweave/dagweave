package registry_test

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"

	"github.com/dagweave/dagweave/registry"
)

// TestContainerSetPlainFaithfulRoundTrip is the make-or-break test: a
// representative foreign containerSet (two containers with a dependency, plus
// volumeMounts the opinionated container-set node drops) reconstructs
// byte-for-byte through Template(ConfigFromArguments(tmpl)), ignoring the name.
// This is exactly what makes a plain containerSet import as a typed
// `container-set-plain` node rather than raw.
func TestContainerSetPlainFaithfulRoundTrip(t *testing.T) {
	bp, err := registry.Get("container-set-plain")
	if err != nil {
		t.Fatal(err)
	}

	src := wfv1.Template{
		Name: "build",
		ContainerSet: &wfv1.ContainerSetTemplate{
			VolumeMounts: []apiv1.VolumeMount{
				{Name: "out", MountPath: "/out"},
			},
			Containers: []wfv1.ContainerNode{
				{
					Container: apiv1.Container{
						Name:    "setup",
						Image:   "argoproj/argosay:v2",
						Command: []string{"sh", "-c"},
						Args:    []string{"mkdir -p /out/assets"},
					},
				},
				{
					Container: apiv1.Container{
						Name:  "main",
						Image: "argoproj/argosay:v2",
						Args:  []string{"cowsay hello"},
					},
					Dependencies: []string{"setup"},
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

	// The editable projection surfaces each container's image, in order.
	var cfg struct {
		Images []string `json:"images"`
	}
	if err := json.Unmarshal(config, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Images) != 2 || cfg.Images[0] != "argoproj/argosay:v2" || cfg.Images[1] != "argoproj/argosay:v2" {
		t.Errorf("config images = %v, want the two source images", cfg.Images)
	}
}

// TestContainerSetPlainImageEditTakesEffect: editing a projected image overlays
// onto the verbatim body while the rest of the container (command, args,
// dependencies, volumeMounts) is preserved.
func TestContainerSetPlainImageEditTakesEffect(t *testing.T) {
	bp, err := registry.Get("container-set-plain")
	if err != nil {
		t.Fatal(err)
	}
	src := wfv1.Template{
		Name: "cs",
		ContainerSet: &wfv1.ContainerSetTemplate{
			Containers: []wfv1.ContainerNode{
				{Container: apiv1.Container{Name: "a", Image: "old:1"}},
			},
		},
	}
	config, err := bp.ConfigFromArguments(src, wfv1.Arguments{})
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}
	// Edit the image in the projection.
	var c map[string]json.RawMessage
	if err := json.Unmarshal(config, &c); err != nil {
		t.Fatal(err)
	}
	c["images"] = json.RawMessage(`["new:2"]`)
	edited, _ := json.Marshal(c)

	got := bp.Template(edited)
	if got.ContainerSet.Containers[0].Image != "new:2" {
		t.Errorf("image edit did not take effect, got %q", got.ContainerSet.Containers[0].Image)
	}
	if got.ContainerSet.Containers[0].Name != "a" {
		t.Errorf("verbatim container name lost on edit, got %q", got.ContainerSet.Containers[0].Name)
	}
}
