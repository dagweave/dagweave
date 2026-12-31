package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestCronChildOf(t *testing.T) {
	for _, tc := range []struct {
		name, cron string
		want       bool
	}{
		{"nightly-1727492400", "nightly", true},
		{"nightly-etl-1727492400", "nightly", false},
		{"nightly-abc12", "nightly", false},
		{"nightly-", "nightly", false},
		{"nightly", "nightly", false},
		{"other-1727492400", "nightly", false},
	} {
		if got := cronChildOf(tc.name, tc.cron); got != tc.want {
			t.Errorf("cronChildOf(%q, %q) = %v, want %v", tc.name, tc.cron, got, tc.want)
		}
	}
}

// runScheduleAsApplied holds both stores to keeping the timezone and suspend flag of the
// latest install, and to telling "not known" from "UTC and running".
func runScheduleAsApplied(t *testing.T, s ScheduleStore) {
	t.Helper()
	owner, _ := newID()
	paris, utc, on, off := "Europe/Paris", "", true, false
	for _, want := range []struct {
		tz        *string
		suspended *bool
	}{{nil, nil}, {&paris, &on}, {&utc, &off}} {
		if err := s.RecordSchedule(InstalledSchedule{OwnerID: owner, Namespace: "argo", Name: "nightly",
			Schedules: []string{"0 3 * * *"}, Timezone: want.tz, Suspended: want.suspended}); err != nil {
			t.Fatalf("RecordSchedule: %v", err)
		}
		rows, err := s.ListSchedules(owner)
		if err != nil || len(rows) != 1 {
			t.Fatalf("ListSchedules = %+v (err %v), want one row", rows, err)
		}
		if !reflect.DeepEqual(rows[0].Timezone, want.tz) || !reflect.DeepEqual(rows[0].Suspended, want.suspended) {
			t.Fatalf("read back timezone %v suspended %v, want %v %v", rows[0].Timezone, rows[0].Suspended, want.tz, want.suspended)
		}
	}
}

func TestMemoryScheduleAsApplied(t *testing.T) {
	runScheduleAsApplied(t, NewMemory())
}

type scheduleRunStore interface {
	ScheduleStore
	RunStore
}

// runScheduledRunLink holds both stores to one rule: an adopted run is linked to a
// deployed schedule's workflow when it sits where the schedule was deployed and
// carries the name Argo gives that schedule's children, and to nothing otherwise.
// Removing the schedule stops the count and stops the link.
func runScheduledRunLink(t *testing.T, s scheduleRunStore) {
	t.Helper()
	owner, _ := newID()
	conn, _ := newID()
	if err := s.RecordSchedule(InstalledSchedule{OwnerID: owner, Namespace: "argo", Name: "nightly",
		ConnectorID: conn, WorkflowID: "wf-1", Schedules: []string{"0 3 * * *"}, RunsPerMonth: 30}); err != nil {
		t.Fatalf("RecordSchedule: %v", err)
	}
	adopt := func(uid, name, ns, connector string) Run {
		t.Helper()
		r, err := s.UpdateRunStatus(RunStatusUpdate{OwnerID: owner, ConnectorID: connector, ArgoUID: uid,
			SetArgoUID: uid, SetArgoName: name, SetArgoNamespace: ns, SetArgoInstance: "argo-prod",
			Phase: "RUNNING", Adopt: true})
		if err != nil {
			t.Fatalf("adopt %s: %v", name, err)
		}
		return r
	}
	if r := adopt("u-1", "nightly-1727492400", "argo", conn); r.WorkflowID != "wf-1" {
		t.Fatalf("the schedule's own child linked to %q, want wf-1", r.WorkflowID)
	}
	other, _ := newID()
	for _, r := range []Run{
		adopt("u-2", "nightly-abc12", "argo", conn),
		adopt("u-3", "nightly-1727492400", "staging", conn),
		adopt("u-4", "nightly-1727496000", "argo", other),
	} {
		if r.WorkflowID != "" {
			t.Errorf("%s in %s linked to %q; no schedule of ours started it", r.ArgoName, r.ArgoNamespace, r.WorkflowID)
		}
	}
	if rows, _ := s.ListRunsByWorkflow(owner, "wf-1", "", false, time.Time{}, 0, 0, nil); len(rows) != 0 {
		t.Fatalf("a reader granted no cluster sees %d adopted runs", len(rows))
	}
	if rows, _ := s.ListRunsByWorkflow(owner, "wf-1", "", false, time.Time{}, 0, 0, []string{conn}); len(rows) != 1 {
		t.Fatalf("a reader of that cluster sees %d of the workflow's scheduled runs, want 1", len(rows))
	}

	if err := s.DeleteSchedule(owner, "", "argo", "nightly"); err != nil {
		t.Fatalf("DeleteSchedule: %v", err)
	}
	if rows, _ := s.ListSchedules(owner); len(rows) != 0 {
		t.Fatalf("removed schedule still listed: %+v", rows)
	}
	if err := s.DeleteSchedule(owner, "", "argo", "nightly"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting it again = %v, want ErrNotFound", err)
	}
	if r := adopt("u-5", "nightly-1727578800", "argo", conn); r.WorkflowID != "" {
		t.Fatalf("a run after the schedule was removed linked to %q", r.WorkflowID)
	}
}

func TestScheduledRunLink(t *testing.T) {
	runScheduledRunLink(t, NewMemory())
}
