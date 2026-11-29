// One table over the distinct locations an owner's runs are in, driven over both
// stores. The template GC reads this instead of every run, so the failure that
// matters is a location the set does not contain: the GC then believes a target is
// idle and deletes a WorkflowTemplate a live run is still submitting against.
// A duplicate location is harmless and a missing one is not, so the expectations
// below are exact rather than a subset, and the premise ahead of them fails if the
// fixture stops being one that can tell a deduplicated answer from a raw one.
package store

import (
	"reflect"
	"testing"
	"time"
)

// The fixture is 13 rows for alice on 9 distinct locations, plus mallory's row on a
// location alice also has. Every column of the DISTINCT key is exercised by two
// rows that agree on the other three, so dropping any one of the four merges two
// locations that have to stay apart.
func runRunLocations(t *testing.T, s RunStore) {
	t.Helper()
	const owner, other = "alice", "mallory"
	at := time.Date(2026, 8, 8, 9, 0, 0, 0, time.UTC)

	type seed struct {
		owner    string
		instance string
		ns       string
		phase    string
		adopted  bool
	}
	seeds := []seed{
		// Three identical PENDING runs on one target: what the DISTINCT collapses.
		{owner, "inst-1", "argo", "PENDING", false},
		{owner, "inst-1", "argo", "PENDING", false},
		{owner, "inst-1", "argo", "PENDING", false},
		// Drop `phase` from the key and this merges with the live rows above.
		{owner, "inst-1", "argo", "SUCCEEDED", false},
		// Drop `adopted` and a run dagweave never sent starts sparing templates.
		{owner, "inst-1", "argo", "RUNNING", true},
		{owner, "inst-1", "argo", "RUNNING", true},
		// Drop `argo_namespace` and this target inherits the first one's PENDING run.
		{owner, "inst-1", "argo-staging", "SUCCEEDED", false},
		{owner, "inst-1", "argo-staging", "FAILED", false},
		{owner, "inst-1", "argo-staging", "ERROR", false},
		// Drop `argo_instance_id` and this collapses into inst-1/argo.
		{owner, "inst-2", "argo", "RUNNING", false},
		// Bytewise a fourth phase on inst-1/argo; only the caller's fold reads it as terminal.
		{owner, "inst-1", "argo", "Succeeded", false},
		// A run dagweave is holding has no cluster identity, and the empty target is a location.
		{owner, "", "", PhaseQueued, false},
		{owner, "", "", PhaseQueued, false},
		// The owner filter, on a location alice holds too.
		{other, "inst-1", "argo", "PENDING", false},
	}
	for i, sd := range seeds {
		if _, err := s.CreateRun(Run{
			OwnerID:        sd.owner,
			ConnectorID:    "conn-1",
			ArgoInstanceID: sd.instance,
			ArgoNamespace:  sd.ns,
			ArgoUID:        string(rune('a' + i)),
			Phase:          sd.phase,
			Adopted:        sd.adopted,
			CreatedAt:      at.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("CreateRun %d: %v", i, err)
		}
	}

	// Fatal and ahead of the assertions: one run per location and a store that deduplicates nothing passes them all.
	rows, err := s.ListRuns(owner)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(rows) != 13 {
		t.Fatalf("the fixture put %d rows in for %s, want 13; with a row per location nothing here can tell a DISTINCT from a table scan", len(rows), owner)
	}

	want := []RunLocation{
		{ArgoInstanceID: "", ArgoNamespace: "", Phase: PhaseQueued},
		{ArgoInstanceID: "inst-1", ArgoNamespace: "argo", Phase: "PENDING"},
		{ArgoInstanceID: "inst-1", ArgoNamespace: "argo", Phase: "RUNNING", Adopted: true},
		{ArgoInstanceID: "inst-1", ArgoNamespace: "argo", Phase: "SUCCEEDED"},
		{ArgoInstanceID: "inst-1", ArgoNamespace: "argo", Phase: "Succeeded"},
		{ArgoInstanceID: "inst-1", ArgoNamespace: "argo-staging", Phase: "ERROR"},
		{ArgoInstanceID: "inst-1", ArgoNamespace: "argo-staging", Phase: "FAILED"},
		{ArgoInstanceID: "inst-1", ArgoNamespace: "argo-staging", Phase: "SUCCEEDED"},
		{ArgoInstanceID: "inst-2", ArgoNamespace: "argo", Phase: "RUNNING"},
	}

	got, err := s.ListRunLocations(owner)
	if err != nil {
		t.Fatalf("ListRunLocations: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListRunLocations(%q) =\n  %+v\nwant\n  %+v\nthe GC spares a target that appears here and reclaims one that does not, so a missing row is a WorkflowTemplate deleted out from under a live run",
			owner, got, want)
	}

	// The other owner sees their own row and only their own row.
	theirs, err := s.ListRunLocations(other)
	if err != nil {
		t.Fatalf("ListRunLocations(%q): %v", other, err)
	}
	wantTheirs := []RunLocation{{ArgoInstanceID: "inst-1", ArgoNamespace: "argo", Phase: "PENDING"}}
	if !reflect.DeepEqual(theirs, wantTheirs) {
		t.Fatalf("ListRunLocations(%q) = %+v, want %+v; one tenant's runs must not decide what another tenant's GC keeps", other, theirs, wantTheirs)
	}

	// An owner with no runs gets an empty set, not every location in the table.
	if none, err := s.ListRunLocations("nobody"); err != nil || len(none) != 0 {
		t.Fatalf("ListRunLocations(\"nobody\") = %+v, %v; want no locations and no error", none, err)
	}
}

// The memory half of the table, in `go test ./store/` with no tag.
func TestMemoryRunLocations(t *testing.T) {
	runRunLocations(t, NewMemory())
}
