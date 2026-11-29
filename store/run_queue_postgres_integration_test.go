//go:build pg_integration

// Real-Postgres integration test for the smart queue's run columns and queries.
//
// The memory store round-trips a Go struct trivially, so it cannot catch a missing
// team_ids or dispatched_at column, a wrong scan order, a claim that is not really
// a compare-and-swap, or a COALESCE(dispatched_at, created_at) that never made it
// into the stuck-run sweep. Only a real Postgres with the embedded migrations
// applied as in production can.
//
// Gated behind the pg_integration build tag (needs docker), so excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunQueueIntegration -v
package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestPostgresRunQueueIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	other, _ := newID()
	wf := "wf-queue"
	now := time.Now()

	// Inserted newest first so the ordering below cannot come from insertion order.
	newest, err := p.CreateRun(Run{
		OwnerID: owner, WorkflowID: wf, Phase: PhaseQueued, ArgoNamespace: "argo",
		TeamIDs: []string{"team-a", "team-b"}, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateRun newest: %v", err)
	}
	oldest, err := p.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: PhaseQueued, CreatedAt: now.Add(-time.Hour)})
	if err != nil {
		t.Fatalf("CreateRun oldest: %v", err)
	}
	if _, err := p.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: "RUNNING", CommandID: "cmd-running", CreatedAt: now}); err != nil {
		t.Fatalf("CreateRun running: %v", err)
	}
	if _, err := p.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: now}); err != nil {
		t.Fatalf("CreateRun succeeded: %v", err)
	}

	// team_ids round-trips, which is what lets a held run still resolve a team-visible template.
	got, err := p.GetRun(newest, owner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if len(got.TeamIDs) != 2 || got.TeamIDs[0] != "team-a" || got.TeamIDs[1] != "team-b" {
		t.Fatalf("TeamIDs = %v, want [team-a team-b]", got.TeamIDs)
	}
	if got.DispatchedAt != nil {
		t.Fatal("a queued run has a dispatch time")
	}

	// The order is read out of the rows, oldest first.
	waiting, err := p.ListQueuedRuns()
	if err != nil {
		t.Fatalf("ListQueuedRuns: %v", err)
	}
	if len(waiting) != 2 || waiting[0].ID != oldest || waiting[1].ID != newest {
		t.Fatalf("ListQueuedRuns = %v, want [%s %s]", waiting, oldest, newest)
	}

	// The claim is a compare-and-swap, and it is owner-scoped.
	at := now.Add(time.Minute).Truncate(time.Microsecond)
	claimed, err := p.ClaimQueuedRun(oldest, owner, "cmd-1", at, RunDispatch{})
	if err != nil {
		t.Fatalf("ClaimQueuedRun: %v", err)
	}
	if claimed.Phase != "PENDING" || claimed.CommandID != "cmd-1" {
		t.Fatalf("claimed = phase %q command %q, want PENDING/cmd-1", claimed.Phase, claimed.CommandID)
	}
	if claimed.DispatchedAt == nil || !claimed.DispatchedAt.Equal(at) {
		t.Fatalf("DispatchedAt = %v, want %v", claimed.DispatchedAt, at)
	}
	if _, err := p.ClaimQueuedRun(oldest, owner, "cmd-2", at, RunDispatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second claim err = %v, want ErrNotFound", err)
	}
	if _, err := p.ClaimQueuedRun(newest, other, "cmd-3", at, RunDispatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner claim err = %v, want ErrNotFound", err)
	}

	// The released run is aged from when it was sent, not from when it was queued an hour ago.
	stuck, err := p.StuckPendingRuns(now.Add(-15 * time.Minute))
	if err != nil {
		t.Fatalf("StuckPendingRuns: %v", err)
	}
	for _, r := range stuck {
		if r.ID == oldest {
			t.Fatal("a run dispatched a minute ago was swept as stuck; it was aged from when it was queued")
		}
	}

	// The health totals describe what ran: the waiting run is out of them, and counted on its own.
	health, err := p.WorkflowsHealth(owner, now.Add(-2*time.Hour), now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("WorkflowsHealth: %v", err)
	}
	if len(health) != 1 {
		t.Fatalf("WorkflowsHealth rows = %d, want 1", len(health))
	}
	if health[0].Total != 3 || health[0].Running != 2 || health[0].Succeeded != 1 || health[0].Queued != 1 {
		t.Fatalf("health = %+v, want total 3 running 2 succeeded 1 queued 1", health[0])
	}

	// Cancel reaches a waiting run and nothing else.
	if err := p.DeleteQueuedRun(newest, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner delete err = %v, want ErrNotFound", err)
	}
	if err := p.DeleteQueuedRun(oldest, owner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete of a dispatched run err = %v, want ErrNotFound", err)
	}
	if err := p.DeleteQueuedRun(newest, owner); err != nil {
		t.Fatalf("DeleteQueuedRun: %v", err)
	}
	if _, err := p.GetRun(newest, owner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancelled run still readable, err = %v", err)
	}
}

