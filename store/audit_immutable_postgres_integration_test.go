//go:build pg_integration

// The rule that audit_events is append-only lives in the database (migration 0064), since a
// Go interface does not stop a credential that reaches the table. These tests ask the
// database. They need a real Postgres, so they sit behind pg_integration with the rest.
package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// auditRefusal is the message 0064 raises, which every case below expects to see.
const auditRefusal = "audit_events is append-only"

func TestPostgresAuditTrailRefusesRewrites(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()

	// Fatal and first: every refusal below is the trigger only if the append works.
	id, err := p.AppendAudit(AuditEvent{OwnerID: "alice", ActorEmail: "ann@x.io",
		Action: "auth.login", Outcome: AuditOutcomeFailure})
	if err != nil {
		t.Fatalf("a trail that cannot be appended to refuses everything, which proves nothing: %v", err)
	}

	for _, tc := range []struct {
		name string
		sql  string
		why  string
	}{
		{"UPDATE", `UPDATE audit_events SET outcome = 'success'`,
			"rewriting an outcome turns a refused sign-in into a successful one and leaves the row where a reviewer expects it"},
		{"DELETE", `DELETE FROM audit_events`,
			"a handler added later without knowing the rule reaches this, and so does anything holding DATABASE_URL"},
		{"TRUNCATE", `TRUNCATE audit_events`,
			"TRUNCATE fires no row trigger, so the row guard alone leaves the whole table one statement away"},
		{"UPDATE with the actor changed", `UPDATE audit_events SET actor_email = 'someone@else.io'`,
			"the attribution is the row's point, and moving it is the edit somebody would actually make"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := p.pool.Exec(ctx, tc.sql)
			if err == nil {
				t.Fatalf("%s succeeded against audit_events; %s", tc.name, tc.why)
			}
			if !strings.Contains(err.Error(), auditRefusal) {
				t.Fatalf("%s failed with %v, want the append-only refusal; another error means it was stopped by something that is not this rule", tc.name, err)
			}
		})
	}

	// The one bypass a superuser has that costs nothing and prints nothing.
	t.Run("DELETE in replica mode", func(t *testing.T) {
		conn, err := p.pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		defer conn.Release()
		if _, err := conn.Exec(ctx, `SET session_replication_role = replica`); err != nil {
			t.Fatalf("the role cannot even set this, so the case it guards cannot arise: %v", err)
		}
		_, err = conn.Exec(ctx, `DELETE FROM audit_events`)
		if _, rerr := conn.Exec(ctx, `SET session_replication_role = origin`); rerr != nil {
			t.Fatalf("reset session_replication_role: %v", rerr)
		}
		if err == nil || !strings.Contains(err.Error(), auditRefusal) {
			t.Fatalf("DELETE in replica mode returned %v, want the append-only refusal; a trigger left at the default does not fire here, and the delete reports success", err)
		}
	})

	// Read back through the store, so the guard is shown to have cost the trail nothing.
	trail, err := p.ListAudit(AuditFilter{OwnerID: "alice"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(trail) != 1 || trail[0].ID != id {
		t.Fatalf("alice's trail is %d rows, want the one that was appended; the refusals above are worth nothing if a row went anyway", len(trail))
	}
	if _, err := p.AppendAudit(AuditEvent{OwnerID: "alice", Action: "auth.logout", Outcome: AuditOutcomeSuccess}); err != nil {
		t.Fatalf("appending after the refusals: %v; a guard that also stops the writes is an outage, not immutability", err)
	}
}

// 0089 lets a read row go once it is 90 days old, and nothing else.
func TestPostgresAuditPruneTakesOnlyOldReads(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()
	old := time.Now().Add(-AuditReadRetention - time.Hour)
	for _, e := range []AuditEvent{
		{OwnerID: "alice", Action: "run.list", Outcome: AuditOutcomeSuccess, Read: true, OccurredAt: old},
		{OwnerID: "alice", Action: "run.list", Outcome: AuditOutcomeSuccess, Read: true},
		{OwnerID: "alice", Action: "workflow.delete", Outcome: AuditOutcomeSuccess, OccurredAt: old},
	} {
		if _, err := p.AppendAudit(e); err != nil {
			t.Fatalf("append: %v", err)
		}
	}

	for _, sql := range []string{
		`DELETE FROM audit_events WHERE is_read AND occurred_at > now() - interval '1 day'`,
		`DELETE FROM audit_events WHERE NOT is_read`,
	} {
		if _, err := p.pool.Exec(ctx, sql); err == nil || !strings.Contains(err.Error(), auditRefusal) {
			t.Fatalf("%s returned %v, want the append-only refusal", sql, err)
		}
	}

	n, err := p.PruneAuditReads(ctx)
	if err != nil || n != 1 {
		t.Fatalf("pruned %d (%v), want the one old read", n, err)
	}
	left, err := p.ListAudit(AuditFilter{OwnerID: "alice"})
	if err != nil || len(left) != 2 {
		t.Fatalf("%d rows left (%v), want the recent read and the old delete", len(left), err)
	}
	reads, _ := p.ListAudit(AuditFilter{OwnerID: "alice", Reads: AuditReadsOnly})
	changes, _ := p.ListAudit(AuditFilter{OwnerID: "alice", Reads: AuditReadsHide})
	if len(reads) != 1 || !reads[0].Read || len(changes) != 1 || changes[0].Action != "workflow.delete" {
		t.Fatalf("reads=only gave %+v, reads=hide gave %+v", reads, changes)
	}
}
