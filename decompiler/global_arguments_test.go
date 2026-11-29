// spec.arguments carries more than a list of literal parameters. A workflow-level
// artifact argument is what a template's declared input artifact binds to, and a
// global parameter can take its value from a ConfigMap key instead of a literal.
// The IR modelled neither, so both were decoded and then thrown away: the
// artifacts vanished entirely and the ConfigMap-sourced parameter came back with
// its name and no value at all.

package decompiler

import (
	"os"
	"path/filepath"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// readCorpus reads one vendored upstream example by file name.
func readCorpus(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "corpus", "upstream", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return data
}

// roundTripSpec decompiles a corpus example and compiles the IR back to a spec.
func roundTripSpec(t *testing.T, name string) wfv1.WorkflowSpec {
	t.Helper()
	data := readCorpus(t, name)
	wf, err := Decompile(data)
	if err != nil {
		t.Fatalf("%s: decompile: %v", name, err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("%s: compile: %v", name, err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("%s: parse compiled output: %v\n%s", name, err, out)
	}
	return w.Spec
}

// An http-sourced artifact argument the entrypoint's declared input binds to.
func TestHTTPArtifactArgumentSurvivesRoundTrip(t *testing.T) {
	spec := roundTripSpec(t, "arguments-artifacts.yaml")
	arts := spec.Arguments.Artifacts
	if len(arts) != 1 {
		t.Fatalf("spec.arguments.artifacts = %d, want 1", len(arts))
	}
	if arts[0].Name != "kubectl" {
		t.Errorf("artifact name = %q, want kubectl", arts[0].Name)
	}
	if arts[0].HTTP == nil {
		t.Fatalf("artifact lost its http source: %+v", arts[0])
	}
	const want = "https://storage.googleapis.com/kubernetes-release/release/v1.8.0/bin/linux/amd64/kubectl"
	if arts[0].HTTP.URL != want {
		t.Errorf("artifact http.url = %q, want %q", arts[0].HTTP.URL, want)
	}
}

// A raw artifact argument, whose whole payload is inline data.
func TestRawArtifactArgumentSurvivesRoundTrip(t *testing.T) {
	spec := roundTripSpec(t, "artifact-path-placeholders.yaml")
	arts := spec.Arguments.Artifacts
	if len(arts) != 1 {
		t.Fatalf("spec.arguments.artifacts = %d, want 1", len(arts))
	}
	if arts[0].Name != "text" {
		t.Errorf("artifact name = %q, want text", arts[0].Name)
	}
	if arts[0].Raw == nil {
		t.Fatalf("artifact lost its raw source: %+v", arts[0])
	}
	if arts[0].Raw.Data != "1\n2\n3\n4\n5\n" {
		t.Errorf("artifact raw.data = %q, want the five lines", arts[0].Raw.Data)
	}
	// The literal parameter alongside it must still be there.
	if len(spec.Arguments.Parameters) != 1 || spec.Arguments.Parameters[0].Name != "lines-count" {
		t.Errorf("spec.arguments.parameters = %+v, want the lines-count parameter", spec.Arguments.Parameters)
	}
}

// Knobs outside the location union ride along, or only the bytes would survive.
func TestArtifactArgumentKnobsSurviveRoundTrip(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: artifact-knobs
spec:
  entrypoint: main
  arguments:
    artifacts:
    - name: data
      optional: true
      archive:
        tar:
          compressionLevel: 1
      s3:
        key: some/key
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
	if len(wf.Artifacts) != 1 || wf.Artifacts[0].Name != "data" {
		t.Fatalf("import dropped the artifact argument: %+v", wf.Artifacts)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}
	arts := w.Spec.Arguments.Artifacts
	if len(arts) != 1 {
		t.Fatalf("spec.arguments.artifacts = %d, want 1:\n%s", len(arts), out)
	}
	if !arts[0].Optional {
		t.Errorf("artifact lost optional: true:\n%s", out)
	}
	if arts[0].Archive == nil || arts[0].Archive.Tar == nil ||
		arts[0].Archive.Tar.CompressionLevel == nil || *arts[0].Archive.Tar.CompressionLevel != 1 {
		t.Errorf("artifact lost its archive strategy:\n%s", out)
	}
	if arts[0].S3 == nil || arts[0].S3.Key != "some/key" {
		t.Errorf("artifact lost its s3 source:\n%s", out)
	}
}

// Without the ConfigMap reference the parameter comes back valueless, which Argo rejects.
func TestGlobalParameterFromConfigMapSurvivesRoundTrip(t *testing.T) {
	for _, name := range []string{
		"global-parameters-from-configmap.yaml",
		"global-parameters-from-configmap-referenced-as-local-variable.yaml",
	} {
		name := name
		t.Run(name, func(t *testing.T) {
			spec := roundTripSpec(t, name)
			params := spec.Arguments.Parameters
			if len(params) != 1 {
				t.Fatalf("spec.arguments.parameters = %d, want 1", len(params))
			}
			ref := params[0].ValueFrom
			if ref == nil || ref.ConfigMapKeyRef == nil {
				t.Fatalf("parameter %q lost its valueFrom.configMapKeyRef: %+v", params[0].Name, params[0])
			}
			if ref.ConfigMapKeyRef.Name != "simple-parameters" {
				t.Errorf("configMapKeyRef.name = %q, want simple-parameters", ref.ConfigMapKeyRef.Name)
			}
			if ref.ConfigMapKeyRef.Key != "msg" {
				t.Errorf("configMapKeyRef.key = %q, want msg", ref.ConfigMapKeyRef.Key)
			}
		})
	}
}
