//go:build pg_integration

// Real-Postgres round-trip for the ephemeral-namespace ledger.
//
// The memory implementation shares no code with the SQL, so it proves none of what
// the SQL decides, and each subtest below takes one of those decisions. The
// RETURNING list feeds a twelve-destination Scan in the order the column const
// declares, so a drifted column breaks it. pgx.ErrNoRows has to become
// ErrNotFound, and a zero RowsAffected too, or a caller cannot tell a missing row
// from a broken query. The run lookup's inequality guard stops an empty
// run id matching every per-group row the owner has. The sweep's filter is the
// only thing between a namespace nobody is watching and a cluster that keeps it
// forever, and it is unscoped. The delete CASE stamps deleted_at once
// and only for that state. And owner_id sits on every read and write, because a
// ledger that hands one team's namespace to another points a dispatch at it.
//
// Gated behind the pg_integration build tag (needs docker), excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresEphemeralNamespace -count=1 -v
//
// It reuses startPostgres from postgres_integration_test.go (same package), which
// binds a fixed host port, so the subtests share one container and do not race
// each other's teardown for it.
package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// freshLedger empties the table so a subtest sees only its own rows.
func freshLedger(t *testing.T, p *Postgres) {
	t.Helper()
	if _, err := p.pool.Exec(context.Background(), `TRUNCATE ephemeral_namespaces`); err != nil {
		t.Fatalf("truncate ephemeral_namespaces: %v", err)
	}
}

// mkNS inserts one ledger row and fails the test if the insert does.
func mkNS(t *testing.T, p *Postgres, ns EphemeralNamespace) EphemeralNamespace {
	t.Helper()
	out, err := p.CreateEphemeralNamespace(ns)
	if err != nil {
		t.Fatalf("CreateEphemeralNamespace(%s): %v", ns.ID, err)
	}
	return out
}

