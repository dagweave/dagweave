//go:build pg_integration

// The workflow store's Postgres suite. It uses startPostgres's throwaway container and sits behind
// the pg_integration tag with the other container-backed suites.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestPostgresCreateGetUpdate(t *testing.T) {
	p := startPostgres(t)

	id, err := p.Create(json.RawMessage(`{"a":1}`), "first", "", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := p.Get(id, "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got) != `{"a": 1}` && string(got) != `{"a":1}` {
		t.Fatalf("Get returned %s", got)
	}

	if err := p.Update(id, "", json.RawMessage(`{"a":2}`), "second", ""); err != nil {
		t.Fatalf("Update: %v", err)
	}

	if err := p.Update("nope", "", json.RawMessage(`{}`), "x", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update missing: want ErrNotFound, got %v", err)
	}
	if _, err := p.Get("nope", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing: want ErrNotFound, got %v", err)
	}
}
func TestPostgresDelete(t *testing.T) {
	p := startPostgres(t)

	id, err := p.Create(json.RawMessage(`{"a":1}`), "wf", "", "alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Owner deletes it; a missing id then returns ErrNotFound.
	if err := p.Delete(id, "alice"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := p.Get(id, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete: want ErrNotFound, got %v", err)
	}
	if err := p.Delete(id, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete missing: want ErrNotFound, got %v", err)
	}
}

// The SQL half of the shared table in get_ownership_test.go, which is the only
// place the rule is written down; this side of it runs behind pg_integration.
func TestPostgresGetOwnership(t *testing.T) {
	p := startPostgres(t)
	runGetOwnership(t, p, func(id, name string, ir json.RawMessage) {
		if err := p.Seed(id, name, ir); err != nil {
			t.Fatalf("Seed: %v", err)
		}
	})
}

// The SQL half of the shared table in write_ownership_test.go, which is the only
// place the exact-owner rule on the three writes is written down.
func TestPostgresWriteOwnership(t *testing.T) {
	p := startPostgres(t)
	runWriteOwnership(t, p, func(id, name string, ir json.RawMessage) {
		if err := p.Seed(id, name, ir); err != nil {
			t.Fatalf("Seed: %v", err)
		}
	})
}

// The SQL half of the shared table in audit_scope_test.go, which is the only
// place the audit trail's owner scoping and filters are written down.
func TestPostgresAuditTrail(t *testing.T) {
	runAuditTrail(t, startPostgres(t))
}

func TestPostgresAuditNames(t *testing.T) {
	runAuditNames(t, startPostgres(t))
}

// The SQL half of the shared table in list_scope_test.go, which is the only place
// the owner clause on the trigger, connector and spec lists is written down.
func TestPostgresListOwnerScope(t *testing.T) {
	runListOwnerScope(t, startPostgres(t))
}

// The SQL half of the shared table in marketplace_scope_test.go, which is the only
// place the marketplace visibility clause is written down.
func TestPostgresMarketplaceScope(t *testing.T) {
	runMarketplaceScope(t, startPostgres(t))
}

// The SQL half of the shared table in run_page_test.go. This is the side where a
// window the clamp let through is a LIMIT/OFFSET the server has to accept, and
// where a store that skipped the clamp is visible at all.
func TestPostgresRunPageWindow(t *testing.T) {
	runRunPageWindow(t, startPostgres(t))
}

// The SQL half of the shared table in run_list_columns_test.go. This is the side
// that has a column list at all: Memory drops the payload fields to match it, and
// only here does a widened list cost real bytes.
func TestPostgresRunListColumns(t *testing.T) {
	runRunListColumns(t, startPostgres(t))
}

// The SQL half of the shared table in run_node_logs_test.go, and the only side
// where the narrowing is a jsonpath rather than a loop: Memory filters bytes it
// already holds, and only here does the fan-out stop crossing the wire at all.
func TestPostgresRunNodeLogs(t *testing.T) {
	runRunNodeLogs(t, startPostgres(t))
}
func TestPostgresSeedIdempotent(t *testing.T) {
	p := startPostgres(t)

	if err := p.Seed("seed-1", "example", json.RawMessage(`{"x":1}`)); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	// Second seed under same id must not clobber or error.
	if err := p.Seed("seed-1", "changed", json.RawMessage(`{"x":2}`)); err != nil {
		t.Fatalf("Seed (repeat): %v", err)
	}
	got, err := p.Get("seed-1", "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got) != `{"x": 1}` && string(got) != `{"x":1}` {
		t.Fatalf("seed was clobbered: %s", got)
	}
}

// TestPostgresUpdateRunStatusIsConnectorScoped checks against a live Postgres that a connector may
// only patch runs owned by its own owner and its own connector_id, and that an empty-correlation
// report (empty command_id + empty argo_uid) patches nothing rather than every unbound run.
func TestPostgresUpdateRunStatusIsConnectorScoped(t *testing.T) {
	p := startPostgres(t)

	aliceID, err := p.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-a", CommandID: "cmd-a", Phase: "PENDING"})
	if err != nil {
		t.Fatalf("CreateRun alice: %v", err)
	}
	bobID, err := p.CreateRun(Run{OwnerID: "bob", ConnectorID: "conn-b", Phase: "PENDING"})
	if err != nil {
		t.Fatalf("CreateRun bob: %v", err)
	}
	t.Cleanup(func() {
		p.pool.Exec(context.Background(), `DELETE FROM runs WHERE id = ANY($1)`, []string{aliceID, bobID})
	})

	// Cross-owner: bob's connector knows alice's command id but cannot patch her run.
	if _, err := p.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "bob", ConnectorID: "conn-b", CommandID: "cmd-a", Phase: "FAILED",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant update: want ErrNotFound, got %v", err)
	}
	if r, _ := p.GetRun(aliceID, "alice"); r.Phase != "PENDING" {
		t.Fatalf("alice's run was patched cross-tenant: %+v", r)
	}

	// Same owner, wrong connector: still refused.
	if _, err := p.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "alice", ConnectorID: "conn-other", CommandID: "cmd-a", Phase: "FAILED",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong-connector update: want ErrNotFound, got %v", err)
	}
	if r, _ := p.GetRun(aliceID, "alice"); r.Phase != "PENDING" {
		t.Fatalf("alice's run was patched by the wrong connector: %+v", r)
	}

	// Empty-correlation report matches nothing (does not mass-patch unbound runs).
	if _, err := p.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "bob", ConnectorID: "conn-b", Phase: "SUCCEEDED",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty-correlation update: want ErrNotFound, got %v", err)
	}
	if r, _ := p.GetRun(bobID, "bob"); r.Phase != "PENDING" {
		t.Fatalf("empty-correlation report mass-patched an unbound run: %+v", r)
	}

	// The legitimate owner+connector update still lands.
	if _, err := p.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "alice", ConnectorID: "conn-a", CommandID: "cmd-a", Phase: "RUNNING",
	}); err != nil {
		t.Fatalf("own-run update: %v", err)
	}
	if r, _ := p.GetRun(aliceID, "alice"); r.Phase != "RUNNING" {
		t.Fatalf("own-run update did not land: %+v", r)
	}
}

