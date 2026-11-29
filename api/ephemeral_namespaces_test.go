// Ephemeral namespaces at dispatch, driven through dispatchRun rather than a
// handler, because cron fires and webhooks arrive there too. The first test is the
// one that matters: a team that has asked for none of this dispatches exactly as
// it did before any of it existed, and no command reaches the connector.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// namespaceServer is the scope server plus a connector stream answering
// EnsureNamespace and ReleaseNamespace with whatever reply says. Every command it
// sees is recorded, so a test can assert that none arrived at all.
// commandLog is what the fake connector saw. Its reader goroutine appends while
// the test reads, so both go through the mutex.
type commandLog struct {
	mu   sync.Mutex
	cmds []*connectorv1.Command
}

func (l *commandLog) add(c *connectorv1.Command) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cmds = append(l.cmds, c)
}

func (l *commandLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.cmds)
}

func (l *commandLog) snapshot() []*connectorv1.Command {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*connectorv1.Command(nil), l.cmds...)
}

func namespaceServer(t *testing.T, reply func(*connectorv1.Command) *connectorv1.NamespaceResult) (
	*Server, *store.Memory, string, string, *commandLog, func(),
) {
	t.Helper()
	s, mem, _, connID, wfID := scopeServer(t)
	s.EphemeralNamespaces = mem

	seen := &commandLog{}
	sub := s.Dispatcher.Subscribe(connID)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range s.Dispatcher.drain(connID) {
				seen.add(cmd)
				if cmd.GetEnsureNamespace() != nil || cmd.GetReleaseNamespace() != nil {
					s.Dispatcher.ResolveNamespace(connID, cmd.GetCommandId(), reply(cmd))
				}
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	return s, mem, connID, wfID, seen, func() {
		close(stop)
		<-done
		s.Dispatcher.Unsubscribe(connID, sub)
	}
}

// okNamespace is a connector that does whatever it is asked.
func okNamespace(cmd *connectorv1.Command) *connectorv1.NamespaceResult {
	if m := cmd.GetEnsureNamespace(); m != nil {
		return &connectorv1.NamespaceResult{Ok: true, Name: m.GetTarget().GetNamespace()}
	}
	return &connectorv1.NamespaceResult{Ok: true, Name: cmd.GetReleaseNamespace().GetTarget().GetNamespace()}
}

// ephemeralScope marks the dispatch target's scope dagweave-managed in one mode.
func ephemeralScope(t *testing.T, mem *store.Memory, connID, namespace, mode string) store.DispatchScope {
	t.Helper()
	sc, err := mem.EnsureDispatchScope(store.DispatchScope{
		OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: namespace,
	})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	sc, err = mem.SetDispatchScopeEphemeral(sc.ID, "acme", mode)
	if err != nil {
		t.Fatalf("SetDispatchScopeEphemeral: %v", err)
	}
	return sc
}

// reportArgoScope makes the connector report an Argo install scope on heartbeat.
func reportArgoScope(t *testing.T, mem *store.Memory, connID, scope string) {
	t.Helper()
	err := mem.TouchHeartbeat(connID, "v1", []store.ServedInstance{{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true, ArgoInstallScope: scope,
	}}, nil, store.ConnectorStatusOnline)
	if err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
}

func dispatch(t *testing.T, s *Server, connID, wfID, namespace string) (string, error) {
	t.Helper()
	return s.dispatchRun("acme", wfID, connID, namespace, "inst-1", "", "manual", "alice", nil, nil, nil, false, nil)
}

// The default case. Every install is in this state until somebody asks for a namespace,
// and it has to dispatch byte-identically: the run keeps the namespace it was
// given, and the only command the connector sees is the submit.
func TestDispatchUnchangedWithoutAnEphemeralScope(t *testing.T) {
	s, mem, connID, wfID, seen, stop := namespaceServer(t, okNamespace)
	defer stop()

	runID, err := dispatch(t, s, connID, wfID, "prod")
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	run, err := mem.GetRun(runID, "acme")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.ArgoNamespace != "prod" {
		t.Errorf("the run's namespace was rewritten to %q", run.ArgoNamespace)
	}
	waitFor(t, "the submit to reach the connector", func() bool { return seen.count() > 0 })
	for _, cmd := range seen.snapshot() {
		if cmd.GetEnsureNamespace() != nil || cmd.GetReleaseNamespace() != nil {
			t.Fatal("a namespace command reached the connector on an install that asked for none")
		}
	}
	if rows, _ := mem.ListOpenEphemeralNamespaces(time.Now().Add(time.Hour)); len(rows) != 0 {
		t.Fatalf("the ledger has %d rows on an install that created no namespace", len(rows))
	}
}

// A group namespace does not rewrite anything either: the group's namespace is the
// namespace, created once when the group was scoped.
func TestGroupScopeDoesNotRewriteTheDispatchNamespace(t *testing.T) {
	s, mem, connID, wfID, _, stop := namespaceServer(t, okNamespace)
	defer stop()
	ephemeralScope(t, mem, connID, "dw-team-data", store.EphemeralNSPerGroup)

	runID, err := dispatch(t, s, connID, wfID, "dw-team-data")
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	run, _ := mem.GetRun(runID, "acme")
	if run.ArgoNamespace != "dw-team-data" {
		t.Errorf("a group namespace was rewritten to %q", run.ArgoNamespace)
	}
}

// A per-run scope's namespace column is a base name. Each run gets its own under
// it, and the run row has to record the one the Workflow was actually submitted to.
func TestPerRunScopeMintsANamespaceUnderTheBase(t *testing.T) {
	// A base an operator would really configure. A short one never reaches the 63 characters Kubernetes takes, and the truncation goes untested.
	const base = "dagweave-ephemeral-team-data-platform"
	s, mem, connID, wfID, _, stop := namespaceServer(t, okNamespace)
	defer stop()
	ephemeralScope(t, mem, connID, base, store.EphemeralNSPerRun)
	reportArgoScope(t, mem, connID, store.ArgoScopeCluster)

	runID, err := dispatch(t, s, connID, wfID, base)
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	if joined := len(base) + 1 + len(runID); joined <= maxNamespaceName {
		t.Fatalf("base %q and a %d-character run id come to %d, inside the %d-character limit, so this fixture cannot see the truncation",
			base, len(runID), joined, maxNamespaceName)
	}
	run, _ := mem.GetRun(runID, "acme")
	// As much of the base as fits, then the whole run id. The base is what gives way, so it is a prefix of the name's own prefix rather than the other way round.
	under, ok := strings.CutSuffix(run.ArgoNamespace, "-"+strings.ToLower(runID))
	if !ok || under == "" || !strings.HasPrefix(base, under) {
		t.Fatalf("the run's namespace is %q, want the run id whole under the base %q", run.ArgoNamespace, base)
	}
	if len(run.ArgoNamespace) > maxNamespaceName {
		t.Errorf("the minted name is %d characters, which Kubernetes will not take", len(run.ArgoNamespace))
	}
	row, err := mem.FindEphemeralNamespaceForRun("acme", runID)
	if err != nil {
		t.Fatalf("the ledger has no row for the run: %v", err)
	}
	if row.State != store.EphemeralNSReady || row.Name != run.ArgoNamespace {
		t.Errorf("ledger row = %+v, want ready and naming the run's namespace", row)
	}
}

// Nothing bounds the base. createEphemeralScope trims it and asks only that it be
// non-empty, and Kubernetes takes a namespace of up to 63 characters, so a long one
// is an ordinary thing for a team admin to configure. Cutting the far end of the
// joined name would cut into the run id, the only part that differs between two runs
// of one scope.
func TestRunNamespaceKeepsTheWholeRunID(t *testing.T) {
	// Run ids are 32 random hex characters. These two differ in the last one only,
	// standing in for the handful of runs a 16-bucket suffix takes to collide.
	const idA = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	const idB = "a1b2c3d4e5f60718293a4b5c6d7e8f91"
	for _, tc := range []struct{ name, base string }{
		{"a base the run id already fits after", "dw-" + strings.Repeat("x", 27)},
		{"one character past that", "dw-" + strings.Repeat("x", 28)},
		{"long enough to leave one hex character", "dw-" + strings.Repeat("x", 58)},
		{"long enough to eat the suffix whole", "dw-" + strings.Repeat("x", 59)},
		{"the longest namespace Kubernetes takes", "dw-" + strings.Repeat("x", 60)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := runNamespaceName(tc.base, idA), runNamespaceName(tc.base, idB)
			if a == b {
				t.Errorf("two runs of a %d-character base both get %q, so one run's pods, volumes and Secrets sit in the other's namespace",
					len(tc.base), a)
			}
			for _, got := range []struct{ name, id string }{{a, idA}, {b, idB}} {
				if !strings.HasSuffix(got.name, "-"+got.id) {
					t.Errorf("%q does not end in the whole run id %q, which is what baseNamespace in run_diff.go strips", got.name, got.id)
				}
				if len(got.name) > maxNamespaceName {
					t.Errorf("%q is %d characters and Kubernetes takes %d", got.name, len(got.name), maxNamespaceName)
				}
			}
		})
	}
}

