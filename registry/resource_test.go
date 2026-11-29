package registry_test

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"

	"github.com/dagweave/dagweave/registry"
)

// TestResourceFaithfulRoundTrip is the make-or-break test: a representative
// foreign resource (action:create + a manifest + successCondition +
// failureCondition + setOwnerReference) reconstructs byte-for-byte through
// Template(ConfigFromArguments(tmpl)), ignoring the name. This is exactly what
// makes a plain resource import as a typed `resource` node rather than raw.
func TestResourceFaithfulRoundTrip(t *testing.T) {
	bp, err := registry.Get("resource")
	if err != nil {
		t.Fatal(err)
	}

	src := wfv1.Template{
		Name: "rand-num",
		Resource: &wfv1.ResourceTemplate{
			Action:            "create",
			Manifest:          "apiVersion: batch/v1\nkind: Job\nmetadata:\n  generateName: rand-num-\n",
			SuccessCondition:  "status.succeeded > 2",
			FailureCondition:  "status.failed > 1",
			SetOwnerReference: true,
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

	// The editable projection surfaces action and manifest.
	var cfg struct {
		Action   string `json:"action"`
		Manifest string `json:"manifest"`
	}
	if err := json.Unmarshal(config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Action != "create" {
		t.Errorf("config action = %q, want %q", cfg.Action, "create")
	}
	if cfg.Manifest != src.Resource.Manifest {
		t.Errorf("config manifest = %q, want %q", cfg.Manifest, src.Resource.Manifest)
	}
}

// TestResourceFlagsStayVerbatim: a resource carrying flags (a []string that can't
// be projected into the editable form) still reproduces faithfully off the
// verbatim body, so the leaf types rather than staying raw.
func TestResourceFlagsStayVerbatim(t *testing.T) {
	bp, err := registry.Get("resource")
	if err != nil {
		t.Fatal(err)
	}
	src := wfv1.Template{
		Name: "create-route",
		Resource: &wfv1.ResourceTemplate{
			Action:   "create",
			Manifest: "apiVersion: route.openshift.io/v1\nkind: Route\n",
			Flags:    []string{"--validate=false"},
		},
	}
	config, err := bp.ConfigFromArguments(src, wfv1.Arguments{})
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}
	if !templatesEqualIgnoringName(t, bp.Template(config), src) {
		t.Errorf("flags did not round-trip faithfully")
	}
}
