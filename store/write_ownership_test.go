// One table for the exact-owner clause on Update, Delete and SetLabels, driven over both
// implementations. Memory compares owners after the map read and Postgres puts the same rule in a
// WHERE clause, so they can drift, and the api suite runs on memory only. The rule has a second
// side here too: with auth off every row is owned by GlobalOwner, so a clause that excludes it
// refuses every write.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The three owner-scoped writes behind one signature. Each has to move something
// rowState can see, or the refusals below would hold with the write doing nothing.
var workflowWrites = []struct {
	name  string
	write func(s Store, id, ownerID string) error
}{
	{"Update", func(s Store, id, ownerID string) error {
		return s.Update(id, ownerID, json.RawMessage(`{"taken":true}`), "renamed", "elsewhere")
	}},
	{"Delete", func(s Store, id, ownerID string) error {
		return s.Delete(id, ownerID)
	}},
	{"SetLabels", func(s Store, id, ownerID string) error {
		return s.SetLabels(id, ownerID, []string{"taken"})
	}},
}

// rowState is everything about a workflow the three writes can move: Get carries the
// IR, List carries the name, folder and labels. A guard that answers ErrNotFound and
// writes anyway is invisible to the returned error alone.
func rowState(t *testing.T, s Store, id, ownerID string) string {
	t.Helper()
	ir, err := s.Get(id, ownerID)
	if errors.Is(err, ErrNotFound) {
		return "gone"
	}
	if err != nil {
		t.Fatalf("reading %s back as %q: %v", id, ownerID, err)
	}
	for _, sum := range mustList(t, s, ownerID) {
		if sum.ID == id {
			return fmt.Sprintf("%s name=%q folder=%q labels=%v",
				compactJSON(t, ir), sum.Name, sum.Folder, sum.Labels)
		}
	}
	t.Fatalf("%s reads back for %q but List(%q) does not carry it", id, ownerID, ownerID)
	return ""
}

func mustCreate(t *testing.T, s Store, ir, name, ownerID string) string {
	t.Helper()
	id, err := s.Create(json.RawMessage(ir), name, "", ownerID)
	if err != nil {
		t.Fatalf("Create for %q: %v", ownerID, err)
	}
	return id
}

func runWriteOwnership(t *testing.T, s Store, seed func(id, name string, ir json.RawMessage)) {
	t.Helper()
	for _, op := range workflowWrites {
		t.Run(op.name, func(t *testing.T) {
			// Ids carry the operation name, so the three share one store and one container.
			suffix := strings.ToLower(op.name)
			aliceRow := mustCreate(t, s, `{"a":1}`, "alice-"+suffix, "alice")
			// A second row of alice's, so a leg that leaks cannot take the row the next leg needs.
			aliceSpare := mustCreate(t, s, `{"a":2}`, "alice-spare-"+suffix, "alice")
			bobRow := mustCreate(t, s, `{"b":2}`, "bob-"+suffix, "bob")
			// What every row is with auth off, where the caller is GlobalOwner.
			globalRow := mustCreate(t, s, `{"g":3}`, "global-"+suffix, GlobalOwner)
			exampleID := "ex-" + suffix
			seed(exampleID, "example", json.RawMessage(`{"x":1}`))

			// Fatal, and first: the refusals mean nothing unless the caller's own write lands.
			bobBefore := rowState(t, s, bobRow, "bob")
			if err := op.write(s, bobRow, "bob"); err != nil {
				t.Fatalf("bob cannot %s his own workflow, so nothing below proves anything: %v", op.name, err)
			}
			if got := rowState(t, s, bobRow, "bob"); got == bobBefore {
				t.Fatalf("%s as the owner reported success and left the row at %s, so a refusal that changes nothing proves nothing", op.name, got)
			}

			for _, tc := range []struct {
				name   string
				id     string
				writer string
				reader string
				want   error
				why    string
			}{
				{"another owner is refused", aliceRow, "bob", "alice",
					ErrNotFound, "this clause is the only thing between a held id and a write into another tenant's row"},
				{"a missing id answers the same", "no-such-id", "bob", "bob",
					ErrNotFound, "a refusal that differs from not-found makes ownership probeable by id"},
				{"the auth-off caller is not every owner", aliceSpare, GlobalOwner, "alice",
					ErrNotFound, "GlobalOwner is who a caller is when auth is off, not a writer of every tenant's rows"},
				{"a seeded example is read-only", exampleID, "alice", "alice",
					ErrNotFound, "widening this clause the way Get's is widened hands the bundled examples to whichever logged-in user edits one first"},
				{"the auth-off caller writes its own rows", globalRow, GlobalOwner, GlobalOwner,
					nil, "with auth off every row is owned by GlobalOwner, so an exact-owner match that excludes it refuses every write on the box"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					before := rowState(t, s, tc.id, tc.reader)
					err := op.write(s, tc.id, tc.writer)
					after := rowState(t, s, tc.id, tc.reader)
					if tc.want == nil {
						if err != nil {
							t.Fatalf("%s(%s, %q) = %v, want it to write; %s", op.name, tc.id, tc.writer, err, tc.why)
						}
						if after == before {
							t.Fatalf("%s(%s, %q) returned nil and left the row at %s; %s", op.name, tc.id, tc.writer, after, tc.why)
						}
						return
					}
					if !errors.Is(err, tc.want) {
						t.Fatalf("%s(%s, %q) = %v, want %v; %s", op.name, tc.id, tc.writer, err, tc.want, tc.why)
					}
					if after != before {
						t.Fatalf("%s(%s, %q) refused with %v and wrote anyway: %s became %s; %s", op.name, tc.id, tc.writer, err, before, after, tc.why)
					}
				})
			}
		})
	}
}

// The memory half of the table, in `go test ./store/...` with no tag.
func TestMemoryWriteOwnership(t *testing.T) {
	m := NewMemory()
	runWriteOwnership(t, m, func(id, name string, ir json.RawMessage) { m.Seed(id, name, ir) })
}
