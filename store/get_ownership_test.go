// One table for Store.Get's cross-owner clause, driven over both implementations.
// Memory compares owners after the map read and Postgres spells the same rule as a
// WHERE clause, so they can drift; the api suite runs on memory only, which is what
// would let a widened predicate on the SQL side ship green through everything but a
// docker-gated suite. The match is exact: a row with an empty owner is nobody's.
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

// getStore is the pair of methods the table needs; Seed is passed separately
// because Memory's returns nothing and Postgres's returns an error.
type getStore interface {
	Create(ir json.RawMessage, name, folder, ownerID string) (string, error)
	Get(id, ownerID string) (json.RawMessage, error)
}

// compactJSON normalises a read so Postgres's reserialised jsonb compares to Memory's bytes.
func compactJSON(t *testing.T, raw []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("Get returned something that is not JSON (%q): %v", raw, err)
	}
	return buf.String()
}

func runGetOwnership(t *testing.T, s getStore, seed func(id, name string, ir json.RawMessage)) {
	t.Helper()
	const exampleID = "ex-get"
	aliceRow, err := s.Create(json.RawMessage(`{"a":1}`), "wf", "", "alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	seed(exampleID, "example", json.RawMessage(`{"x":1}`))

	// Fatal, and first: every refusal below is the owner clause only if this read works.
	own, err := s.Get(aliceRow, "alice")
	if err != nil {
		t.Fatalf("owner cannot read her own workflow, so nothing below proves anything: %v", err)
	}
	if got := compactJSON(t, own); got != `{"a":1}` {
		t.Fatalf("owner read back %s, want the stored IR", got)
	}

	for _, tc := range []struct {
		name   string
		id     string
		reader string
		want   error
		why    string
	}{
		{"another owner is refused", aliceRow, "bob",
			ErrNotFound, "this clause is the only thing between a held id and another tenant's IR"},
		{"a missing id answers the same", "no-such-id", "bob",
			ErrNotFound, "a refusal that differs from not-found makes ownership probeable by id"},
		{"the auth-off caller is not every owner", aliceRow, GlobalOwner,
			ErrNotFound, "GlobalOwner is who a caller is when auth is off, not a reader of every tenant's rows"},
		{"an empty-owner row is nobody's", exampleID, "alice",
			ErrNotFound, "a row with no owner read by every team is how the bundled examples showed up in each team's Runs page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Get(tc.id, tc.reader)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("Get(%s, %q) = %v, want it to read; %s", tc.id, tc.reader, err, tc.why)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Get(%s, %q) = %v, want %v; %s", tc.id, tc.reader, err, tc.want, tc.why)
			}
		})
	}
}

// The memory half of the table, in `go test ./store/...` with no tag.
func TestMemoryGetOwnership(t *testing.T) {
	m := NewMemory()
	runGetOwnership(t, m, func(id, name string, ir json.RawMessage) { m.Seed(id, name, ir) })
}
