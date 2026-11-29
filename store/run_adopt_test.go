package store

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// foreignReport is what the connector's cluster-wide watcher sends about a
// Workflow dagweave never dispatched: no command id, an Argo identity, a phase.
func foreignReport(owner, connector, uid, phase string) RunStatusUpdate {
	return RunStatusUpdate{
		OwnerID:          owner,
		ConnectorID:      connector,
		ArgoUID:          uid,
		SetArgoUID:       uid,
		SetArgoName:      "nightly-etl-abc12",
		SetArgoNamespace: "data",
		SetArgoInstance:  "argo-prod",
		Phase:            phase,
		Adopt:            true,
	}
}

// TestUpdateRunStatusAdoptsForeignRun is the headline case: a report about a Workflow we hold no
// command for becomes a run. It carries the reporting connector's owner and nothing else (no
// workflow, no actor, no source), because there is nothing else to carry.
func TestUpdateRunStatusAdoptsForeignRun(t *testing.T) {
	m := NewMemory()
	got, err := m.UpdateRunStatus(foreignReport("alice", "conn-1", "uid-1", "RUNNING"))
	if err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if !got.Adopted {
		t.Fatalf("run is not marked adopted: %+v", got)
	}
	if got.OwnerID != "alice" || got.ConnectorID != "conn-1" {
		t.Fatalf("tenant = %q/%q, want alice/conn-1", got.OwnerID, got.ConnectorID)
	}
	if got.WorkflowID != "" || got.CommandID != "" || got.ActorID != "" || got.Source != "" {
		t.Fatalf("adopted run claims a provenance it does not have: %+v", got)
	}
	if got.ArgoName != "nightly-etl-abc12" || got.ArgoNamespace != "data" || got.ArgoInstanceID != "argo-prod" {
		t.Fatalf("argo identity lost: %+v", got)
	}
	if got.Phase != "RUNNING" {
		t.Fatalf("phase = %q, want RUNNING", got.Phase)
	}
}

// TestAdoptedRunReportsPatchOneRow proves the argo_uid keys every later report:
// a second update about the same cluster Workflow patches the run adopted by the
// first rather than minting another.
func TestAdoptedRunReportsPatchOneRow(t *testing.T) {
	m := NewMemory()
	first, _ := m.UpdateRunStatus(foreignReport("alice", "conn-1", "uid-1", "RUNNING"))
	second, err := m.UpdateRunStatus(foreignReport("alice", "conn-1", "uid-1", "SUCCEEDED"))
	if err != nil {
		t.Fatalf("second UpdateRunStatus: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second report minted run %s, want the first run %s", second.ID, first.ID)
	}
	if second.Phase != "SUCCEEDED" {
		t.Fatalf("phase = %q, want SUCCEEDED", second.Phase)
	}
	if all, _ := m.ListAdoptedRuns("alice", "", []string{"conn-1"}, 0, 0, RunFilter{}); len(all) != 1 {
		t.Fatalf("adopted rows = %d, want 1", len(all))
	}
}

// TestAdoptedRunFailingFiresOnce proves an adopted run earns the same first-transition signal a
// dispatched one does, which is what makes the failure email fire for a run nobody started here,
// even when the very first report we see of it already says FAILED.
func TestAdoptedRunFailingFiresOnce(t *testing.T) {
	m := NewMemory()
	u := foreignReport("alice", "conn-1", "uid-1", "FAILED")
	u.Nodes = []byte(`[{"id":"n1","name":"load","phase":"FAILED","message":"exit 1"}]`)
	first, err := m.UpdateRunStatus(u)
	if err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if !first.JustFailed || !first.JustTerminal {
		t.Fatalf("first sight of an already-failed run did not read as the transition: %+v", first)
	}
	if first.RootCauseNode != "load" {
		t.Fatalf("root cause not denormalised: %q", first.RootCauseNode)
	}
	again, _ := m.UpdateRunStatus(u)
	if again.JustFailed {
		t.Fatalf("redelivered FAILED fired a second time")
	}
}

// TestUpdateRunStatusRefusesToAdopt covers the two cases that must stay
// ErrNotFound: a command id we do not recognise (a stale or replayed dispatch,
// not a foreign run), and a caller that never asked to adopt at all.
func TestUpdateRunStatusRefusesToAdopt(t *testing.T) {
	m := NewMemory()

	stale := foreignReport("alice", "conn-1", "uid-1", "RUNNING")
	stale.CommandID = "cmd-we-never-sent"
	if _, err := m.UpdateRunStatus(stale); err != ErrNotFound {
		t.Fatalf("unknown command id: err = %v, want ErrNotFound", err)
	}

	off := foreignReport("alice", "conn-1", "uid-2", "RUNNING")
	off.Adopt = false
	if _, err := m.UpdateRunStatus(off); err != ErrNotFound {
		t.Fatalf("Adopt off: err = %v, want ErrNotFound", err)
	}

	if all, _ := m.ListRuns("alice"); len(all) != 0 {
		t.Fatalf("rows = %d, want none", len(all))
	}
}

