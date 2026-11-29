// A plugin template's body is opaque JSON the plugin author defines, so an empty
// object inside it is content, not marshal noise. Pruning it away deletes the only
// key of the body, and a body-less plugin template still applies and still runs:
// the workflow does nothing where it called the plugin.

package decompiler

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

func TestPluginBodySurvivesRoundTrip(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/workflow-level-executor-plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	got := roundTripTemplate(t, src, "main")
	want := map[string]any{"workflowLevelHello": map[string]any{}}
	if plugin := got["plugin"]; !reflect.DeepEqual(plugin, want) {
		t.Errorf("template main lost its plugin body: got %#v, want %#v\nwhole template: %#v", plugin, want, got)
	}
}

// Which zero values mean something is the plugin's business, so all of them stay.
func TestPluginBodyKeepsZeroValuesVerbatim(t *testing.T) {
	src := []byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: plugin-body
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: call
            template: call-acme
    - name: call-acme
      plugin:
        acme:
          opts: {}
          tags: []
          note: null
          retries: 0
`)
	got := roundTripTemplate(t, src, "call-acme")
	want := map[string]any{"acme": map[string]any{
		"opts":    map[string]any{},
		"tags":    []any{},
		"note":    nil,
		"retries": float64(0),
	}}
	if plugin := got["plugin"]; !reflect.DeepEqual(plugin, want) {
		t.Errorf("plugin body was not carried verbatim: got %#v, want %#v", plugin, want)
	}
}

// Returns the named emitted template as the generic tree Argo would read.
func roundTripTemplate(t *testing.T, src []byte, name string) map[string]any {
	t.Helper()
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatalf("marshal IR: %v", err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var doc struct {
		Spec struct {
			Templates []map[string]any `json:"templates"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("parse round-tripped YAML: %v", err)
	}
	for _, tmpl := range doc.Spec.Templates {
		if tmpl["name"] == name {
			return tmpl
		}
	}
	t.Fatalf("template %q not in round-tripped output:\n%s", name, out)
	return nil
}