// The same collapse through dispatch, where it costs something: two runs of one
// scope on a 62-character base. The namespace is the only Kubernetes boundary
// between them, and the release a finished run sends names a namespace, so a shared
// name takes the other run's cluster state down mid-run.
func TestTwoRunsOfALongBaseDoNotShareANamespace(t *testing.T) {
	base := "dw-" + strings.Repeat("x", 59)
	s, mem, connID, wfID, seen, stop := namespaceServer(t, okNamespace)
	defer stop()
	ephemeralScope(t, mem, connID, base, store.EphemeralNSPerRun)
	reportArgoScope(t, mem, connID, store.ArgoScopeCluster)

	firstID, err := dispatch(t, s, connID, wfID, base)
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	secondID, err := dispatch(t, s, connID, wfID, base)
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	first, _ := mem.GetRun(firstID, "acme")
	second, _ := mem.GetRun(secondID, "acme")
	if first.ArgoNamespace == second.ArgoNamespace {
		t.Errorf("both runs dispatched into %q, which is the isolation mode run is asked for", first.ArgoNamespace)
	}
	if first.ArgoNamespace == base || second.ArgoNamespace == base {
		t.Errorf("a run was dispatched into the scope's base namespace itself")
	}

	s.ReleaseRunNamespace("acme", firstID)
	for _, cmd := range seen.snapshot() {
		if rel := cmd.GetReleaseNamespace(); rel != nil && rel.GetTarget().GetNamespace() == second.ArgoNamespace {
			t.Fatalf("the first run finishing deleted %q, which the second run is still going in", second.ArgoNamespace)
		}
	}
}

