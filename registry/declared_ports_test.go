package registry

import (
	"encoding/json"
	"testing"
)

// TestDeclaredPorts derives input/output ports from a config's preserved
// template I/O, covering both lanes (parameter/artifact) on both directions.
func TestDeclaredPorts(t *testing.T) {
	cfg := json.RawMessage(`{
		"inputs":{"parameters":[{"name":"msg"}],"artifacts":[{"name":"src"}]},
		"outputs":{"parameters":[{"name":"sha","valueFrom":{"path":"/tmp/sha"}}],"artifacts":[{"name":"bin"}]}
	}`)
	p := DeclaredPorts(cfg)

	wantIn := map[string]PortType{"msg": PortParameter, "src": PortArtifact}
	wantOut := map[string]PortType{"sha": PortParameter, "bin": PortArtifact}
	if len(p.Inputs) != len(wantIn) || len(p.Outputs) != len(wantOut) {
		t.Fatalf("got %d inputs / %d outputs, want %d / %d", len(p.Inputs), len(p.Outputs), len(wantIn), len(wantOut))
	}
	for _, port := range p.Inputs {
		if wantIn[port.Name] != port.Type {
			t.Errorf("input %q type = %q, want %q", port.Name, port.Type, wantIn[port.Name])
		}
	}
	for _, port := range p.Outputs {
		if wantOut[port.Name] != port.Type {
			t.Errorf("output %q type = %q, want %q", port.Name, port.Type, wantOut[port.Name])
		}
		if port.AutoResult {
			t.Errorf("declared output %q must not be AutoResult", port.Name)
		}
	}
}

// TestEffectiveOutputPort falls back to config-declared outputs when the
// blueprint advertises no matching static port (a plain container).
func TestEffectiveOutputPort(t *testing.T) {
	bp, err := Get("container")
	if err != nil {
		t.Fatal(err)
	}
	cfg := json.RawMessage(`{"outputs":{"parameters":[{"name":"sha"}]}}`)
	if _, ok := OutputPort(bp, "sha"); ok {
		t.Fatal("container should advertise no static output ports")
	}
	got, ok := EffectiveOutputPort(bp, cfg, "sha")
	if !ok {
		t.Fatal("EffectiveOutputPort should resolve a declared output")
	}
	if got.Type != PortParameter {
		t.Errorf("port type = %q, want parameter", got.Type)
	}
	if _, ok := EffectiveOutputPort(bp, cfg, "nope"); ok {
		t.Error("unknown port must not resolve")
	}
}
