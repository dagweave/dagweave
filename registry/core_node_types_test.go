package registry

import "testing"

// A core entry that names no registered type is usually a rename nobody carried over, and it leaves the real type unflagged.
func TestEveryCoreNodeTypeIsRegistered(t *testing.T) {
	for id := range CoreNodeTypes {
		if _, ok := registered[id]; !ok {
			t.Errorf("CoreNodeTypes lists %q, which no blueprint registers", id)
		}
	}
}
