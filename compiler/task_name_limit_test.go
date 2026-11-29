package compiler

import (
	"strings"
	"testing"

	"github.com/dagweave/dagweave/ir"
)

// TestTaskNamesPastTheLimitMatchTheCanvas pins the two strings web/e2e/graph.spec.ts expects
// stepTaskNames to predict, so the canvas copy of the cut cannot drift from this one.
func TestTaskNamesPastTheLimitMatchTheCanvas(t *testing.T) {
	long := strings.Repeat("a", 200)
	got := taskNameMap([]ir.Node{{ID: "n1", Name: long}, {ID: "n2", Name: long}})
	if want := strings.Repeat("a", 115) + "-c2a908d98f5d"; got["n1"] != want {
		t.Fatalf("n1 = %q, want %q", got["n1"], want)
	}
	if want := strings.Repeat("a", 113) + "-c2a908d98f5d-2"; got["n2"] != want {
		t.Fatalf("n2 = %q, want %q", got["n2"], want)
	}
}
