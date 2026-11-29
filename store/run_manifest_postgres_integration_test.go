//go:build pg_integration

// Real-Postgres integration test for the runs.manifest column.
//
// The memory store round-trips a Go struct trivially, so it cannot catch the two
// things that actually break here: a column missing from runColumns, and a scan
// order that silently shifts every field after it. Only a real Postgres with the
// embedded migrations applied as in production can. This stands one up (reusing
// startPostgres from postgres_integration_test.go), writes a run with no
// manifest, sets one, and checks the columns either side survive.
//
// Gated behind the pg_integration build tag (needs docker), so excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunManifestIntegration -v
package store

import (
	"strings"
	"testing"
	"time"
)

func TestPostgresRunManifestIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()

	// An existing row must read back as empty, not NULL-scan into a string.
	id, err := p.CreateRun(Run{
		OwnerID: owner, WorkflowID: "wf-manifest", Phase: "SUCCEEDED",
		Source: "manual", ActorID: "u-1", RootCauseNode: "extract", Test: true,
		CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	got, err := p.GetRun(id, owner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Manifest != "" {
		t.Fatalf("a run created without one has manifest %q, want empty", got.Manifest)
	}
	// The migration case: an existing row reads back with no hash.
	if got.IRHash != "" {
		t.Fatalf("a run created without one has ir_hash %q, want empty", got.IRHash)
	}

	manifest := "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nspec:\n  entrypoint: main\n"
	irHash := "3f786850e387550fdab836ed7e6dc881de23001b"
	if err := p.SetRunManifest(id, owner, manifest, irHash); err != nil {
		t.Fatalf("SetRunManifest: %v", err)
	}
	got, err = p.GetRun(id, owner)
	if err != nil {
		t.Fatalf("GetRun after set: %v", err)
	}
	if got.Manifest != manifest {
		t.Fatalf("manifest = %q, want %q", got.Manifest, manifest)
	}
	if got.IRHash != irHash {
		t.Fatalf("ir_hash = %q, want %q", got.IRHash, irHash)
	}
	// The neighbours of the new column, to catch a shifted scan.
	if got.Source != "manual" || got.ActorID != "u-1" || got.RootCauseNode != "extract" || !got.Test {
		t.Fatalf("a column either side of manifest was corrupted: %+v", got)
	}

	// Another owner may neither read nor overwrite it.
	other, _ := newID()
	if err := p.SetRunManifest(id, other, "hostile", "deadbeef"); err != ErrNotFound {
		t.Fatalf("cross-tenant SetRunManifest err = %v, want ErrNotFound", err)
	}
	got, _ = p.GetRun(id, owner)
	if got.Manifest != manifest {
		t.Fatalf("cross-tenant write landed: %q", got.Manifest)
	}

	// Past ~2KB Postgres stores the value out of line, where truncation would show.
	big := manifest + strings.Repeat("# padding to force out-of-line storage\n", 500)
	if err := p.SetRunManifest(id, owner, big, irHash); err != nil {
		t.Fatalf("SetRunManifest big: %v", err)
	}
	got, _ = p.GetRun(id, owner)
	if got.Manifest != big {
		t.Fatalf("large manifest round-trip lost bytes: got %d, want %d", len(got.Manifest), len(big))
	}

	if err := p.SetRunManifest("no-such-run", owner, manifest, irHash); err != ErrNotFound {
		t.Fatalf("SetRunManifest on a missing run = %v, want ErrNotFound", err)
	}
}
