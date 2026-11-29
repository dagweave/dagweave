//go:build pg_integration

// Real-Postgres round-trip for the source registry. The memory store keeps a Source
// struct in a map and never exercises the real columns or the schema migration, so a
// column-type or bind mistake would pass `make check`. This test opens the store
// against a real postgres:18 (migrated exactly as in production) and asserts a
// source round-trips through the sources table, that owner-scoping holds, and that the
// unscoped by-id read works.
//
// Gated behind the pg_integration build tag (needs docker), excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresSourceStoreIntegration -v
//
// It reuses startPostgres from postgres_integration_test.go (same package).
package store

import (
	"errors"
	"testing"
)

func TestPostgresSourceStoreIntegration(t *testing.T) {
	p := startPostgres(t)

	in := Source{
		OwnerID:     "alice",
		ConnectorID: "conn-1",
		Name:        "prod orders DB",
		Type:        SourceTypePostgres,
	}

	id, err := p.CreateSource(in)
	if err != nil {
		t.Fatalf("CreateSource: %v", err)
	}

	got, err := p.GetSource(id, "alice")
	if err != nil {
		t.Fatalf("GetSource: %v", err)
	}
	if got.Name != in.Name || got.Type != in.Type || got.ConnectorID != in.ConnectorID {
		t.Fatalf("scalar fields did not round-trip: %+v", got)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("created_at should be set by the DB default")
	}

	// Owner-scoping: a different owner gets a uniform miss.
	if _, err := p.GetSource(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner GetSource: want ErrNotFound, got %v", err)
	}

	// List is owner-scoped and newest-first.
	if list, _ := p.ListSources("alice"); len(list) != 1 {
		t.Fatalf("ListSources(alice): want 1, got %d", len(list))
	}
	if list, _ := p.ListSources("bob"); len(list) != 0 {
		t.Fatalf("ListSources(bob): want 0, got %d", len(list))
	}

	// The unscoped by-id read (backs the read path after REST authorizes).
	byID, err := p.GetSourceByID(id)
	if err != nil || byID.OwnerID != "alice" {
		t.Fatalf("GetSourceByID: %+v, err=%v", byID, err)
	}

	// Delete is owner-scoped: a non-owner cannot remove it, the owner can.
	if err := p.DeleteSource(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner DeleteSource: want ErrNotFound, got %v", err)
	}
	if err := p.DeleteSource(id, "alice"); err != nil {
		t.Fatalf("DeleteSource: %v", err)
	}
	if _, err := p.GetSourceByID(id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: want ErrNotFound, got %v", err)
	}
}
