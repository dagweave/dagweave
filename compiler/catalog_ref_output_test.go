package compiler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// A catalog-ref step's outputs come from its config, since it has no blueprint, and an
// edge from one compiles to the output parameter of its task.
func TestCatalogRefOutputEdgeBinds(t *testing.T) {
	producerCfg := `{"itemId":"semver-bump","semver":"1.0.0","wftName":"semver-bump-v1","template":"bump",` +
		`"params":{"current-version":"1.4.2"},"outputs":{"parameters":[{"name":"next-version"}]}}`
	consumerCfg := `{"image":"alpine","command":["sh","-c"],"args":["echo {{inputs.parameters.v}}"],` +
		`"inputs":{"parameters":[{"name":"v"}]}}`
	src := ir.Workflow{
		Name: "catalog-output",
		Nodes: []ir.Node{
			{ID: "bump", TypeID: registry.CatalogRefTypeID, Config: json.RawMessage(producerCfg)},
			{ID: "show", TypeID: "container", Config: json.RawMessage(consumerCfg)},
		},
		Edges: []ir.Edge{{ID: "e1", Kind: ir.EdgeData, From: ir.Endpoint{NodeID: "bump", Port: "next-version"}, To: ir.Endpoint{NodeID: "show", Port: "v"}}},
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if want := "{{tasks.bump.outputs.parameters.next-version}}"; !strings.Contains(string(out), want) {
		t.Fatalf("expected %q in:\n%s", want, out)
	}

	src.Edges[0].From.Port = "missing"
	raw, _ = json.Marshal(src)
	if _, err := Compile(raw); err == nil || !strings.Contains(err.Error(), "no output port") {
		t.Fatalf("an edge from an output the item lacks compiled: %v", err)
	}
}
