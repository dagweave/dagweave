package compiler

import (
	"os"
	"strings"
	"testing"
)

// TestIRContentHashIsStable pins what the run diff is allowed to conclude from
// the hash. It has to be a function of the content and nothing else: hashing the
// same IR twice, or the same IR written with its keys in another order, must give
// one answer, or two runs of an untouched workflow would read as an edit.
func TestIRContentHashIsStable(t *testing.T) {
	raw, err := os.ReadFile("testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}

	first, err := IRContentHash(raw)
	if err != nil {
		t.Fatalf("IRContentHash: %v", err)
	}
	second, err := IRContentHash(raw)
	if err != nil {
		t.Fatalf("IRContentHash again: %v", err)
	}
	if first != second {
		t.Fatalf("the same IR hashed twice gave %s then %s", first, second)
	}
	if len(first) != 64 {
		t.Fatalf("hash = %q, want 64 hex chars of SHA-256", first)
	}

	reordered := `{"name":"hello-world","workflowId":"hello-world","nodes":[],"edges":[]}`
	compact := `{"workflowId":"hello-world","nodes":[],"name":"hello-world","edges":[]}`
	a, _ := IRContentHash([]byte(reordered))
	b, _ := IRContentHash([]byte(compact))
	if a != b {
		t.Fatalf("the same workflow with its top-level keys reordered hashed %s then %s", a, b)
	}
}

// TestIRContentHashIgnoresCanvasLayout keeps a drag from reading as an edit.
// Position is layout the compiler never looks at, so it is blanked before
// hashing; a real edit to the same node has to still move the hash.
func TestIRContentHashIgnoresCanvasLayout(t *testing.T) {
	raw, err := os.ReadFile("testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	base, err := IRContentHash(raw)
	if err != nil {
		t.Fatalf("IRContentHash: %v", err)
	}

	moved := strings.Replace(string(raw), `"position": { "x": 220, "y": 0 }`, `"position": { "x": 640, "y": 190 }`, 1)
	if moved == string(raw) {
		t.Fatal("the test data no longer contains the position it moves")
	}
	got, err := IRContentHash([]byte(moved))
	if err != nil {
		t.Fatalf("IRContentHash moved: %v", err)
	}
	if got != base {
		t.Fatalf("dragging a node changed the hash: %s -> %s", base, got)
	}

	edited := strings.Replace(string(raw), "echo \\\"updated by workflow\\\"", "echo \\\"rewritten\\\"", 1)
	if edited == string(raw) {
		t.Fatal("the test data no longer contains the script the edit rewrites")
	}
	got, err = IRContentHash([]byte(edited))
	if err != nil {
		t.Fatalf("IRContentHash edited: %v", err)
	}
	if got == base {
		t.Fatalf("rewriting a step's script left the hash at %s", base)
	}
}

// TestIRContentHashDoesNotNormaliseOrder records a limitation. Only the parse
// normalises, so swapping two independent nodes in the list is a no-op the
// compiler cannot see and the hash reports as an edit. The diff over-reports,
// which beats under-reporting; order-independence would need the graph sorted
// here first.
func TestIRContentHashDoesNotNormaliseOrder(t *testing.T) {
	a := `{"name":"w","nodes":[{"id":"one","typeId":"t","position":{"x":0,"y":0}},{"id":"two","typeId":"t","position":{"x":0,"y":0}}],"edges":[]}`
	b := `{"name":"w","nodes":[{"id":"two","typeId":"t","position":{"x":0,"y":0}},{"id":"one","typeId":"t","position":{"x":0,"y":0}}],"edges":[]}`

	ha, err := IRContentHash([]byte(a))
	if err != nil {
		t.Fatalf("IRContentHash a: %v", err)
	}
	hb, err := IRContentHash([]byte(b))
	if err != nil {
		t.Fatalf("IRContentHash b: %v", err)
	}
	if ha == hb {
		t.Fatalf("node order stopped feeding the hash; the diff now under-reports and this test should be replaced")
	}
}
