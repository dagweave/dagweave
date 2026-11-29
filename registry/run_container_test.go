package registry_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/registry"
)

// TestRunContainerArgsEnvStayInTheBody: args and env are in the container body and
// nowhere else. A JSON task argument copy would put the same config in two places
// and, once an env value read a declared param, send that reference into the
// caller's scope, where Argo refuses it.
func TestRunContainerArgsEnvStayInTheBody(t *testing.T) {
	ir := `{"workflowId":"w","name":"rc","nodes":[
		{"id":"run","typeId":"run-container","config":{"image":"busybox:1.36"},"position":{"x":0,"y":0}}
	],"edges":[]}`

	out, err := compiler.Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	for _, gone := range []string{"- name: args", "- name: env", `value: '[]'`} {
		if strings.Contains(s, gone) {
			t.Errorf("%q is still emitted:\n%s", gone, s)
		}
	}

	// A param WITH a value is unchanged: an image param still carries its literal.
	if !strings.Contains(s, "value: busybox:1.36") {
		t.Errorf("expected a set param to keep its value, got:\n%s", s)
	}

	// Round-trip: decompile then recompile reproduces the same YAML byte-for-byte.
	wf, err := decompiler.Decompile(out)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	back, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := compiler.Compile(back)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if string(out2) != s {
		t.Errorf("round-trip mismatch:\n--- first ---\n%s\n--- second ---\n%s", s, out2)
	}
}

// TestRunContainerReadsAPreviousShape: an older run-container
// manifest declares args and env as inputs and carries the JSON copies as
// arguments, and one of those can be opened at any time. It has to come back as
// the config it was, which means reading the body and ignoring both copies,
// and not mistaking the two leftover inputs for params the author declared.
func TestRunContainerReadsAPreviousShape(t *testing.T) {
	const previous = `
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: previous-shape
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: run
        template: run-container-old
        arguments:
          parameters:
          - name: image
            value: busybox:1.36
          - name: command
            value: sh
          - name: args
            value: '["-c","echo hi"]'
          - name: working-dir
            value: /work
          - name: env
            value: '[{"name":"FOO","value":"bar"}]'
  - name: run-container-old
    inputs:
      parameters:
      - name: image
      - name: command
      - name: args
      - name: working-dir
      - name: env
      artifacts:
      - name: repo
        path: /work
        optional: true
    container:
      image: '{{inputs.parameters.image}}'
      command: ['{{inputs.parameters.command}}']
      args: ["-c", "echo hi"]
      env:
      - name: FOO
        value: bar
      workingDir: '{{inputs.parameters.working-dir}}'
    outputs:
      artifacts:
      - name: repo
        path: /work
      parameters:
      - name: result
        valueFrom:
          path: /tmp/dagweave/result
          default: ""
`
	wf, err := decompiler.Decompile([]byte(previous))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 || wf.Nodes[0].TypeID != "run-container" {
		t.Fatalf("want one run-container node, got %+v", wf.Nodes)
	}
	var got map[string]any
	if err := json.Unmarshal(wf.Nodes[0].Config, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"image":      "busybox:1.36",
		"command":    "sh",
		"args":       []any{"-c", "echo hi"},
		"workingDir": "/work",
		"env":        []any{map[string]any{"name": "FOO", "value": "bar"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("config recovered from the previous shape:\ngot  %v\nwant %v", got, want)
	}
}

// TestRunContainerCompiles: a run-container node compiles to a valid container
// template carrying the chosen image.
func TestRunContainerCompiles(t *testing.T) {
	ir := `{"workflowId":"w","name":"rc","nodes":[
		{"id":"run","typeId":"run-container","config":{"image":"busybox:1.36","command":"echo","args":["hello"],"workingDir":"/work","env":[{"name":"FOO","value":"bar"}]},"position":{"x":0,"y":0}}
	],"edges":[]}`

	out, err := compiler.Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "container:") {
		t.Errorf("expected a container template, got:\n%s", s)
	}
	if !strings.Contains(s, "busybox:1.36") {
		t.Errorf("expected image in output, got:\n%s", s)
	}
}

// TestRunContainerResultPathAndFanout: a run-container with a resultPath exposes
// its result file as a parameter output, which a downstream node fans out over.
func TestRunContainerResultPathAndFanout(t *testing.T) {
	ir := `{"workflowId":"w","name":"rc","nodes":[
		{"id":"gen","typeId":"run-container","config":{"image":"busybox:1.36","resultPath":"/out/data.json"},"position":{"x":0,"y":0}},
		{"id":"use","typeId":"run-container","config":{"image":"busybox:1.36"},"forEach":{"items":"{{tasks.gen.outputs.parameters.result}}"},"position":{"x":0,"y":0}}
	],"edges":[{"id":"e1","kind":"control","from":{"nodeId":"gen","port":"run-after"},"to":{"nodeId":"use","port":"run-after"}}]}`

	out, err := compiler.Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "path: /out/data.json") {
		t.Errorf("expected the custom result path in outputs, got:\n%s", s)
	}
	if !strings.Contains(s, "{{tasks.gen.outputs.parameters.result}}") {
		t.Errorf("expected the fan-out to reference the result output, got:\n%s", s)
	}
}

// TestRunContainerResultPathRoundTrips: a non-default resultPath survives the
// ConfigArguments -> ConfigFromArguments round-trip.
func TestRunContainerResultPathRoundTrips(t *testing.T) {
	bp, err := registry.Get("run-container")
	if err != nil {
		t.Fatal(err)
	}
	cfg := json.RawMessage(`{"image":"busybox:1.36","resultPath":"/out/data.json"}`)
	args, err := bp.ConfigArguments(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := bp.ConfigFromArguments(bp.Template(cfg), args)
	if err != nil {
		t.Fatal(err)
	}
	var have map[string]any
	if err := json.Unmarshal(got, &have); err != nil {
		t.Fatal(err)
	}
	if have["resultPath"] != "/out/data.json" {
		t.Errorf("resultPath did not round-trip: got %v", have["resultPath"])
	}
}

// TestRunContainerConfigRoundTrip: ConfigArguments -> ConfigFromArguments
// reconstructs the original config exactly.
func TestRunContainerConfigRoundTrip(t *testing.T) {
	bp, err := registry.Get("run-container")
	if err != nil {
		t.Fatal(err)
	}
	config := json.RawMessage(`{"image":"busybox:1.36","command":"echo","args":["hello","world"],"workingDir":"/work","env":[{"name":"FOO","value":"bar"}]}`)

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