// TestPostgresGithubTriggersForEventMatching exercises the git_event column and
// the widened GithubTriggersFor SQL against a live database: it round-trips push,
// pull_request, and tag github triggers and asserts per-event, per-branch matching.
// It also confirms the git_event migration applied, since NewPostgres runs the
// idempotent schema on connect.
func TestPostgresGithubTriggersForEventMatching(t *testing.T) {
	p := startPostgres(t)

	repo := "acme/pg-" + mustID(t)
	pushT := mustTrigger(t, p, Trigger{Type: TriggerTypeGithub, Enabled: true, GitRepo: repo, GitBranch: "main", GitEvent: GitEventPush})
	prMainT := mustTrigger(t, p, Trigger{Type: TriggerTypeGithub, Enabled: true, GitRepo: repo, GitBranch: "main", GitEvent: GitEventPullRequest})
	prAnyT := mustTrigger(t, p, Trigger{Type: TriggerTypeGithub, Enabled: true, GitRepo: repo, GitBranch: "", GitEvent: GitEventPullRequest})
	tagT := mustTrigger(t, p, Trigger{Type: TriggerTypeGithub, Enabled: true, GitRepo: repo, GitBranch: "", GitEvent: GitEventTag})
	// A legacy github trigger with an empty git_event must be treated as push.
	legacyT := mustTrigger(t, p, Trigger{Type: TriggerTypeGithub, Enabled: true, GitRepo: repo, GitBranch: "release", GitEvent: ""})

	ids := func(ts []Trigger) map[string]bool {
		out := map[string]bool{}
		for _, tr := range ts {
			out[tr.ID] = true
		}
		return out
	}
	match := func(branch, event string) map[string]bool {
		got, err := p.GithubTriggersFor(repo, branch, event, "alice")
		if err != nil {
			t.Fatalf("GithubTriggersFor(%s,%s): %v", branch, event, err)
		}
		return ids(got)
	}

	if got := match("main", GitEventPush); len(got) != 1 || !got[pushT] {
		t.Fatalf("push match = %v, want just %s", got, pushT)
	}
	if got := match("release", GitEventPush); len(got) != 1 || !got[legacyT] {
		t.Fatalf("push match to legacy '' git_event = %v, want just %s", got, legacyT)
	}
	if got := match("main", GitEventPullRequest); len(got) != 2 || !got[prMainT] || !got[prAnyT] {
		t.Fatalf("PR base=main match = %v, want %s and %s", got, prMainT, prAnyT)
	}
	if got := match("dev", GitEventPullRequest); len(got) != 1 || !got[prAnyT] {
		t.Fatalf("PR base=dev match = %v, want just %s", got, prAnyT)
	}
	if got := match("v1.0.0", GitEventTag); len(got) != 1 || !got[tagT] {
		t.Fatalf("tag match = %v, want just %s", got, tagT)
	}

	// A glob, which the SQL cannot read and gitBranchMatches narrows after it.
	renovateT := mustTrigger(t, p, Trigger{Type: TriggerTypeGithub, Enabled: true, GitRepo: repo, GitBranch: "renovate/**", GitEvent: GitEventPush})
	if got := match("renovate/golang-1.x", GitEventPush); len(got) != 1 || !got[renovateT] {
		t.Fatalf("push to renovate/golang-1.x = %v, want just %s", got, renovateT)
	}
	if got := match("main", GitEventPush); len(got) != 1 || !got[pushT] {
		t.Fatalf("push to main with a glob beside it = %v, want just %s", got, pushT)
	}

	// Another owner's trigger on the same repo, which the SQL must not return however well the content matches.
	mallory, err := p.CreateTrigger(Trigger{OwnerID: "mallory", Type: TriggerTypeGithub,
		Enabled: true, GitRepo: repo, GitBranch: "main", GitEvent: GitEventPush})
	if err != nil {
		t.Fatalf("CreateTrigger for the other tenant: %v", err)
	}
	t.Cleanup(func() { _ = p.DeleteTrigger(mallory, "mallory") })
	if got := match("main", GitEventPush); got[mallory] {
		t.Fatalf("a lookup for alice returned mallory's trigger %s: %v", mallory, got)
	}
}
func TestPostgresTriggerConfigRoundTrips(t *testing.T) {
	p := startPostgres(t)

	// The generic JSONB config bag round-trips through insert + scan.
	arn := "arn:aws:sns:us-east-1:123456789012:pg-" + mustID(t)
	id := mustTrigger(t, p, Trigger{
		Type: TriggerTypeSNS, Enabled: true,
		Config: map[string]string{"topicArn": arn},
	})
	got, err := p.GetTriggerByID(id)
	if err != nil {
		t.Fatalf("GetTriggerByID: %v", err)
	}
	if got.Config["topicArn"] != arn {
		t.Fatalf("config not round-tripped: %+v", got.Config)
	}

	// A trigger created with no config scans back as SQL NULL -> nil Config.
	bareID := mustTrigger(t, p, Trigger{Type: TriggerTypeManual, Enabled: true})
	bare, err := p.GetTriggerByID(bareID)
	if err != nil {
		t.Fatalf("GetTriggerByID: %v", err)
	}
	if bare.Config != nil {
		t.Fatalf("want nil config, got %+v", bare.Config)
	}
}
func mustID(t *testing.T) string {
	t.Helper()
	id, err := newID()
	if err != nil {
		t.Fatalf("newID: %v", err)
	}
	return id
}
func mustTrigger(t *testing.T, p *Postgres, tr Trigger) string {
	t.Helper()
	tr.OwnerID = "alice"
	id, err := p.CreateTrigger(tr)
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	t.Cleanup(func() { _ = p.DeleteTrigger(id, "alice") })
	return id
}

// The Postgres half of TestUpdateRunStatusKeepsTheTraceID.
func TestPostgresUpdateRunStatusKeepsTheTraceID(t *testing.T) {
	p := startPostgres(t)
	id, err := p.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-t", CommandID: "cmd-trace", Phase: "PENDING"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	t.Cleanup(func() { p.pool.Exec(context.Background(), "DELETE FROM runs WHERE id = $1", id) })

	patch := RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-t", CommandID: "cmd-trace", Phase: "RUNNING", TraceID: "4bf92f3577b34da6a3ce929d0e0e4736"}
	if _, err := p.UpdateRunStatus(patch); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	patch.Phase, patch.TraceID = "SUCCEEDED", ""
	if _, err := p.UpdateRunStatus(patch); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if r, _ := p.GetRun(id, "alice"); r.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || r.Phase != "SUCCEEDED" {
		t.Errorf("run after a report without a trace id: phase %q, trace %q", r.Phase, r.TraceID)
	}
}
func TestPostgresOrganisationScope(t *testing.T) {
	runOrganisationScope(t, startPostgres(t))
}