// runAdoptedRunMovesNoNumber drives adoption's safety guarantee over both stores: adopting a run
// adds a population and changes nothing already being counted. Memory spells the exclusion as a
// `!r.Adopted` conjunct in a Go loop and Postgres as `AND NOT adopted` in a WHERE clause, so the
// two can drift, and the api suite runs on memory only. Every cutoff here is slack, because a run
// held out of an aggregate by an age or a phase conjunct proves nothing about the adopted one.
func runAdoptedRunMovesNoNumber(t *testing.T, s RunStore) {
	t.Helper()
	const owner, conn, wf = "alice", "conn-1", "wf-1"
	now := time.Now()
	since := now.Add(-time.Hour)
	// An hour ahead of every row, so age can never be what holds one out of the sweep.
	sweep := now.Add(time.Hour)

	if _, err := s.CreateRun(Run{OwnerID: owner, ConnectorID: conn, WorkflowID: wf, Phase: "SUCCEEDED", Source: "manual", CreatedAt: now}); err != nil {
		t.Fatalf("CreateRun succeeded: %v", err)
	}
	// A run the reaper must still pick up, so a zero below is the exclusion rather than an empty sweep.
	if _, err := s.CreateRun(Run{OwnerID: owner, ConnectorID: conn, WorkflowID: wf, CommandID: "cmd-1", Phase: "PENDING", Source: "manual", CreatedAt: now}); err != nil {
		t.Fatalf("CreateRun pending: %v", err)
	}

	runTotal := func() (int, error) {
		m, err := s.OwnerMetrics(owner, since)
		return m.Total, err
	}
	runFailed := func() (int, error) {
		m, err := s.OwnerMetrics(owner, since)
		return m.Failed, err
	}
	healthRows := func() (int, error) {
		h, err := s.WorkflowsHealth(owner, since, since)
		return len(h), err
	}
	historyPage := func() (int, error) {
		p, err := s.ListRunsPaged(owner, "", 0, 0, true, RunFilter{})
		return len(p), err
	}
	// The reaper sweeps the whole deployment, so this one counts only our own rows.
	ownStuck := func() (int, error) {
		rows, err := s.StuckPendingRuns(sweep)
		if err != nil {
			return 0, err
		}
		n := 0
		for _, r := range rows {
			if r.OwnerID == owner {
				n++
			}
		}
		return n, nil
	}

	aggregates := []struct {
		name    string
		measure func() (int, error)
		want    int
		why     string
	}{
		{"the owner's run total", runTotal, 2,
			"a Workflow we only watched was never ours to measure, so counting it moves a user's numbers for a reason that has nothing to do with them"},
		{"the owner's failure count", runFailed, 0,
			"an adopted failure lands on the failure rate of a user who never dispatched it here"},
		{"the workflow health rows", healthRows, 1,
			"an adopted run carries no workflow id, so counting it hangs a workflow-less row off the health table"},
		{"the run history page", historyPage, 2,
			"adopted runs have their own list behind their own connector gate; in the global history they are runs the user never started"},
		{"the stuck-run reaper", ownStuck, 1,
			"the reaper stamps a run failed and mails about it, and the day it correlates on ArgoUID rather than a command id this is it failing a Workflow nobody here dispatched"},
	}

	// Fatal and before the loop: subtests are independent, so a premise as a case would leave the five refusals green in the run where it goes red.
	for _, a := range aggregates {
		got, err := a.measure()
		if err != nil {
			t.Fatalf("%s: %v", a.name, err)
		}
		if got != a.want {
			t.Fatalf("%s reads %d with nothing adopted yet, want %d; the assertions below cannot tell an exclusion from a measurement that was empty anyway", a.name, got, a.want)
		}
	}

	// A foreign run already failed, and one pending well inside the reaper's cutoff.
	if _, err := s.UpdateRunStatus(foreignReport(owner, conn, "uid-1", "FAILED")); err != nil {
		t.Fatalf("adopt failed run: %v", err)
	}
	if _, err := s.UpdateRunStatus(foreignReport(owner, conn, "uid-2", "PENDING")); err != nil {
		t.Fatalf("adopt pending run: %v", err)
	}

	for _, a := range aggregates {
		t.Run(a.name, func(t *testing.T) {
			got, err := a.measure()
			if err != nil {
				t.Fatalf("%s: %v", a.name, err)
			}
			if got != a.want {
				t.Fatalf("%s = %d once two foreign runs were adopted, want the %d it read before; %s", a.name, got, a.want, a.why)
			}
		})
	}
}

