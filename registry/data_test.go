package registry_test

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"

	"github.com/dagweave/dagweave/registry"
)

// TestDataFaithfulRoundTrip is the make-or-break test: a representative foreign
// data template (an artifactPaths S3 source + a transformation expression)
// reconstructs byte-for-byte through Template(ConfigFromArguments(tmpl)), ignoring
// the name. This is exactly what makes a plain data template import as a typed
// `data` node rather than raw.
func TestDataFaithfulRoundTrip(t *testing.T) {
	bp, err := registry.Get("data")
	if err != nil {
		t.Fatal(err)
	}

	src := wfv1.Template{
		Name: "list-log-files",
		Data: &wfv1.Data{
			Source: wfv1.DataSource{
				ArtifactPaths: &wfv1.ArtifactPaths{
					Artifact: wfv1.Artifact{
						Name: "test-bucket",
						ArtifactLocation: wfv1.ArtifactLocation{
							S3: &wfv1.S3Artifact{S3Bucket: wfv1.S3Bucket{Bucket: "my-bucket"}},
						},
					},
				},
			},
			Transformation: wfv1.Transformation{
				{Expression: `filter(data, {# endsWith "main.log"})`},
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

	// The editable projection surfaces the transformation expressions.
	var cfg struct {
		Transformation []string `json:"transformation"`
	}
	if err := json.Unmarshal(config, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Transformation) != 1 || cfg.Transformation[0] != `filter(data, {# endsWith "main.log"})` {
		t.Errorf("config transformation = %v, want the source expression", cfg.Transformation)
	}
}

// TestDataMultiStepTransformStaysVerbatim: a data template chaining several
// transformation steps still reproduces faithfully off the verbatim body, so the
// leaf types rather than staying raw.
func TestDataMultiStepTransformStaysVerbatim(t *testing.T) {
	bp, err := registry.Get("data")
	if err != nil {
		t.Fatal(err)
	}
	src := wfv1.Template{
		Name: "multi",
		Data: &wfv1.Data{
			Source: wfv1.DataSource{
				ArtifactPaths: &wfv1.ArtifactPaths{
					Artifact: wfv1.Artifact{
						Name: "bucket",
						ArtifactLocation: wfv1.ArtifactLocation{
							S3: &wfv1.S3Artifact{S3Bucket: wfv1.S3Bucket{Bucket: "b"}},
						},
					},
				},
			},
			Transformation: wfv1.Transformation{
				{Expression: `filter(data, {# endsWith ".log"})`},
				{Expression: `map(data, {# + ".processed"})`},
			},
		},
	}
	config, err := bp.ConfigFromArguments(src, wfv1.Arguments{})
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}
	if !templatesEqualIgnoringName(t, bp.Template(config), src) {
		t.Errorf("multi-step transformation did not round-trip faithfully")
	}
}
