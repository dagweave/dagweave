//go:build pg_integration

package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// The row lock, the live rejection and the audit filter by object only exist in SQL.
func TestPostgresClaimRunDecision(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	conn, _ := newID()
	run := func(waits bool) string {
		t.Helper()
		id, err := p.CreateRun(Run{OwnerID: owner, ConnectorID: conn, WorkflowID: "wf", Phase: "RUNNING", CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if waits {
			nodes := `[{"id":"n1","name":"gate","type":"Suspend","phase":"Running","startedAt":"` + time.Now().Add(-time.Minute).UTC().Format(time.RFC3339) + `"}]`
			if _, err := p.pool.Exec(t.Context(), `UPDATE runs SET nodes = $2::jsonb, awaiting_step = 'gate' WHERE id = $1`, id, nodes); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	reject := func(r Run) (RunDecision, error) {
		if r.Rejection() != nil {
			return RunDecision{}, errors.New("late")
		}
		return RunDecision{Kind: RunRejected, By: "a@example.com", At: time.Now().UTC(), Steps: r.AwaitingStep, Nodes: r.AwaitingNodes()}, nil
	}
	count := func(phase string) int {
		t.Helper()
		runs, err := p.ListRunsPaged(owner, "", 10, 0, false, RunFilter{Phase: phase})
		if err != nil {
			t.Fatal(err)
		}
		return len(runs)
	}

	gate, plain := run(true), run(false)
	if n := count("approval"); n != 1 {
		t.Fatalf("%d runs wait for approval, want 1", n)
	}
	d, err := p.ClaimRunDecision(gate, owner, reject)
	if err != nil || d.Steps != "gate" {
		t.Fatalf("claim = %+v (%v)", d, err)
	}
	if _, err := p.ClaimRunDecision(gate, owner, reject); err == nil || err.Error() != "late" {
		t.Fatalf("second claim = %v, want it refused", err)
	}
	if a, r := count("approval"), count("rejected"); a != 0 || r != 1 {
		t.Fatalf("after the rejection %d wait and %d are rejected, want 0 and 1", a, r)
	}
	// Never acknowledged and still waiting: it waits for an answer again, until confirmed otherwise.
	if err := p.UnconfirmRunDecision(gate, owner, d); err != nil {
		t.Fatal(err)
	}
	if a, r := count("approval"), count("rejected"); a != 1 || r != 0 {
		t.Fatalf("unconfirmed: %d wait and %d are rejected, want 1 and 0", a, r)
	}
	if d, err = p.ClaimRunDecision(gate, owner, reject); err != nil {
		t.Fatalf("claim after unconfirmed: %v", err)
	}
	if h, err := p.WorkflowsHealth(owner, time.Now().Add(-time.Hour), time.Now()); err != nil || len(h) != 1 || h[0].NeedsApproval != 0 {
		t.Fatalf("health = %+v (%v), want none waiting", h, err)
	}
	if err := p.DropRunDecision(gate, owner, d); err != nil {
		t.Fatal(err)
	}
	if a, r := count("approval"), count("rejected"); a != 1 || r != 0 {
		t.Fatalf("after taking it back %d wait and %d are rejected, want 1 and 0", a, r)
	}

	// Stopping a run that waits at nothing decides nothing, and leaves nothing behind.
	if _, err := p.ClaimRunDecision(plain, owner, reject); err != nil {
		t.Fatal(err)
	}
	if err := p.AddRunDecision(plain, owner, RunDecision{Kind: RunApproved, Steps: "later"}); err != nil {
		t.Fatal(err)
	}
	if got, err := p.GetRun(plain, owner); err != nil || len(got.DecisionList()) != 1 {
		t.Fatalf("decisions = %+v (%v), want one", got.DecisionList(), err)
	}
	if _, err := p.ClaimRunDecision(plain, "someone else", reject); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner's claim = %v, want not found", err)
	}
}

func TestPostgresAuditFiltersByObject(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	for _, e := range []AuditEvent{
		{ObjectID: "wf-1", Details: json.RawMessage(`{"name":"Weekly_Report"}`)},
		{ObjectID: "wf-2", Details: json.RawMessage(`{"details":{"name":"weekly-old"},"unverifiedForwardedFor":"203.0.113.7"}`)},
		{ObjectID: "wf-3"},
	} {
		e.OwnerID, e.Action, e.Outcome, e.ObjectType = owner, "workflow.update", AuditOutcomeSuccess, "workflow"
		if _, err := p.AppendAudit(e); err != nil {
			t.Fatal(err)
		}
	}
	for part, want := range map[string]int{"weekly": 2, "weekly_": 1, "WF-3": 1, "none": 0} {
		if got, err := p.ListAudit(AuditFilter{OwnerID: owner, Object: part, Limit: 10}); err != nil || len(got) != want {
			t.Errorf("%q finds %d rows (%v), want %d", part, len(got), err, want)
		}
	}
	if got, err := p.ListAudit(AuditFilter{OwnerID: owner, Object: "renamed", ObjectIDs: []string{"wf-3"}, Limit: 10}); err != nil || len(got) != 1 {
		t.Errorf("a present name finds %d rows (%v), want 1", len(got), err)
	}
	if ids, err := p.ListAuditObjects(owner); err != nil || len(ids["workflow"]) != 3 {
		t.Errorf("objects = %v (%v), want three workflows", ids, err)
	}
}
