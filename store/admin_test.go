package store

import (
	"encoding/json"
	"testing"
)

// TestAdminWorkflowCountsByOwner verifies the cross-owner workflow rollup counts
// per owner and excludes the GlobalOwner seeded examples.
func TestAdminWorkflowCountsByOwner(t *testing.T) {
	m := NewMemory()
	m.Create(json.RawMessage(`{}`), "a1", "", "alice")
	m.Create(json.RawMessage(`{}`), "a2", "", "alice")
	m.Create(json.RawMessage(`{}`), "b1", "", "bob")
	m.Seed("ex1", "example", json.RawMessage(`{}`)) // GlobalOwner: must not count

	counts, err := m.WorkflowCountsByOwner()
	if err != nil {
		t.Fatalf("WorkflowCountsByOwner: %v", err)
	}
	if counts["alice"] != 2 {
		t.Errorf("alice = %d, want 2", counts["alice"])
	}
	if counts["bob"] != 1 {
		t.Errorf("bob = %d, want 1", counts["bob"])
	}
	if _, ok := counts[GlobalOwner]; ok {
		t.Errorf("GlobalOwner examples leaked into per-owner counts: %v", counts)
	}
}

// TestAdminRunCountsByOwner verifies the cross-owner run rollup counts per owner.
func TestAdminRunCountsByOwner(t *testing.T) {
	m := NewMemory()
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "w1"})
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "w1"})
	m.CreateRun(Run{OwnerID: "alice", WorkflowID: "w2"})
	m.CreateRun(Run{OwnerID: "bob", WorkflowID: "w9"})

	counts, err := m.RunCountsByOwner()
	if err != nil {
		t.Fatalf("RunCountsByOwner: %v", err)
	}
	if counts["alice"] != 3 {
		t.Errorf("alice = %d, want 3", counts["alice"])
	}
	if counts["bob"] != 1 {
		t.Errorf("bob = %d, want 1", counts["bob"])
	}
}
