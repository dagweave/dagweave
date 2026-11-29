package store

import (
	"encoding/json"
	"testing"
)

// The shape of a real failed CI run: two failed nodes, the workflow's own root, which fails
// silently because a child did, and the step that actually broke. Taking the first in array order
// names the workflow and quotes nothing.
const realFailedRun = `[
  {"id":"n0","name":"dagweave-ci-check-e2e-and-inte-76cfe22b","phase":"FAILED","message":""},
  {"id":"n1","name":"make-check-go","phase":"SUCCEEDED","message":""},
  {"id":"n2","name":"make-e2e","phase":"FAILED","message":"main: Error (exit code 2)"}
]`

func TestTheRootCauseIsTheStepThatSaysWhy(t *testing.T) {
	node, msg := rootCauseFromNodes(json.RawMessage(realFailedRun))
	if node != "make-e2e" {
		t.Errorf("root cause node = %q, want make-e2e: the workflow's own root fails whenever any child does, so naming it tells the reader nothing", node)
	}
	if msg != "main: Error (exit code 2)" {
		t.Errorf("root cause message = %q, want the failing step's own message", msg)
	}
}

// Every failure silent: there is no better answer than the first, and returning
// nothing at all would lose the fact that something failed.
func TestWithNothingExplainingItselfTheFirstFailureStillWins(t *testing.T) {
	nodes := `[
	  {"id":"n0","name":"root","phase":"FAILED","message":""},
	  {"id":"n1","name":"step","phase":"FAILED","message":""}
	]`
	node, msg := rootCauseFromNodes(json.RawMessage(nodes))
	if node != "root" || msg != "" {
		t.Errorf("got %q/%q, want root/empty as the fallback", node, msg)
	}
}

// A node whose name never arrived is still identifiable by its id.
func TestANamelessFailureFallsBackToItsID(t *testing.T) {
	nodes := `[{"id":"abc123","name":"","phase":"FAILED","message":"boom"}]`
	node, _ := rootCauseFromNodes(json.RawMessage(nodes))
	if node != "abc123" {
		t.Errorf("node = %q, want the id when there is no name", node)
	}
}

// Succeeded nodes carrying a message must never be mistaken for the cause.
func TestASucceededNodeIsNeverTheCause(t *testing.T) {
	nodes := `[
	  {"id":"n0","name":"chatty","phase":"SUCCEEDED","message":"all fine here"},
	  {"id":"n1","name":"broke","phase":"FAILED","message":"the real one"}
	]`
	node, msg := rootCauseFromNodes(json.RawMessage(nodes))
	if node != "broke" || msg != "the real one" {
		t.Errorf("got %q/%q, want broke/the real one", node, msg)
	}
}
