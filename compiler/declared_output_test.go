package compiler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/ir"
)

// TestDeclaredOutputEdgeBinds: a plain container node exposes no static output
// ports, but preserves its source template's declared outputs in config. Drawing
// a data edge from such a declared output parameter must compile to the correct
// {{tasks.<producer>.outputs.parameters.<name>}} token (not the implicit stdout
// result), so a real leaf type becomes wireable.
func TestDeclaredOutputEdgeBinds(t *testing.T) {
	producerCfg := `{` +
		`"container":{"image":"alpine","command":["sh","-c"],"args":["echo abc > /tmp/sha"]},` +
		`"image":"alpine","command":["sh","-c"],"args":["echo abc > /tmp/sha"],` +
		`"outputs":{"parameters":[{"name":"sha","valueFrom":{"path":"/tmp/sha"}}]}}`
	consumerCfg := `{` +
		`"container":{"image":"alpine","command":["sh","-c"],"args":["echo {{inputs.parameters.msg}}"]},` +
		`"image":"alpine","command":["sh","-c"],"args":["echo {{inputs.parameters.msg}}"],` +
		`"inputs":{"parameters":[{"name":"msg"}]}}`

	src := ir.Workflow{
		Name: "declared-output",
		Nodes: []ir.Node{
			{ID: "producer", TypeID: "container", Config: json.RawMessage(producerCfg)},
			{ID: "consumer", TypeID: "container", Config: json.RawMessage(consumerCfg)},
		},
		Edges: []ir.Edge{{
			ID:   "e1",
			Kind: ir.EdgeData,
			From: ir.Endpoint{NodeID: "producer", Port: "sha"},
			To:   ir.Endpoint{NodeID: "consumer", Port: "msg"},
		}},
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	want := "{{tasks.producer.outputs.parameters.sha}}"
	if !strings.Contains(s, want) {
		t.Errorf("expected %q in compiled output:\n%s", want, s)
	}
	// A declared output parameter is path-backed, never the implicit stdout result.
	if strings.Contains(s, "producer.outputs.result") {
		t.Errorf("declared output must not bind to outputs.result:\n%s", s)
	}
}
