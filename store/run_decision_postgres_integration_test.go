//go:build pg_integration

package store

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Decisions, the queries that leave a rejected run out, and the backfill from the audit
// trail only exist in SQL.
func TestPostgresRunDecisions(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	conn, _ := newID()
	run := func() string {
		t.Helper()
		id, err := p.CreateRun(Run{OwnerID: owner, ConnectorID: conn, WorkflowID: "wf", Phase: "FAILED", CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	rejected, approved := run(), run()
	if err := p.AddRunDecision(rejected, owner, RunDecision{Kind: RunRejected, By: "a@example.com", Steps: "gate"}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.AppendAudit(AuditEvent{OwnerID: owner, ActorEmail: "b@example.com", Action: "run.resume", Outcome: AuditOutcomeSuccess,
		ObjectType: "run", ObjectID: approved, Details: json.RawMessage(`{"details":{"steps":"gate"},"unverifiedForwardedFor":"203.0.113.7"}`)}); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../db/migrations/0112_a_run_keeps_who_approved_or_rejected_it.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(context.Background(), string(sql)[strings.Index(string(sql), "UPDATE runs"):]); err != nil {
		t.Fatal(err)
	}
	got, err := p.GetRun(approved, owner)
	if err != nil {
		t.Fatal(err)
	}
	if ds := got.DecisionList(); len(ds) != 1 || ds[0].By != "b@example.com" || ds[0].Steps != "gate" || ds[0].At.IsZero() {
		t.Fatalf("backfilled %+v, want one approval of gate", ds)
	}

	since := time.Now().Add(-time.Hour)
	m, err := p.WorkflowMetrics(owner, "wf", since)
	if err != nil || m.Failed != 1 {
		t.Fatalf("workflow metrics failed = %d (%v), want 1", m.Failed, err)
	}
	if m, err = p.OwnerMetrics(owner, since); err != nil || m.Failed != 1 {
		t.Fatalf("owner metrics failed = %d (%v), want 1", m.Failed, err)
	}
	if h, err := p.WorkflowsHealth(owner, since, since); err != nil || len(h) != 1 || h[0].Failed != 1 || h[0].RecentFailed != 1 {
		t.Fatalf("health = %+v (%v), want one failure", h, err)
	}
	if _, err := p.WorkflowsRunSeries(owner, since, time.Hour, 2); err != nil {
		t.Fatal(err)
	}
	failed, err := p.ListRunsPaged(owner, "", 10, 0, false, RunFilter{Phase: "failed"})
	if err != nil || len(failed) != 1 || failed[0].ID != approved {
		t.Fatalf("failed filter = %+v (%v), want only the approved run", failed, err)
	}
}