// TestPostgresRunPlacementIntegration covers what the memory store cannot: that
// the placement column exists and round-trips, that a claim really rewrites the
// cluster a run is going to, that the cluster count reaches an owner's adopted
// runs and stops at the next owner's, and that the last ranking is found by a
// jsonb predicate rather than by decoding every row.
func TestPostgresRunPlacementIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	now := time.Now()
	prod := RunTarget{ConnectorID: "conn-prod", ArgoInstanceID: "inst-1", Namespace: "argo"}
	staging := RunTarget{ConnectorID: "conn-staging", ArgoInstanceID: "inst-1", Namespace: "argo"}

	// A run with no ranking leaves the column NULL and finds no last ranking.
	if _, err := p.CreateRun(Run{OwnerID: owner, Phase: "RUNNING", CreatedAt: now.Add(-time.Hour)}); err != nil {
		t.Fatalf("CreateRun unranked: %v", err)
	}
	if last, err := p.LastRankedTargets(owner); err != nil || last != nil {
		t.Fatalf("LastRankedTargets = %v err=%v, want nil", last, err)
	}

	raw, err := json.Marshal(RunPlacement{Ranked: []RunTarget{prod, staging}})
	if err != nil {
		t.Fatal(err)
	}
	queued, err := p.CreateRun(Run{
		OwnerID: owner, Phase: PhaseQueued, ConnectorID: prod.ConnectorID,
		ArgoInstanceID: prod.ArgoInstanceID, ArgoNamespace: prod.Namespace,
		Placement: raw, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateRun queued: %v", err)
	}
	got, err := p.GetRun(queued, owner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r := DecodePlacement(got.Placement).Ranked; len(r) != 2 || r[0] != prod || r[1] != staging {
		t.Fatalf("ranking round-tripped as %v, want [prod staging]", r)
	}

	// The claim moves the run onto its second choice and records why in one statement.
	chosen, err := json.Marshal(RunPlacement{
		Ranked: []RunTarget{prod, staging}, Choice: 2,
		Skipped: []RunPlacementSkip{{RunTarget: prod, Reason: "full"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := p.ClaimQueuedRun(queued, owner, "cmd-1", now, RunDispatch{
		ConnectorID: staging.ConnectorID, ArgoInstanceID: staging.ArgoInstanceID,
		Namespace: staging.Namespace, Placement: chosen,
	})
	if err != nil {
		t.Fatalf("ClaimQueuedRun: %v", err)
	}
	if claimed.ConnectorID != staging.ConnectorID || claimed.ArgoNamespace != staging.Namespace {
		t.Fatalf("claimed onto %s/%s, want staging/argo", claimed.ConnectorID, claimed.ArgoNamespace)
	}
	place := DecodePlacement(claimed.Placement)
	if place.Choice != 2 || len(place.Skipped) != 1 || place.Skipped[0].Reason != "full" {
		t.Fatalf("placement = %+v, want the second choice with prod skipped as full", place)
	}

	// The newest run carrying a ranking is the one the picker opens on.
	if last, err := p.LastRankedTargets(owner); err != nil || len(last) != 2 || last[0] != prod {
		t.Fatalf("LastRankedTargets = %v err=%v, want [prod staging]", last, err)
	}
}
