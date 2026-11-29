package registry_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/registry"
)

// TestContainerSetCompiles: a container-set node compiles to a containerSet
// template carrying every container image and its dependency wiring.
func TestContainerSetCompiles(t *testing.T) {
	ir := `{"workflowId":"w","name":"cs","nodes":[
		{"id":"cs","typeId":"container-set","config":{"containers":[
			{"name":"main","image":"alpine:3.20","command":["sh","-c"],"args":["echo main"]},
			{"name":"after","image":"busybox:1.36","args":["echo after"],"dependencies":["main"]}
		]},"position":{"x":0,"y":0}}
	],"edges":[]}`

	out, err := compiler.Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "containerSet:") {
		t.Errorf("expected a containerSet template, got:\n%s", s)
	}
	for _, want := range []string{"alpine:3.20", "busybox:1.36", "dependencies"} {
		if !strings.Contains(s, want) {
			t.Errorf("expected %q in output, got:\n%s", want, s)
		}
	}
}

// TestContainerSetConfigRoundTrip: ConfigArguments -> ConfigFromArguments
// reconstructs the original container graph exactly.
func TestContainerSetConfigRoundTrip(t *testing.T) {
	bp, err := registry.Get("container-set")
	if err != nil {
		t.Fatal(err)
	}
	config := json.RawMessage(`{"containers":[` +
		`{"name":"main","image":"alpine:3.20","command":["sh","-c"],"args":["echo main"]},` +
		`{"name":"after","image":"busybox:1.36","args":["echo after"],"dependencies":["main"]}` +
		`]}`)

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
	if !reflect.DeepEqual(want, have) {
		t.Errorf("round-trip mismatch:\nwant %s\ngot  %s", config, got)
	}
}

// TestContainerSetRejectsUndefinedDependency: a dependency naming a container not
// in the set is a config error, not a silently-broken template.
func TestContainerSetRejectsUndefinedDependency(t *testing.T) {
	bp, err := registry.Get("container-set")
	if err != nil {
		t.Fatal(err)
	}
	config := json.RawMessage(`{"containers":[{"name":"main","image":"alpine:3.20","dependencies":["ghost"]}]}`)
	if _, err := bp.ConfigArguments(config); err == nil {
		t.Fatal("expected error for undefined dependency, got nil")
	}
}