// The memory half of the table, in `go test ./store/` with no tag.
func TestAdoptedRunMovesNoExistingNumber(t *testing.T) {
	runAdoptedRunMovesNoNumber(t, NewMemory())
}

// runReclaimState is everything the dispatch reclaim can take away from a row: that it is still
// adopted, the cluster it was reported through, and the phase and message a user would have been
// reading. A missing row is the string gone.
//
// Nothing in this rule can be judged by what UpdateRunStatus returned. The reclaim deletes rows it
// was never asked about and reports no error whichever ones it took, so this snapshot is the only
// assertion.
func runReclaimState(t *testing.T, s RunStore, id, ownerID string) string {
	t.Helper()
	r, err := s.GetRun(id, ownerID)
	if errors.Is(err, ErrNotFound) {
		return "gone"
	}
	if err != nil {
		t.Fatalf("reading run %s back as %q: %v", id, ownerID, err)
	}
	return fmt.Sprintf("adopted=%v connector=%q uid=%q phase=%q message=%q",
		r.Adopted, r.ConnectorID, r.ArgoUID, r.Phase, r.Message)
}

// runDispatchReclaimScope drives the dispatch reclaim over both stores. The
// cluster-wide watcher can report a Workflow before the submit that created it does,
// so a run dagweave dispatched can turn up adopted first; when the dispatch binds the
// uid, that twin goes and the dispatched row survives. Memory spells the guard as four
// conjuncts in a loop over m.runs and Postgres as the WHERE of a DELETE, so the two can
// drift, and the api suite runs on memory only.
//
// The reclaim has to delete, because it is how a connector takes over a run its twin abandoned, so
// the fixture arranges two that must fire beside four that must not, and every twin carries either
// the connector the dispatch reports through or the uid it binds, so no conjunct is refusing a row
// its neighbours would have refused anyway.
func runDispatchReclaimScope(t *testing.T, s RunStore) {
	t.Helper()
	const collide = "uid-collide"
	adopt := func(owner, conn, uid, phase, message string) string {
		t.Helper()
		u := foreignReport(owner, conn, uid, phase)
		u.Message = message
		r, err := s.UpdateRunStatus(u)
		if err != nil {
			t.Fatalf("adopt %s on %s for owner %q: %v", uid, conn, owner, err)
		}
		return r.ID
	}
	dispatch := func(owner, conn, command, workflow string) string {
		t.Helper()
		id, err := s.CreateRun(Run{OwnerID: owner, ConnectorID: conn, WorkflowID: workflow, CommandID: command, Phase: "PENDING"})
		if err != nil {
			t.Fatalf("CreateRun %s for owner %q: %v", command, owner, err)
		}
		return id
	}
	// The submit report, which is the only shape of update that reaches the reclaim: a command id we hold a run for, and the uid to bind to it.
	bind := func(owner, conn, command, uid string) Run {
		t.Helper()
		r, err := s.UpdateRunStatus(RunStatusUpdate{
			OwnerID: owner, ConnectorID: conn, CommandID: command,
			SetArgoUID: uid, Phase: "RUNNING",
		})
		if err != nil {
			t.Fatalf("submit report for %s: %v", command, err)
		}
		return r
	}

	aliceTwin := adopt("alice", "conn-1", collide, "RUNNING", "")
	// A uid is minted per Workflow by the cluster reporting it, so two owners carrying one means two clusters, which is where every adopted run comes from.
	bobTwin := adopt("bob", "conn-1", collide, "FAILED", "OOMKilled in step load")
	otherCluster := adopt("alice", "conn-2", collide, "RUNNING", "")
	boxTwin := adopt(GlobalOwner, "conn-1", collide, "RUNNING", "")
	otherUID := adopt("alice", "conn-1", "uid-elsewhere", "RUNNING", "")
	// The auth-off twin, for the reclaim it still has to be allowed to make.
	boxOwnTwin := adopt(GlobalOwner, "conn-1", "uid-box", "RUNNING", "")

	aliceRun := dispatch("alice", "conn-1", "cmd-alice", "wf-1")
	boxRun := dispatch(GlobalOwner, "conn-1", "cmd-box", "wf-2")

	cases := []struct {
		name    string
		id      string
		owner   string
		reclaim bool
		before  string
		why     string
	}{
		{"another tenant's twin behind the same connector id", bobTwin, "bob", false,
			"",
			"the connector conjunct is what refuses this one while connector ids are minted per tenant, and the owner conjunct is what still refuses it the day those two facts come apart; the row, its phase and its failure message go with no error and no audit line behind them"},
		{"the caller's own twin on another of her clusters", otherCluster, "alice", false,
			"",
			"alice reports through two clusters and each mints its own uids, so this collision needs no second tenant at all and the connector conjunct is the only term that sees it"},
		{"the auth-off box's twin is not every tenant's to reclaim", boxTwin, GlobalOwner, false,
			"",
			"GlobalOwner is who a caller is when auth is off, not an owner every dispatch may take rows from; Store.Get reads its owner clause as `owner_id = $2 OR owner_id = ''` and harmonising this one with it hands the box's adopted runs to whoever dispatches next"},
		{"a twin on the same connector carrying another uid", otherUID, "alice", false,
			"",
			"only the uid the dispatch just bound names this dispatch's twin; every other adopted row on the connector is a Workflow still running, which is the entire population the adopted list is made of"},
		{"the auth-off box reclaims its own twin", boxOwnTwin, GlobalOwner, true,
			"",
			"with auth off every row on the box is owned by GlobalOwner, so an owner conjunct hardened to leave the empty string alone stops the reclaim on every single-tenant install and leaves the user two rows for every run they start"},
	}

	// Fatal and ahead of the subtests: each twin has to be on the store and has to be its own row, or a survival below survives nothing.
	seen := map[string]string{}
	for i := range cases {
		c := &cases[i]
		c.before = runReclaimState(t, s, c.id, c.owner)
		if c.before == "gone" {
			t.Fatalf("%s: the fixture never put run %s on the store, so nothing below proves anything", c.name, c.id)
		}
		if other, dup := seen[c.id]; dup {
			t.Fatalf("%s and %s are both run %s, so one of them is asserting the other's fate", c.name, other, c.id)
		}
		seen[c.id] = c.name
	}
	aliceRunBefore := runReclaimState(t, s, aliceRun, "alice")

	// The reclaim itself: without it every refusal below holds on a store that deletes nothing at all.
	won := bind("alice", "conn-1", "cmd-alice", collide)
	if won.ID != aliceRun || won.Adopted {
		t.Fatalf("alice's dispatched run did not win the uid it bound: %+v, want run %s unadopted", won, aliceRun)
	}
	if got := runReclaimState(t, s, aliceTwin, "alice"); got != "gone" {
		t.Fatalf("alice's own adopted twin reads %s after her dispatch bound %s, want gone; the reclaim is how a connector takes over the run its twin abandoned, and a guard that deletes nothing passes every refusal below", got, collide)
	}
	if got := runReclaimState(t, s, aliceRun, "alice"); got == "gone" {
		t.Fatalf("alice's dispatch deleted the very row it was patching: UpdateRunStatus handed back run %s at phase %q carrying %s and no error, and the row is not there; the adopted conjunct and the id of the patched row hold that one out between them", won.ID, won.Phase, won.ArgoUID)
	} else if got == aliceRunBefore {
		t.Fatalf("alice's dispatched run still reads %s after the report binding %s to it, so the patch never landed and the reclaim below fired on nothing", got, collide)
	}

	// The same reclaim with auth off, which is the default install.
	wonBox := bind(GlobalOwner, "conn-1", "cmd-box", "uid-box")
	if wonBox.ID != boxRun || wonBox.Adopted {
		t.Fatalf("the auth-off box's dispatched run did not win the uid it bound: %+v, want run %s unadopted", wonBox, boxRun)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.before
			if tc.reclaim {
				want = "gone"
			}
			if got := runReclaimState(t, s, tc.id, tc.owner); got != want {
				t.Fatalf("run %s owned by %q reads %s once both dispatches have bound their uids, want %s; %s", tc.id, tc.owner, got, want, tc.why)
			}
		})
	}
}

