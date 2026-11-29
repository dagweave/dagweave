package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/registry"
)

// nodeTypesFromTool runs the tool and decodes what it answered with.
func nodeTypesFromTool(t *testing.T, f *v1Fixture, token string, args map[string]any) []nodeTypeEntry {
	t.Helper()
	_, resp := f.callTool(t, token, "dagweave_list_node_types", args)
	text, isErr := toolText(t, resp)
	if isErr {
		t.Fatalf("dagweave_list_node_types %v reported a tool error: %s", args, text)
	}
	var got []nodeTypeEntry
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return got
}

// The catalogue is the registry, so the two cannot drift. Nothing about the node
// types is written down here: the count, the ids and every field are read off
// registry.NodeTypes(), so adding a node type needs no edit to this test, while
// dropping one from the endpoint's view or answering with a stale schema fails it.
func TestNodeTypesToolMatchesTheRegistry(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "author@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	want := registry.NodeTypes()
	if len(want) == 0 {
		t.Fatal("the registry is empty, so this test would prove nothing")
	}
	got := nodeTypesFromTool(t, f, tok.Token, nil)
	if len(got) != len(want) {
		t.Fatalf("the tool listed %d node types, the registry holds %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.TypeID != w.TypeID {
			t.Fatalf("entry %d is %q, the registry has %q there", i, g.TypeID, w.TypeID)
		}
		if g.Label != w.Label || g.Description != w.Description || g.Version != w.Version {
			t.Errorf("%s: label/description/version = %q/%q/%q, registry has %q/%q/%q",
				w.TypeID, g.Label, g.Description, g.Version, w.Label, w.Description, w.Version)
		}
		if g.Core != w.Core || g.PodBased != w.PodBased || g.PaletteHidden != w.PaletteHidden {
			t.Errorf("%s: core/podBased/paletteHidden = %v/%v/%v, registry has %v/%v/%v",
				w.TypeID, g.Core, g.PodBased, g.PaletteHidden, w.Core, w.PodBased, w.PaletteHidden)
		}
		if !samePorts(g.Ports, w.Ports) {
			t.Errorf("%s: ports = %+v, registry has %+v", w.TypeID, g.Ports, w.Ports)
		}
		if g.ConfigSchema != nil {
			t.Errorf("%s: the whole list carried a config schema, which is what naming one type is for", w.TypeID)
		}
	}

	// Every id the list named resolves, and the schema it answers with is the blueprint's own bytes.
	for _, w := range want {
		one := nodeTypesFromTool(t, f, tok.Token, map[string]any{"typeId": w.TypeID})
		if len(one) != 1 || one[0].TypeID != w.TypeID {
			t.Fatalf("asking for %q returned %+v", w.TypeID, one)
		}
		b, err := registry.Get(w.TypeID)
		if err != nil {
			t.Fatalf("the tool named %q, which the registry does not hold: %v", w.TypeID, err)
		}
		if !json.Valid(one[0].ConfigSchema) {
			t.Fatalf("%s: config schema %q is not JSON", w.TypeID, one[0].ConfigSchema)
		}
		if !sameJSON(t, one[0].ConfigSchema, b.ConfigSchema()) {
			t.Errorf("%s: config schema\n%s\nis not the blueprint's\n%s", w.TypeID, one[0].ConfigSchema, b.ConfigSchema())
		}
	}
}

// A misspelt id is refused with the real ones, so one call corrects the guess.
func TestNodeTypesToolRefusesAnUnknownTypeWithTheRealIDs(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "author@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	_, resp := f.callTool(t, tok.Token, "dagweave_list_node_types", map[string]any{"typeId": "run-scrpt"})
	text, isErr := toolText(t, resp)
	if !isErr {
		t.Fatalf("an invented node type was answered rather than refused: %s", text)
	}
	for _, info := range registry.NodeTypes() {
		if !strings.Contains(text, info.TypeID) {
			t.Errorf("the refusal did not name %q, so a caller cannot correct itself from it: %s", info.TypeID, text)
		}
	}
}

// The catalogue is registry knowledge, not workspace data, so it needs no store
// and reads nothing owned by anyone. It still costs the scope the authoring
// tools cost, and a token without that scope is never shown it.
func TestNodeTypesToolNeedsWorkflowsReadAndNoStore(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.Store = nil
	f.srv.Runs = nil
	f.srv.Audit = nil
	_, sess := f.user(t, "author@test")

	tok := f.mint(t, sess, scopeWorkflowsRead)
	if got := nodeTypesFromTool(t, f, tok.Token, nil); len(got) != len(registry.NodeTypes()) {
		t.Fatalf("with no stores wired the tool listed %d node types, the registry holds %d", len(got), len(registry.NodeTypes()))
	}

	wrong := f.mint(t, sess, scopeRunsRead)
	for _, name := range f.toolNames(t, wrong.Token) {
		if name == "dagweave_list_node_types" {
			t.Fatal("the node types tool was advertised to a token without workflows:read")
		}
	}
	if w, _ := f.callTool(t, wrong.Token, "dagweave_list_node_types", nil); w.Code != http.StatusForbidden {
		t.Fatalf("the tool without workflows:read = %d, want 403", w.Code)
	}
}

func samePorts(a, b registry.Ports) bool {
	if len(a.Inputs) != len(b.Inputs) || len(a.Outputs) != len(b.Outputs) {
		return false
	}
	for i := range a.Inputs {
		if a.Inputs[i] != b.Inputs[i] {
			return false
		}
	}
	for i := range a.Outputs {
		if a.Outputs[i] != b.Outputs[i] {
			return false
		}
	}
	return true
}

// sameJSON compares two schemas by what they mean, since one has been through an encode.
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("the blueprint's own schema does not parse: %v", err)
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return string(ax) == string(by)
}