// A namespace per run is a different feature from a namespace per group. A namespaced
// Argo controller cannot watch a namespace that did not exist when it started, so
// letting this through means every run of that team hangs at PENDING.
func TestPerRunRefusedOnANamespacedArgo(t *testing.T) {
	s, mem, connID, wfID, _, stop := namespaceServer(t, okNamespace)
	defer stop()
	ephemeralScope(t, mem, connID, "dw-runs", store.EphemeralNSPerRun)
	reportArgoScope(t, mem, connID, store.ArgoScopeNamespaced)

	_, err := dispatch(t, s, connID, wfID, "dw-runs")
	if err == nil {
		t.Fatal("a per-run namespace was created against a namespace-scoped Argo install")
	}
	if !strings.Contains(err.Error(), "argoInstallScope") {
		t.Errorf("the refusal does not say which field fixes it: %v", err)
	}
}

// Unknown is refused exactly like namespaced. The connector reports what the
// operator declared and guesses nothing, so unknown means nobody has said, and a
// guess that goes the wrong way leaves every run at PENDING with nothing to look at.
func TestPerRunRefusedWhenTheInstallScopeIsUnknown(t *testing.T) {
	s, mem, connID, wfID, _, stop := namespaceServer(t, okNamespace)
	defer stop()
	ephemeralScope(t, mem, connID, "dw-runs", store.EphemeralNSPerRun)
	reportArgoScope(t, mem, connID, store.ArgoScopeUnknown)

	if _, err := dispatch(t, s, connID, wfID, "dw-runs"); err == nil {
		t.Fatal("a per-run namespace was created against an install nobody has described")
	}
}

// A connector that refuses the create must fail the dispatch, not submit a
// Workflow into a namespace that is not there.
func TestDispatchFailsWhenTheConnectorRefusesTheNamespace(t *testing.T) {
	refuse := func(*connectorv1.Command) *connectorv1.NamespaceResult {
		return &connectorv1.NamespaceResult{
			Error: `namespace "dw-runs-x" is outside the prefix "other-" this ArgoConnection authorises`,
		}
	}
	s, mem, connID, wfID, _, stop := namespaceServer(t, refuse)
	defer stop()
	ephemeralScope(t, mem, connID, "dw-runs", store.EphemeralNSPerRun)
	reportArgoScope(t, mem, connID, store.ArgoScopeCluster)

	_, err := dispatch(t, s, connID, wfID, "dw-runs")
	if err == nil {
		t.Fatal("the dispatch went ahead after the connector refused the namespace")
	}
	if !strings.Contains(err.Error(), "prefix") {
		t.Errorf("the connector's refusal did not reach the caller: %v", err)
	}
}

