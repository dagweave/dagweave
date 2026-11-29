package registry_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/registry"
)

// TestPluginCompiles: a plugin node compiles to a plugin template whose body is
// the single-key {name: config} object.
func TestPluginCompiles(t *testing.T) {
	ir := `{"workflowId":"w","name":"pl","nodes":[
		{"id":"pl","typeId":"plugin","config":{"name":"hello","config":"{\"greeting\":\"hi\"}"},"position":{"x":0,"y":0}}
	],"edges":[]}`

	out, err := compiler.Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "plugin:") {
		t.Errorf("expected a plugin template, got:\n%s", s)
	}
	for _, want := range []string{"hello", "greeting"} {
		if !strings.Contains(s, want) {
			t.Errorf("expected %q in output, got:\n%s", want, s)
		}
	}
}

// A plugin that takes no config still has to emit `plugin: {name: {}}`.
func TestPluginWithEmptyConfigCompiles(t *testing.T) {
	ir := `{"workflowId":"w","name":"pl","nodes":[
		{"id":"pl","typeId":"plugin","config":{"name":"hello"},"position":{"x":0,"y":0}}
	],"edges":[]}`

	out, err := compiler.Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "plugin:") || !strings.Contains(s, "hello:") {
		t.Errorf("plugin template compiled to a no-op body, got:\n%s", s)
	}
}

// TestPluginConfigRoundTrip: ConfigArguments -> ConfigFromArguments reconstructs
// the plugin name and its arbitrary config object exactly.
func TestPluginConfigRoundTrip(t *testing.T) {
	bp, err := registry.Get("plugin")
	if err != nil {
		t.Fatal(err)
	}
	// config is a raw JSON string carried verbatim into the plugin body.
	config := json.RawMessage(`{"name":"hello","config":"{\"who\":\"world\",\"n\":3}"}`)

	args, err := bp.ConfigArguments(config)
	if err != nil {
		t.Fatalf("ConfigArguments: %v", err)
	}
	got, err := bp.ConfigFromArguments(bp.Template(config), args)
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}

	var want, have map[string]any
	if err := json.Unmarshal(config, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got, &have); err != nil {
		t.Fatal(err)
	}
	if want["name"] != have["name"] {
		t.Errorf("name mismatch: want %v got %v", want["name"], have["name"])
	}
	// The config text round-trips as semantically equal JSON (compacted).
	wantCfg := parseJSONObject(t, want["config"])
	haveCfg := parseJSONObject(t, have["config"])
	if !reflect.DeepEqual(wantCfg, haveCfg) {
		t.Errorf("config round-trip mismatch:\nwant %v\ngot  %v", wantCfg, haveCfg)
	}
}

// parseJSONObject asserts v is a JSON-object string and returns it parsed.
func parseJSONObject(t *testing.T, v any) map[string]any {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("config is not a string: %#v", v)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("config %q is not valid JSON: %v", s, err)
	}
	return m
}

// TestPluginRequiresName: a plugin with no name is a config error.
func TestPluginRequiresName(t *testing.T) {
	bp, err := registry.Get("plugin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bp.ConfigArguments(json.RawMessage(`{"config":{"a":1}}`)); err == nil {
		t.Fatal("expected error for missing name, got nil")
	}
}
