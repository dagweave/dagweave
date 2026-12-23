package store

import (
	"errors"
	"testing"
)

// The ids a stale link or a typed URL can carry: unknown, not a UUID, empty, and bytes
// a text column refuses outright. Each must read as "not found" and never as a failure,
// because the editor shows a missing-page card for one and a "try again" for the other.
var unknownIDs = []string{"nope", "not-a-uuid", "00000000-0000-0000-0000-000000000000", "a b", "'; --", "\x00", "\xff\xfe"}

func assertUnknownIDsAreNotFound(t *testing.T, st Store, runs RunStore) {
	t.Helper()
	for _, id := range unknownIDs {
		if _, err := st.Get(id, "alice"); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q): want ErrNotFound, got %v", id, err)
		}
		if _, err := runs.GetRun(id, "alice"); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetRun(%q): want ErrNotFound, got %v", id, err)
		}
	}
}

func TestMemoryUnknownIDsAreNotFound(t *testing.T) {
	m := NewMemory()
	assertUnknownIDsAreNotFound(t, m, m)
}