// The run's terminal transition is what usually takes the namespace away, however
// the run ended. Nothing in Kubernetes does it: an ownerReference cannot parent a
// namespace.
func TestTerminalRunReleasesItsNamespace(t *testing.T) {
	for _, phase := range []string{"SUCCEEDED", "FAILED"} {
		t.Run(phase, func(t *testing.T) {
			s, mem, connID, wfID, _, stop := namespaceServer(t, okNamespace)
			defer stop()
			ephemeralScope(t, mem, connID, "dw-runs", store.EphemeralNSPerRun)
			reportArgoScope(t, mem, connID, store.ArgoScopeCluster)

			runID, err := dispatch(t, s, connID, wfID, "dw-runs")
			if err != nil {
				t.Fatalf("dispatchRun: %v", err)
			}
			run, _ := mem.GetRun(runID, "acme")
			updated, err := mem.UpdateRunStatus(store.RunStatusUpdate{
				OwnerID: "acme", ConnectorID: connID, CommandID: run.CommandID, Phase: phase,
			})
			if err != nil {
				t.Fatalf("UpdateRunStatus: %v", err)
			}
			if !updated.JustTerminal {
				t.Fatal("the first terminal transition did not signal JustTerminal")
			}
			s.ReleaseRunNamespace("acme", runID)

			row, err := mem.FindEphemeralNamespaceForRun("acme", runID)
			if err != nil {
				t.Fatalf("FindEphemeralNamespaceForRun: %v", err)
			}
			if row.State != store.EphemeralNSDeleted {
				t.Fatalf("ledger state = %q, want deleted", row.State)
			}
		})
	}
}

// JustTerminal fires once, like JustFailed. A redelivered terminal status must not
// send a second delete for a namespace already gone.
func TestJustTerminalFiresOnce(t *testing.T) {
	mem := store.NewMemory()
	id, _ := mem.CreateRun(store.Run{OwnerID: "acme", ConnectorID: "c", CommandID: "cmd", Phase: "PENDING"})
	patch := store.RunStatusUpdate{OwnerID: "acme", ConnectorID: "c", CommandID: "cmd", Phase: "SUCCEEDED"}

	first, err := mem.UpdateRunStatus(patch)
	if err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if !first.JustTerminal {
		t.Fatal("first SUCCEEDED transition: JustTerminal false")
	}
	again, _ := mem.UpdateRunStatus(patch)
	if again.JustTerminal {
		t.Fatal("a redelivered SUCCEEDED fired JustTerminal a second time")
	}
	if stored, _ := mem.GetRun(id, "acme"); stored.JustTerminal {
		t.Fatal("JustTerminal was persisted; it has to be transient")
	}
}

// A namespace held Terminating by a finalizer is a delete that was accepted and
// has not finished. The ledger row stays open, so the reconcile keeps looking at
// it and an operator can see one that never went.
func TestTerminatingNamespaceLeavesTheLedgerRowOpen(t *testing.T) {
	stuck := func(cmd *connectorv1.Command) *connectorv1.NamespaceResult {
		if cmd.GetReleaseNamespace() != nil {
			return &connectorv1.NamespaceResult{Ok: true, Terminating: true}
		}
		return okNamespace(cmd)
	}
	s, mem, connID, wfID, _, stop := namespaceServer(t, stuck)
	defer stop()
	ephemeralScope(t, mem, connID, "dw-runs", store.EphemeralNSPerRun)
	reportArgoScope(t, mem, connID, store.ArgoScopeCluster)

	runID, err := dispatch(t, s, connID, wfID, "dw-runs")
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	s.ReleaseRunNamespace("acme", runID)

	row, _ := mem.FindEphemeralNamespaceForRun("acme", runID)
	if row.State != store.EphemeralNSDeleting {
		t.Fatalf("ledger state = %q, want deleting: a namespace stuck on a finalizer is not gone", row.State)
	}
	open, err := mem.ListOpenEphemeralNamespaces(time.Now().Add(48 * time.Hour))
	if err != nil {
		t.Fatalf("ListOpenEphemeralNamespaces: %v", err)
	}
	if len(open) != 1 {
		t.Fatalf("the reconcile sees %d open rows, want the stuck one", len(open))
	}
}

