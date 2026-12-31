//go:build pg_integration

// Real-Postgres integration test for the installed-schedule record.
//
// The Memory store round-trips a Go struct, so it cannot catch a missing table, a
// TEXT[] that will not scan back into []string, or an ON CONFLICT keyed on the
// wrong columns. The upsert is the part that matters: keyed too widely, editing a
// schedule's cadence leaves the old projection on the books beside the new one
// and the old one is still counted. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresInstalledScheduleIntegration -v
package store

import (
	"testing"
)

func TestPostgresInstalledScheduleIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	other, _ := newID()

	nightly := InstalledSchedule{
		OwnerID: owner, ArgoInstanceID: "inst-1", Namespace: "data", Name: "nightly-etl",
		ConnectorID: "conn-1", WorkflowID: "wf-1",
		Schedules: []string{"0 3 * * *"}, RunsPerMonth: 30,
	}
	if err := p.RecordSchedule(nightly); err != nil {
		t.Fatalf("RecordSchedule: %v", err)
	}

	// (a) Every column round-trips through the real schema, TEXT[] included.
	rows, err := p.ListSchedules(owner)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListSchedules = %+v (err %v), want one row", rows, err)
	}
	got := rows[0]
	if got.Name != "nightly-etl" || got.Namespace != "data" || got.ArgoInstanceID != "inst-1" {
		t.Fatalf("cluster object lost: %+v", got)
	}
	if got.ConnectorID != "conn-1" || got.WorkflowID != "wf-1" || got.RunsPerMonth != 30 {
		t.Fatalf("row = %+v", got)
	}
	if len(got.Schedules) != 1 || got.Schedules[0] != "0 3 * * *" {
		t.Fatalf("schedules = %v, want the expression as applied", got.Schedules)
	}
	if got.InstalledAt.IsZero() {
		t.Fatal("installed_at was not defaulted")
	}

	// (b) Re-deploying the same object at a new cadence moves the number.
	faster := nightly
	faster.Schedules = []string{"0 * * * *"}
	faster.RunsPerMonth = 720
	if err := p.RecordSchedule(faster); err != nil {
		t.Fatalf("re-record: %v", err)
	}
	rows, _ = p.ListSchedules(owner)
	if len(rows) != 1 {
		t.Fatalf("re-deploying one CronWorkflow left %d rows, want 1: %+v", len(rows), rows)
	}
	if rows[0].RunsPerMonth != 720 {
		t.Fatalf("runs_per_month = %d after re-deploy, want 720", rows[0].RunsPerMonth)
	}

	// (c) The same name elsewhere is a different object, and gets its own row.
	elsewhere := nightly
	elsewhere.Namespace = "staging"
	if err := p.RecordSchedule(elsewhere); err != nil {
		t.Fatalf("record in a second namespace: %v", err)
	}
	if rows, _ = p.ListSchedules(owner); len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (one per namespace): %+v", len(rows), rows)
	}

	// (d) Owner-scoped, like everything else in the store.
	if rows, _ = p.ListSchedules(other); len(rows) != 0 {
		t.Fatalf("another tenant sees %+v", rows)
	}
}

// The Postgres half of runScheduledRunLink: the link's UPDATE ... FROM and the delete.
func TestPostgresScheduledRunLink(t *testing.T) {
	runScheduledRunLink(t, startPostgres(t))
}

func TestPostgresScheduleAsApplied(t *testing.T) {
	runScheduleAsApplied(t, startPostgres(t))
}