func TestPostgresEphemeralNamespaceStoreIntegration(t *testing.T) {
	p := startPostgres(t)

	// Every string differs, so a transposed column pair lands somewhere visible.
	t.Run("create and read scan the column list in order", func(t *testing.T) {
		freshLedger(t, p)
		expires := time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond)

		perRun := mkNS(t, p, EphemeralNamespace{
			ID: "ns-run", OwnerID: "owner-run", ConnectorID: "conn-run", ArgoInstanceID: "inst-run",
			Name: "name-run", RunID: "the-run", Mode: EphemeralNSPerRun, State: EphemeralNSReady,
			ExpiresAt: expires,
		})
		want := EphemeralNamespace{
			ID: "ns-run", OwnerID: "owner-run", ConnectorID: "conn-run", ArgoInstanceID: "inst-run",
			Name: "name-run", RunID: "the-run", GroupID: "", Mode: EphemeralNSPerRun, State: EphemeralNSReady,
		}
		assertNSFields(t, "CreateEphemeralNamespace RETURNING", perRun, want)
		if !perRun.ExpiresAt.Equal(expires) {
			t.Errorf("ExpiresAt = %s, want %s", perRun.ExpiresAt, expires)
		}
		if perRun.CreatedAt.IsZero() {
			t.Error("CreatedAt did not come back from the column default")
		}
		if perRun.DeletedAt != nil {
			t.Errorf("DeletedAt = %v on a fresh row, want nil", perRun.DeletedAt)
		}

		// The group row swaps which of run_id/group_id is empty, covering that pair too.
		perGroup := mkNS(t, p, EphemeralNamespace{
			ID: "ns-group", OwnerID: "owner-group", ConnectorID: "conn-group", ArgoInstanceID: "inst-group",
			Name: "name-group", GroupID: "the-group", Mode: EphemeralNSPerGroup, ExpiresAt: expires,
		})
		assertNSFields(t, "per-group RETURNING", perGroup, EphemeralNamespace{
			ID: "ns-group", OwnerID: "owner-group", ConnectorID: "conn-group", ArgoInstanceID: "inst-group",
			Name: "name-group", RunID: "", GroupID: "the-group", Mode: EphemeralNSPerGroup,
			State: EphemeralNSCreating, // the default the store fills in
		})

		// Reading it back scans the same list through two more queries.
		got, err := p.GetEphemeralNamespaceByName("owner-run", "name-run")
		if err != nil {
			t.Fatalf("GetEphemeralNamespaceByName: %v", err)
		}
		assertNSFields(t, "GetEphemeralNamespaceByName", got, want)

		found, err := p.FindEphemeralNamespaceForRun("owner-run", "the-run")
		if err != nil {
			t.Fatalf("FindEphemeralNamespaceForRun: %v", err)
		}
		assertNSFields(t, "FindEphemeralNamespaceForRun", found, want)

		// An id the caller did not supply is minted rather than left empty.
		minted := mkNS(t, p, EphemeralNamespace{
			OwnerID: "owner-run", Name: "name-minted", GroupID: "g", Mode: EphemeralNSPerGroup, ExpiresAt: expires,
		})
		if minted.ID == "" {
			t.Error("CreateEphemeralNamespace returned an empty id")
		}
	})

	// Reading another team's namespace by name is how a dispatch ends up pointed at it.
	t.Run("every owner-scoped method refuses another owner", func(t *testing.T) {
		freshLedger(t, p)
		mkNS(t, p, EphemeralNamespace{
			ID: "ns-acme", OwnerID: "acme", Name: "shared-name", RunID: "run-1",
			Mode: EphemeralNSPerRun, State: EphemeralNSReady, ExpiresAt: time.Now().Add(time.Hour),
		})

		if _, err := p.GetEphemeralNamespaceByName("other", "shared-name"); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetEphemeralNamespaceByName across owners = %v, want ErrNotFound", err)
		}
		if _, err := p.GetEphemeralNamespaceByName("acme", "no-such-name"); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetEphemeralNamespaceByName unknown name = %v, want ErrNotFound", err)
		}
		if _, err := p.FindEphemeralNamespaceForRun("other", "run-1"); !errors.Is(err, ErrNotFound) {
			t.Errorf("FindEphemeralNamespaceForRun across owners = %v, want ErrNotFound", err)
		}
		if _, err := p.FindEphemeralNamespaceForRun("acme", "no-such-run"); !errors.Is(err, ErrNotFound) {
			t.Errorf("FindEphemeralNamespaceForRun unknown run = %v, want ErrNotFound", err)
		}

		// The update is the one that maps a zero RowsAffected onto ErrNotFound.
		if err := p.SetEphemeralNamespaceState("ns-acme", "other", EphemeralNSDeleted); !errors.Is(err, ErrNotFound) {
			t.Errorf("SetEphemeralNamespaceState across owners = %v, want ErrNotFound", err)
		}
		if err := p.SetEphemeralNamespaceState("no-such-id", "acme", EphemeralNSDeleted); !errors.Is(err, ErrNotFound) {
			t.Errorf("SetEphemeralNamespaceState unknown id = %v, want ErrNotFound", err)
		}
		after, err := p.GetEphemeralNamespaceByName("acme", "shared-name")
		if err != nil {
			t.Fatalf("GetEphemeralNamespaceByName: %v", err)
		}
		if after.State != EphemeralNSReady || after.DeletedAt != nil {
			t.Errorf("the refused update still landed: state %q, deletedAt %v", after.State, after.DeletedAt)
		}
	})

	// Drop the inequality guard and the equality predicate matches every group row.
	t.Run("an empty run id matches no per-group row", func(t *testing.T) {
		freshLedger(t, p)
		mkNS(t, p, EphemeralNamespace{
			ID: "ns-grp", OwnerID: "acme", Name: "team-ns", GroupID: "grp-1",
			Mode: EphemeralNSPerGroup, State: EphemeralNSReady, ExpiresAt: time.Now().Add(time.Hour),
		})

		got, err := p.FindEphemeralNamespaceForRun("acme", "")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("FindEphemeralNamespaceForRun with an empty run id = (%+v, %v), want ErrNotFound", got, err)
		}
	})

	// Four rows, one per corner of the state-and-deadline filter, across two owners.
	t.Run("the sweep sees every owner's open overdue rows and nothing else", func(t *testing.T) {
		freshLedger(t, p)
		cutoff := time.Now()
		past := cutoff.Add(-time.Hour)
		future := cutoff.Add(time.Hour)

		mkNS(t, p, EphemeralNamespace{ID: "open-acme", OwnerID: "acme", Name: "a", GroupID: "g",
			Mode: EphemeralNSPerGroup, State: EphemeralNSReady, ExpiresAt: past})
		mkNS(t, p, EphemeralNamespace{ID: "open-other", OwnerID: "other", Name: "b", GroupID: "g",
			Mode: EphemeralNSPerGroup, State: EphemeralNSDeleting, ExpiresAt: past})
		mkNS(t, p, EphemeralNamespace{ID: "not-yet", OwnerID: "acme", Name: "c", GroupID: "g",
			Mode: EphemeralNSPerGroup, State: EphemeralNSReady, ExpiresAt: future})
		mkNS(t, p, EphemeralNamespace{ID: "already-gone", OwnerID: "acme", Name: "d", GroupID: "g",
			Mode: EphemeralNSPerGroup, State: EphemeralNSDeleted, ExpiresAt: past})

		open, err := p.ListOpenEphemeralNamespaces(cutoff)
		if err != nil {
			t.Fatalf("ListOpenEphemeralNamespaces: %v", err)
		}
		ids := map[string]bool{}
		for _, ns := range open {
			ids[ns.ID] = true
		}
		// An owner-scoped sweep would miss open-other, the one nobody is watching.
		for _, want := range []string{"open-acme", "open-other"} {
			if !ids[want] {
				t.Errorf("sweep missed %s: got %v", want, ids)
			}
		}
		if ids["not-yet"] {
			t.Error("sweep picked up a namespace whose deadline has not passed")
		}
		if ids["already-gone"] {
			t.Error("sweep picked up a namespace the connector already confirmed gone")
		}
		if len(open) != 2 {
			t.Errorf("sweep returned %d rows, want exactly the 2 open overdue ones: %v", len(open), ids)
		}

		// Ordered by created_at, so the oldest leak is reconciled first.
		for i := 1; i < len(open); i++ {
			if open[i].CreatedAt.Before(open[i-1].CreatedAt) {
				t.Fatalf("sweep is not ordered by created_at: %s then %s", open[i-1].ID, open[i].ID)
			}
		}
	})

	// The states on the way to deleted must leave the column alone.
	t.Run("deleted_at is stamped once and only by the deleted state", func(t *testing.T) {
		freshLedger(t, p)
		ctx := context.Background()
		mkNS(t, p, EphemeralNamespace{ID: "ns-1", OwnerID: "acme", Name: "n", RunID: "run-1",
			Mode: EphemeralNSPerRun, ExpiresAt: time.Now().Add(time.Hour)})

		for _, state := range []string{EphemeralNSReady, EphemeralNSDeleting} {
			if err := p.SetEphemeralNamespaceState("ns-1", "acme", state); err != nil {
				t.Fatalf("SetEphemeralNamespaceState(%s): %v", state, err)
			}
			got, err := p.GetEphemeralNamespaceByName("acme", "n")
			if err != nil {
				t.Fatalf("GetEphemeralNamespaceByName after %s: %v", state, err)
			}
			if got.State != state {
				t.Errorf("state = %q after setting %q", got.State, state)
			}
			if got.DeletedAt != nil {
				t.Errorf("DeletedAt = %v after %s, want nil", got.DeletedAt, state)
			}
		}

		if err := p.SetEphemeralNamespaceState("ns-1", "acme", EphemeralNSDeleted); err != nil {
			t.Fatalf("SetEphemeralNamespaceState(deleted): %v", err)
		}
		deleted, err := p.GetEphemeralNamespaceByName("acme", "n")
		if err != nil {
			t.Fatalf("GetEphemeralNamespaceByName after delete: %v", err)
		}
		if deleted.State != EphemeralNSDeleted {
			t.Fatalf("state = %q, want %q", deleted.State, EphemeralNSDeleted)
		}
		if deleted.DeletedAt == nil {
			t.Fatal("DeletedAt was not stamped when the connector confirmed the namespace gone")
		}

		// COALESCE keeps the first stamp, so a retried confirmation does not move it.
		first := *deleted.DeletedAt
		if _, err := p.pool.Exec(ctx, `SELECT pg_sleep(0.01)`); err != nil {
			t.Fatalf("pg_sleep: %v", err)
		}
		if err := p.SetEphemeralNamespaceState("ns-1", "acme", EphemeralNSDeleted); err != nil {
			t.Fatalf("SetEphemeralNamespaceState(deleted, again): %v", err)
		}
		again, err := p.GetEphemeralNamespaceByName("acme", "n")
		if err != nil {
			t.Fatalf("GetEphemeralNamespaceByName after second delete: %v", err)
		}
		if again.DeletedAt == nil || !again.DeletedAt.Equal(first) {
			t.Errorf("DeletedAt moved from %s to %v on a repeated delete", first, again.DeletedAt)
		}
	})

	// Memory answers this one from map order, so it only means anything here.
	t.Run("a reused name resolves to the newest row", func(t *testing.T) {
		freshLedger(t, p)
		ctx := context.Background()
		expires := time.Now().Add(time.Hour)

		mkNS(t, p, EphemeralNamespace{ID: "old", OwnerID: "acme", Name: "reused", GroupID: "g",
			Mode: EphemeralNSPerGroup, State: EphemeralNSDeleted, ExpiresAt: expires})
		mkNS(t, p, EphemeralNamespace{ID: "new", OwnerID: "acme", Name: "reused", GroupID: "g",
			Mode: EphemeralNSPerGroup, State: EphemeralNSReady, ExpiresAt: expires})
		// Forced rather than trusting two now() defaults to differ.
		if _, err := p.pool.Exec(ctx,
			`UPDATE ephemeral_namespaces SET created_at = now() - interval '1 day' WHERE id = 'old'`); err != nil {
			t.Fatalf("age the old row: %v", err)
		}

		got, err := p.GetEphemeralNamespaceByName("acme", "reused")
		if err != nil {
			t.Fatalf("GetEphemeralNamespaceByName: %v", err)
		}
		if got.ID != "new" {
			t.Errorf("GetEphemeralNamespaceByName returned %q, want the newest row \"new\"", got.ID)
		}
	})
}

// assertNSFields compares every scanned string field, so a transposed column pair
// names itself instead of showing up as one opaque struct mismatch.
func assertNSFields(t *testing.T, what string, got, want EphemeralNamespace) {
	t.Helper()
	for _, f := range []struct {
		name string
		got  string
		want string
	}{
		{"ID", got.ID, want.ID},
		{"OwnerID", got.OwnerID, want.OwnerID},
		{"ConnectorID", got.ConnectorID, want.ConnectorID},
		{"ArgoInstanceID", got.ArgoInstanceID, want.ArgoInstanceID},
		{"Name", got.Name, want.Name},
		{"RunID", got.RunID, want.RunID},
		{"GroupID", got.GroupID, want.GroupID},
		{"Mode", got.Mode, want.Mode},
		{"State", got.State, want.State},
	} {
		if f.got != f.want {
			t.Errorf("%s: %s = %q, want %q", what, f.name, f.got, f.want)
		}
	}
}
