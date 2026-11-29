package store

import (
	"errors"
	"slices"
	"sort"
	"testing"
	"time"
)

// localRunStore is what the table below drives: the runs, and the connectors a
// machine is one of.
type localRunStore interface {
	RunStore
	CreateConnector(ownerID, name string) (string, string, error)
	DeleteConnector(id, ownerID string) error
}

// runLocalRunScope holds both stores to the rule that a run on somebody's own
// machine is theirs until shared, and never metered. markLocal turns a connector
// into userID's machine, which only the device sign-in does in production.
func runLocalRunScope(t *testing.T, s localRunStore, markLocal func(connID, userID string)) {
	t.Helper()
	const team, wf = "team-local", "wf-local"
	now := time.Now().UTC()
	since := now.Add(-time.Hour)

	cluster, _, err := s.CreateConnector(team, "prod")
	if err != nil {
		t.Fatalf("CreateConnector cluster: %v", err)
	}
	machine, _, err := s.CreateConnector(team, "alice-mbp")
	if err != nil {
		t.Fatalf("CreateConnector machine: %v", err)
	}
	markLocal(machine, "alice")

	create := func(conn, phase string) string {
		t.Helper()
		id, err := s.CreateRun(Run{OwnerID: team, ConnectorID: conn, WorkflowID: wf, Phase: phase, Source: "manual", CreatedAt: now})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		return id
	}
	onCluster := create(cluster, "SUCCEEDED")
	onMachine := create(machine, "SUCCEEDED")
	running := create(machine, "RUNNING")
	adopted, err := s.UpdateRunStatus(RunStatusUpdate{
		OwnerID: team, ConnectorID: machine, ArgoUID: "uid-local", SetArgoUID: "uid-local",
		SetArgoName: "hello-x1", Phase: "SUCCEEDED", Adopt: true,
	})
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}

	if got, err := s.GetRun(onMachine, team); err != nil || got.LocalOwnerUserID != "alice" || got.SharedAt != nil {
		t.Fatalf("a run written against alice's machine reads owner=%q shared=%v err=%v, want alice's and unshared", got.LocalOwnerUserID, got.SharedAt, err)
	}
	if adopted.LocalOwnerUserID != "alice" {
		t.Fatalf("a run adopted from alice's machine reads owner=%q, want alice", adopted.LocalOwnerUserID)
	}

	paged := func(viewer string) []string {
		t.Helper()
		rows, err := s.ListRunsPaged(team, viewer, 0, 0, false, RunFilter{})
		if err != nil {
			t.Fatalf("ListRunsPaged: %v", err)
		}
		return sortedIDs(rows)
	}
	adoptedFor := func(viewer string) []string {
		t.Helper()
		// Every connector, as an admin's request resolves it: a machine's runs must not ride in on that.
		rows, err := s.ListAdoptedRuns(team, viewer, []string{cluster, machine}, 0, 0, RunFilter{})
		if err != nil {
			t.Fatalf("ListAdoptedRuns: %v", err)
		}
		return sortedIDs(rows)
	}
	byWorkflow := func() []string {
		t.Helper()
		rows, err := s.ListRunsByWorkflow(team, wf, "", false, time.Time{}, 0, 0, nil)
		if err != nil {
			t.Fatalf("ListRunsByWorkflow: %v", err)
		}
		return sortedIDs(rows)
	}
	metricsTotal := func() int {
		t.Helper()
		m, err := s.WorkflowMetrics(team, wf, since)
		if err != nil {
			t.Fatalf("WorkflowMetrics: %v", err)
		}
		return m.Total
	}
	healthTotal := func() int {
		t.Helper()
		hs, err := s.WorkflowsHealth(team, since, now)
		if err != nil {
			t.Fatalf("WorkflowsHealth: %v", err)
		}
		n := 0
		for _, h := range hs {
			n += h.Total
		}
		return n
	}
	if got, want := paged("alice"), sorted(onCluster, onMachine, running); !slices.Equal(got, want) {
		t.Fatalf("alice's run list = %v, want %v: her own machine's runs beside the team's", got, want)
	}
	for _, viewer := range []string{"bob", ""} {
		if got := paged(viewer); !slices.Equal(got, []string{onCluster}) {
			t.Fatalf("%q's run list = %v, want only the cluster run", viewer, got)
		}
		if got := adoptedFor(viewer); len(got) != 0 {
			t.Fatalf("%q's adopted list = %v, want nothing of alice's machine", viewer, got)
		}
	}
	if got := adoptedFor("alice"); !slices.Equal(got, []string{adopted.ID}) {
		t.Fatalf("alice's adopted list = %v, want her machine's run", got)
	}
	if got := byWorkflow(); !slices.Equal(got, []string{onCluster}) {
		t.Fatalf("the workflow's history = %v, want only the cluster run: it and its health cover one population", got)
	}
	if n := metricsTotal(); n != 1 {
		t.Fatalf("WorkflowMetrics total = %d, want 1", n)
	}
	if n := healthTotal(); n != 1 {
		t.Fatalf("WorkflowsHealth total = %d, want 1", n)
	}

	if _, err := s.ShareRun(onMachine, team, "bob", &now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob sharing alice's run: err = %v, want ErrNotFound", err)
	}
	if _, err := s.ShareRun(onCluster, team, "alice", &now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sharing a cluster run: err = %v, want ErrNotFound", err)
	}
	shared, err := s.ShareRun(onMachine, team, "alice", &now)
	if err != nil || shared.SharedAt == nil {
		t.Fatalf("alice sharing her run: shared=%v err=%v", shared.SharedAt, err)
	}
	if _, err := s.ShareRun(adopted.ID, team, "alice", &now); err != nil {
		t.Fatalf("alice sharing her adopted run: %v", err)
	}

	if got, want := paged("bob"), sorted(onCluster, onMachine); !slices.Equal(got, want) {
		t.Fatalf("bob's run list once shared = %v, want %v", got, want)
	}
	if got := adoptedFor("bob"); !slices.Equal(got, []string{adopted.ID}) {
		t.Fatalf("bob's adopted list once shared = %v, want alice's shared run", got)
	}
	if got, want := byWorkflow(), sorted(onCluster, onMachine); !slices.Equal(got, want) {
		t.Fatalf("the workflow's history once shared = %v, want %v", got, want)
	}
	if n := metricsTotal(); n != 2 {
		t.Fatalf("WorkflowMetrics total once shared = %d, want 2", n)
	}
	if n := healthTotal(); n != 2 {
		t.Fatalf("WorkflowsHealth total once shared = %d, want 2", n)
	}

	if _, err := s.ShareRun(onMachine, team, "alice", nil); err != nil {
		t.Fatalf("alice unsharing: %v", err)
	}
	// A revoked machine takes its connector row with it; its runs stay private.
	if err := s.DeleteConnector(machine, team); err != nil {
		t.Fatalf("DeleteConnector: %v", err)
	}
	if got := paged("bob"); !slices.Equal(got, []string{onCluster}) {
		t.Fatalf("bob's run list after alice unshared and removed the machine = %v, want only the cluster run", got)
	}
	if got, want := paged("alice"), sorted(onCluster, onMachine, running); !slices.Equal(got, want) {
		t.Fatalf("alice's run list after removing the machine = %v, want %v", got, want)
	}
}

func sortedIDs(rs []Run) []string {
	out := runIDs(rs)
	sort.Strings(out)
	return out
}

func sorted(ids ...string) []string {
	sort.Strings(ids)
	return ids
}

func TestMemoryLocalRunScope(t *testing.T) {
	m := NewMemory()
	runLocalRunScope(t, m, func(connID, userID string) {
		if err := m.MarkConnectorLocal(connID, userID); err != nil {
			t.Fatalf("MarkConnectorLocal: %v", err)
		}
	})
}