// A connector that was offline when the delete was first sent is the case the
// reconcile exists for. The row stays open, and the next tick asks again.
func TestReconcileReEnqueuesADeleteTheConnectorMissed(t *testing.T) {
	s, mem, connID, _, seen, stop := namespaceServer(t, okNamespace)
	defer stop()

	row, err := mem.CreateEphemeralNamespace(store.EphemeralNamespace{
		OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1",
		Name: "dw-orphan", Mode: store.EphemeralNSPerGroup, State: store.EphemeralNSReady,
		ExpiresAt: time.Now().Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateEphemeralNamespace: %v", err)
	}
	s.NewNamespaceReaper(time.Hour).Tick()

	if got, _ := mem.GetEphemeralNamespaceByName("acme", "dw-orphan"); got.State != store.EphemeralNSDeleted {
		t.Fatalf("ledger state = %q, want deleted once the connector answered", got.State)
	}
	var releases int
	for _, cmd := range seen.snapshot() {
		if rn := cmd.GetReleaseNamespace(); rn != nil && rn.GetTarget().GetNamespace() == row.Name {
			releases++
		}
	}
	if releases == 0 {
		t.Fatal("the reconcile sent no delete for a row past its deadline")
	}
}

// With no connector attached the delete cannot be acked, and the row has to stay
// open rather than being closed on a deletion nobody performed.
func TestReconcileLeavesTheRowOpenWithTheConnectorOffline(t *testing.T) {
	s, mem, _, _, _ := scopeServer(t)
	s.EphemeralNamespaces = mem
	if _, err := mem.CreateEphemeralNamespace(store.EphemeralNamespace{
		OwnerID: "acme", ConnectorID: "gone", Name: "dw-orphan",
		Mode: store.EphemeralNSPerGroup, State: store.EphemeralNSReady,
		ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("CreateEphemeralNamespace: %v", err)
	}
	s.NewNamespaceReaper(time.Hour).Tick()

	got, _ := mem.GetEphemeralNamespaceByName("acme", "dw-orphan")
	if got.State == store.EphemeralNSDeleted {
		t.Fatal("the row was closed with no connector to perform the delete")
	}
	open, _ := mem.ListOpenEphemeralNamespaces(time.Now())
	if len(open) != 1 {
		t.Fatalf("the reconcile sees %d open rows, want the one it could not deliver", len(open))
	}
}

// The same wrong verb one reader further out. The delete could not be delivered
// at all, and the row an admin finds afterwards has to say so: a create nobody
// attempted sends them looking for a namespace that was never made, and away from
// the one that is still standing.
func TestADeleteNobodyCouldDeliverIsNotTrailedAsAFailedCreate(t *testing.T) {
	s, mem, _, _, _ := scopeServer(t)
	s.EphemeralNamespaces = mem
	if _, err := mem.CreateEphemeralNamespace(store.EphemeralNamespace{
		OwnerID: "acme", ConnectorID: "gone", Name: "dw-team-data",
		Mode: store.EphemeralNSPerGroup, State: store.EphemeralNSReady,
		ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("CreateEphemeralNamespace: %v", err)
	}
	s.NewNamespaceReaper(time.Hour).Tick()

	reason := ackAuditReason(t, mem, auditActionNamespaceDelete)
	if strings.Contains(reason, "would not create") {
		t.Errorf("the delete's row reads reason=%q, reporting a create nobody attempted against a namespace the trail elsewhere says was made", reason)
	}
	if !strings.Contains(reason, "would not delete") {
		t.Errorf("the delete's row reads reason=%q, which never says which way the namespace would not go", reason)
	}
	if !strings.Contains(reason, "the cluster isn't connected") {
		t.Errorf("the delete's row reads reason=%q, and drops the reason nothing was delivered", reason)
	}
}

// A namespace appearing and disappearing in someone's cluster belongs in the trail.
func TestNamespaceCreateAndDeleteAreAudited(t *testing.T) {
	s, mem, connID, wfID, _, stop := namespaceServer(t, okNamespace)
	defer stop()
	ephemeralScope(t, mem, connID, "dw-runs", store.EphemeralNSPerRun)
	reportArgoScope(t, mem, connID, store.ArgoScopeCluster)

	runID, err := dispatch(t, s, connID, wfID, "dw-runs")
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	s.ReleaseRunNamespace("acme", runID)

	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 100})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	want := map[string]bool{"namespace.create": false, "namespace.delete": false}
	for _, e := range events {
		if _, ok := want[e.Action]; ok {
			want[e.Action] = true
		}
	}
	for action, found := range want {
		if !found {
			t.Errorf("no %s event in the trail", action)
		}
	}
}

// Ephemeral is opt-in. Granting on a namespace somebody's runs already use must not
// hand dagweave a delete on it.
func TestGrantingDoesNotMakeAScopeEphemeral(t *testing.T) {
	_, mem, _, connID, _ := scopeServer(t)
	sc := ephemeralScope(t, mem, connID, "dw-team-data", store.EphemeralNSPerGroup)

	again, err := mem.EnsureDispatchScope(store.DispatchScope{
		OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "dw-team-data",
	})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	if again.ID != sc.ID || !again.Ephemeral || again.EphemeralMode != store.EphemeralNSPerGroup {
		t.Fatalf("a second grant changed the scope's lifecycle: %+v", again)
	}

	cleared, err := mem.SetDispatchScopeEphemeral(sc.ID, "acme", "")
	if err != nil {
		t.Fatalf("SetDispatchScopeEphemeral: %v", err)
	}
	if cleared.Ephemeral || cleared.EphemeralMode != "" {
		t.Fatalf("clearing the mode left the flag set: %+v", cleared)
	}
}

// The admin surface reads its own state back. Without ephemeral and ephemeralMode
// on the listing there is nothing to tell a namespace dagweave created from one it
// was handed, and the settings pane would be write-only.
func TestScopeListingCarriesTheNamespaceLifecycle(t *testing.T) {
	s, mem, connID, _, _, stop := namespaceServer(t, okNamespace)
	defer stop()
	reportArgoScope(t, mem, connID, store.ArgoScopeCluster)

	list := func() []dispatchScopeView {
		t.Helper()
		w := httptest.NewRecorder()
		s.listDispatchScopes(w, reqAsTeam(http.MethodGet, "", "alice", "acme"))
		if w.Code != http.StatusOK {
			t.Fatalf("listDispatchScopes: status %d: %s", w.Code, w.Body.String())
		}
		var out []dispatchScopeView
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode scopes: %v", err)
		}
		return out
	}

	body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"dw-runs","mode":"run"}`
	w := httptest.NewRecorder()
	s.createEphemeralScope(w, reqAsTeam(http.MethodPost, body, "alice", "acme"))
	if w.Code != http.StatusOK {
		t.Fatalf("createEphemeralScope: status %d: %s", w.Code, w.Body.String())
	}
	var created dispatchScopeView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created scope: %v", err)
	}
	if !created.Ephemeral || created.EphemeralMode != store.EphemeralNSPerRun {
		t.Fatalf("the create reply says ephemeral=%v mode=%q, want true and run", created.Ephemeral, created.EphemeralMode)
	}

	scopes := list()
	if len(scopes) != 1 {
		t.Fatalf("the listing has %d scopes, want the one just created", len(scopes))
	}
	if !scopes[0].Ephemeral || scopes[0].EphemeralMode != store.EphemeralNSPerRun {
		t.Fatalf("the listing says ephemeral=%v mode=%q, want true and run",
			scopes[0].Ephemeral, scopes[0].EphemeralMode)
	}

	r := reqAsTeam(http.MethodDelete, "", "alice", "acme")
	r.SetPathValue("scopeId", created.ID)
	w = httptest.NewRecorder()
	s.deleteEphemeralScope(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("deleteEphemeralScope: status %d: %s", w.Code, w.Body.String())
	}
	after := list()
	if len(after) != 1 {
		t.Fatalf("the delete removed the scope row: %d left", len(after))
	}
	if after[0].Ephemeral || after[0].EphemeralMode != "" {
		t.Fatalf("after the delete the listing still says ephemeral=%v mode=%q",
			after[0].Ephemeral, after[0].EphemeralMode)
	}
}

// The pane offers per-run only where the connector reports a cluster-scoped Argo,
// which is worth nothing unless the handler refuses the other cases outright.
func TestCreateEphemeralScopeRefusesPerRunWithoutClusterScopedArgo(t *testing.T) {
	for _, scope := range []string{store.ArgoScopeNamespaced, store.ArgoScopeUnknown} {
		t.Run("scope="+scope, func(t *testing.T) {
			s, mem, connID, _, _, stop := namespaceServer(t, okNamespace)
			defer stop()
			reportArgoScope(t, mem, connID, scope)

			body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"dw-runs","mode":"run"}`
			w := httptest.NewRecorder()
			s.createEphemeralScope(w, reqAsTeam(http.MethodPost, body, "alice", "acme"))
			if w.Code != http.StatusConflict {
				t.Fatalf("createEphemeralScope: status %d, want 409: %s", w.Code, w.Body.String())
			}
			list, err := mem.ListDispatchScopes("acme")
			if err != nil {
				t.Fatalf("ListDispatchScopes: %v", err)
			}
			for _, sc := range list {
				if sc.Ephemeral {
					t.Fatalf("the refused create still marked a scope ephemeral: %+v", sc)
				}
			}
		})
	}
}

