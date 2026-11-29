//go:build pg_integration

// Real-Postgres round-trip for dispatch scopes and the trigger column that carries
// a trigger's own authorization. The memory store keeps structs in a map, so it
// never runs the UNIQUE constraint, the ON CONFLICT ... RETURNING that makes
// EnsureDispatchScope idempotent, or the triggers migration, and a mis-mapped
// column in an authorization table is a security bug.
//
// Gated behind the pg_integration build tag (needs docker), excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresDispatchScope -v
//
// It reuses startPostgres from postgres_integration_test.go (same package).
package store

import (
	"errors"
	"testing"
)

func TestPostgresDispatchScopeIntegration(t *testing.T) {
	p := startPostgres(t)

	in := DispatchScope{OwnerID: "acme", ConnectorID: "conn-1", ArgoInstanceID: "inst-1", Namespace: "prod"}
	first, err := p.EnsureDispatchScope(in)
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	if first.ID == "" || first.Namespace != "prod" || first.ConnectorID != "conn-1" {
		t.Fatalf("scope did not round-trip: %+v", first)
	}

	// Granting twice on the same target must reuse the id, or an earlier grant is orphaned.
	again, err := p.EnsureDispatchScope(in)
	if err != nil {
		t.Fatalf("EnsureDispatchScope (second): %v", err)
	}
	if again.ID != first.ID {
		t.Fatalf("second Ensure minted a new id %q, want the existing %q", again.ID, first.ID)
	}

	// A different namespace on the same connector is a different scope.
	other, err := p.EnsureDispatchScope(DispatchScope{OwnerID: "acme", ConnectorID: "conn-1", ArgoInstanceID: "inst-1", Namespace: "staging"})
	if err != nil {
		t.Fatalf("EnsureDispatchScope (staging): %v", err)
	}
	if other.ID == first.ID {
		t.Fatal("prod and staging collapsed onto one scope id")
	}

	found, err := p.FindDispatchScope("acme", "conn-1", "inst-1", "prod")
	if err != nil || found.ID != first.ID {
		t.Fatalf("FindDispatchScope = %+v, %v; want the prod scope", found, err)
	}
	// Another team's identical target must not resolve to this row.
	if _, err := p.FindDispatchScope("other", "conn-1", "inst-1", "prod"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FindDispatchScope across owners = %v, want ErrNotFound", err)
	}
	if _, err := p.GetDispatchScope(first.ID, "other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetDispatchScope across owners = %v, want ErrNotFound", err)
	}

	list, err := p.ListDispatchScopes("acme")
	if err != nil || len(list) != 2 {
		t.Fatalf("ListDispatchScopes = %d rows, %v; want 2", len(list), err)
	}

	if err := p.DeleteDispatchScope(first.ID, "acme"); err != nil {
		t.Fatalf("DeleteDispatchScope: %v", err)
	}
	if _, err := p.GetDispatchScope(first.ID, "acme"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetDispatchScope after delete = %v, want ErrNotFound", err)
	}
}

// The trigger column: it round-trips, an update rewrites it, and a pre-scoping row reads back empty.
func TestPostgresTriggerDispatchScopeColumn(t *testing.T) {
	p := startPostgres(t)

	id, err := p.CreateTrigger(Trigger{
		OwnerID: "acme", WorkflowID: "wf-1", ConnectorID: "conn-1",
		Namespace: "prod", ArgoInstanceID: "inst-1", Type: TriggerTypeCron,
		Enabled: true, CronSpec: "* * * * *", DispatchScopeID: "scope-abc",
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	got, err := p.GetTrigger(id, "acme")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if got.DispatchScopeID != "scope-abc" {
		t.Fatalf("DispatchScopeID = %q, want scope-abc", got.DispatchScopeID)
	}

	// Moving the trigger rewrites the scope, so a stale authorization cannot ride along.
	got.Namespace = "staging"
	got.DispatchScopeID = "scope-def"
	if err := p.UpdateTrigger(got); err != nil {
		t.Fatalf("UpdateTrigger: %v", err)
	}
	after, err := p.GetTrigger(id, "acme")
	if err != nil {
		t.Fatalf("GetTrigger after update: %v", err)
	}
	if after.DispatchScopeID != "scope-def" || after.Namespace != "staging" {
		t.Fatalf("after update = (%q, %q), want (scope-def, staging)", after.DispatchScopeID, after.Namespace)
	}

	// A trigger saved before scoping existed: the column default is what it reads back as.
	plain, err := p.CreateTrigger(Trigger{
		OwnerID: "acme", WorkflowID: "wf-1", ConnectorID: "conn-1",
		Namespace: "prod", ArgoInstanceID: "inst-1", Type: TriggerTypeWebhook,
	})
	if err != nil {
		t.Fatalf("CreateTrigger (unscoped): %v", err)
	}
	old, err := p.GetTrigger(plain, "acme")
	if err != nil {
		t.Fatalf("GetTrigger (unscoped): %v", err)
	}
	if old.DispatchScopeID != "" {
		t.Fatalf("a trigger with no scope read back %q, want the empty default", old.DispatchScopeID)
	}
}