// The memory half of the table, in `go test ./store/` with no tag.
func TestDispatchReclaimScope(t *testing.T) {
	runDispatchReclaimScope(t, NewMemory())
}

// adoptedUIDs labels a list of runs by the argo uid the fixture gave it, since the
// row ids are minted. Sorted, because the two stores stamp an adopted row's
// created_at from two different clocks and the order is not this rule.
func adoptedUIDs(runs []Run) []string {
	out := make([]string, len(runs))
	for i, r := range runs {
		out[i] = r.ArgoUID
	}
	slices.Sort(out)
	return out
}

// runAdoptedListScope drives ListAdoptedRuns' scoping sentence over both stores:
// the answer is the caller's own adopted runs, from exactly the connectors it was
// handed, and nothing else. Memory spells it as three conjuncts in a Go loop and
// Postgres as `owner_id = $1 AND adopted AND connector_id = ANY($4)`, so the two
// can drift, and the api suite runs on memory only. A leak here is a longer list, not an error, so
// a fixture that never wrote the other owners' rows passes with the owner clause deleted: bob and
// the auth-off owner both report through conn-1, which is the connector alice holds.
func runAdoptedListScope(t *testing.T, s RunStore) {
	t.Helper()
	adopt := func(owner, conn, uid string) {
		t.Helper()
		if _, err := s.UpdateRunStatus(foreignReport(owner, conn, uid, "RUNNING")); err != nil {
			t.Fatalf("adopt %s on %s for owner %q: %v", uid, conn, owner, err)
		}
	}
	adopt("alice", "conn-1", "uid-a1")
	adopt("alice", "conn-2", "uid-a2")
	adopt("alice", "conn-1", "uid-a3")
	// Bob reports through conn-1 as well as conn-3, so the connector filter can never do the owner clause's work below.
	adopt("bob", "conn-1", "uid-b1")
	adopt("bob", "conn-3", "uid-b3")
	// With auth off every row is owned by GlobalOwner, and it is an owner here like any other.
	adopt(GlobalOwner, "conn-1", "uid-g1")
	// Alice's own dispatched run on the connector she holds: without it the `adopted` conjunct excludes an empty set.
	if _, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-1", ArgoUID: "uid-dispatched", Phase: "RUNNING"}); err != nil {
		t.Fatalf("CreateRun dispatched: %v", err)
	}

	list := func(owner string, conns []string) []string {
		t.Helper()
		got, err := s.ListAdoptedRuns(owner, "", conns, 0, 0, RunFilter{})
		if err != nil {
			t.Fatalf("ListAdoptedRuns(%q, %v): %v", owner, conns, err)
		}
		return adoptedUIDs(got)
	}

	// Fatal and ahead of the subtests: subtests are independent, so a premise written as a case leaves the rest green in the run where it goes red.
	aliceTrail := []string{"uid-a1", "uid-a2", "uid-a3"}
	if got := list("alice", []string{"conn-1", "conn-2"}); !slices.Equal(got, aliceTrail) {
		t.Fatalf("alice's own adopted runs read back as %v, want %v; nothing below proves anything until they do", got, aliceTrail)
	}
	// Absence is free on connectors nobody else reports through.
	bobTrail := []string{"uid-b1", "uid-b3"}
	if got := list("bob", []string{"conn-1", "conn-3"}); !slices.Equal(got, bobTrail) {
		t.Fatalf("bob's own adopted runs read back as %v, want %v; without rows of his the cases below refuse an empty set whatever the predicate says", got, bobTrail)
	}

	for _, tc := range []struct {
		name   string
		reader string
		conns  []string
		want   []string
		why    string
	}{
		{"a connector two tenants report through", "alice", []string{"conn-1"},
			[]string{"uid-a1", "uid-a3"},
			"bob and the auth-off box each have an adopted run on conn-1 and alice has a dispatched one, so this one list is the owner clause, the adopted conjunct and the connector filter together"},
		{"a connector holding only another tenant's runs", "alice", []string{"conn-3"},
			[]string{},
			"bob genuinely has an adopted run on conn-3, so this zero is the owner clause refusing rather than a connector with nothing behind it"},
		{"an empty grant is none, not all", "alice", nil,
			[]string{},
			"the caller resolves which clusters the reader may see, so no clusters is a real answer and must never read as no filter"},
		{"the auth-off box reads its own adopted runs", GlobalOwner, []string{"conn-1"},
			[]string{"uid-g1"},
			"with auth off every row on the box is owned by GlobalOwner, so an owner clause that excludes the empty string blanks the adopted list on every single-tenant install"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := list(tc.reader, tc.conns); !slices.Equal(got, tc.want) {
				t.Fatalf("ListAdoptedRuns(%q, %v) = %v, want %v; %s", tc.reader, tc.conns, got, tc.want, tc.why)
			}
		})
	}
}

// The memory half of the table, in `go test ./store/` with no tag.
func TestAdoptedRunListScope(t *testing.T) {
	runAdoptedListScope(t, NewMemory())
}