// The group id comes off the wire, and a scope created for a group that is not the
// caller's own hands a foreign group a relation on the namespace. grantDispatchScope
// and createGrant both refuse that, and so must this path.
func TestCreateEphemeralScopeRefusesAGroupFromAnotherTeam(t *testing.T) {
	s, mem, connID, _, seen, stop := namespaceServer(t, okNamespace)
	defer stop()
	ctx := context.Background()
	as, ok := s.Auth.Store.(*auth.MemoryStore)
	if !ok {
		t.Fatalf("the fixture's auth store is %T, which has no roster to check a group against", s.Auth.Store)
	}
	if err := as.CreateTeam(ctx, auth.Team{ID: "rival"}); err != nil {
		t.Fatalf("CreateTeam rival: %v", err)
	}
	if err := as.CreateGroup(ctx, auth.Group{ID: "rival-release", TeamID: "rival", Name: "release", Source: auth.GroupSourceManual}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}

	body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"dw-team-data",` +
		`"groupId":"rival-release","mode":"group"}`
	w := httptest.NewRecorder()
	s.createEphemeralScope(w, reqAsTeam(http.MethodPost, body, "alice", "acme"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("createEphemeralScope with another team's group: status %d, want 404: %s", w.Code, w.Body.String())
	}

	scopes, err := mem.ListDispatchScopes("acme")
	if err != nil {
		t.Fatalf("ListDispatchScopes: %v", err)
	}
	for _, sc := range scopes {
		grants, err := s.Authz.GrantsFor(ctx, authz.Object{Type: "namespace", ID: sc.ID})
		if err != nil {
			t.Fatalf("GrantsFor: %v", err)
		}
		for _, g := range grants {
			if g.GroupID == "rival-release" {
				t.Fatalf("a group on team rival holds %q on scope %s; FindDispatchScope being owner-keyed is "+
					"the only thing between that tuple and a dispatch", g.Relation, sc.ID)
			}
		}
	}
	if n := seen.count(); n != 0 {
		t.Fatalf("the refused create still sent %d command(s) to the connector, so a namespace was cut for a "+
			"group we never checked", n)
	}

	// The other arm, so "refuse everything" cannot pass as the fix.
	if err := as.CreateGroup(ctx, auth.Group{ID: "acme-release", TeamID: "acme", Name: "release", Source: auth.GroupSourceManual}); err != nil {
		t.Fatalf("CreateGroup acme: %v", err)
	}
	body = `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"dw-team-data",` +
		`"groupId":"acme-release","mode":"group"}`
	w = httptest.NewRecorder()
	s.createEphemeralScope(w, reqAsTeam(http.MethodPost, body, "alice", "acme"))
	if w.Code != http.StatusOK {
		t.Fatalf("createEphemeralScope with the caller's own group: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var created dispatchScopeView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created scope: %v", err)
	}
	grants, err := s.Authz.GrantsFor(ctx, authz.Object{Type: "namespace", ID: created.ID})
	if err != nil {
		t.Fatalf("GrantsFor: %v", err)
	}
	granted := false
	for _, g := range grants {
		granted = granted || (g.GroupID == "acme-release" && g.Relation == authz.RelationDispatcher)
	}
	if !granted {
		t.Fatalf("the caller's own group holds %v on its new namespace, want dispatcher; the group cannot use "+
			"the namespace it was just given", grants)
	}
}
