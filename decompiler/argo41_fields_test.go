// Argo 4.1 added spec.podResources, spec.executorPlugins,
// template.pendingTimeout, template.podResources, an S3 artifact's
// addressingStyle and an HTTP artifact's saveStreamViaFile, then resourceClaims
// on both the spec and the template in rc2. The IR models the three pod and
// timing keys and re-emits them; the rest survive only because extras.go carries
// them, or because a passthrough template is re-marshalled from the typed
// struct. These pin the whole set through a full round-trip.

package decompiler

import (
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/registry"
)

func TestArgo41SpecFieldsSurviveRoundTrip(t *testing.T) {
	cases := []struct {
		file string
		want []string
	}{
		{"pod-resources.yaml", []string{"podResources:", "cpu: 100m", "memory: 512Mi"}},
		{"pod-resources-template-override.yaml", []string{"podResources:", "memory: 1Gi", "cpu: \"2\""}},
		{"workflow-level-executor-plugin.yaml", []string{
			"executorPlugins:",
			"workflow-level-hello-executor-plugin",
			"python:alpine3.23",
		}},
		{"resource-claims.yaml", []string{
			"resourceClaims:",
			"resourceClaimTemplateName: example-device-claim-template",
		}},
		{"resource-claims-template-override.yaml", []string{
			"resourceClaimTemplateName: example-device-claim-template",
			"resourceClaimTemplateName: example-large-device-claim-template",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			src, err := os.ReadFile("../corpus/upstream/" + tc.file)
			if err != nil {
				t.Fatal(err)
			}
			wf, err := Decompile(src)
			if err != nil {
				t.Fatalf("decompile: %v", err)
			}
			out, err := compiler.Compile(mustJSON(t, wf))
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(out), want) {
					t.Errorf("round-trip lost %q:\n%s", want, out)
				}
			}
		})
	}
}

// `work` maps to a typed node and `fetch` does not, so both routes are exercised.
func TestArgo41TemplateFieldsSurviveRoundTrip(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: argo41-templates
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: work
      - name: b
        template: fetch
  - name: work
    pendingTimeout: 30s
    podResources:
      requests:
        memory: 100Mi
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
  - name: fetch
    inputs:
      artifacts:
      - name: in
        path: /tmp/in
        s3:
          endpoint: s3.amazonaws.com
          bucket: my-bucket
          key: path/in
          addressingStyle: path
    outputs:
      artifacts:
      - name: out
        path: /tmp/out
        http:
          url: https://example.com/out
          saveStreamViaFile: true
    script:
      image: busybox
      command: [sh]
      source: echo hi
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	want := []string{
		"pendingTimeout: 30s",
		"memory: 100Mi",
		"addressingStyle: path",
		"saveStreamViaFile: true",
	}
	for _, w := range want {
		if !strings.Contains(string(out), w) {
			t.Errorf("round-trip lost %q:\n%s", w, out)
		}
	}
}

// A leaf whose name matches one dagweave emits is typed on the name alone, with
// no faithfulness gate behind it, so a key the IR does not carry is gone. The
// rescue does not catch resourceClaims here: the vendored types hold the field, so
// the diff does not see it as missing. A foreign name proves
// nothing, because that path keeps the whole template verbatim instead.
func TestArgo41ResourceClaimsSurviveOnADagweaveNamedLeaf(t *testing.T) {
	const leaf = "container-gpu"
	if _, ok := registry.BlueprintForTemplate(leaf); !ok {
		t.Fatalf("%q no longer resolves to a blueprint, so this exercises the structural path and proves nothing", leaf)
	}
	src := `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: claims-on-typed-leaf
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: ` + leaf + `
  - name: ` + leaf + `
    resourceClaims:
    - name: accelerator
      resourceClaimName: shared-accelerator
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	for _, w := range []string{"resourceClaims:", "resourceClaimName: shared-accelerator"} {
		if !strings.Contains(string(out), w) {
			t.Errorf("round-trip lost %q, so the pod starts without its device:\n%s", w, out)
		}
	}
}
