package api

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// TestReportStatusAdoptsForeignRun runs end to end through the real connector stream: a status update with no command id (a CronWorkflow child, an argo submit, an argo-events run) lands in the reporting connector's team as an adopted run.
func TestReportStatusAdoptsForeignRun(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)

	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, dispatcher, nil)))
	defer srv.Close()

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)
	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs.Send(&connectorv1.StatusUpdate{
		WorkflowRef: &connectorv1.WorkflowRef{
			Uid: "uid-cron-1", Name: "nightly-etl-abc12", Namespace: "data", ArgoInstanceId: "argo-prod",
		},
		Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	ack, err := rs.CloseAndReceive()
	if err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
	if ack.Msg.GetAccepted() != 1 {
		t.Fatalf("accepted = %d, want 1", ack.Msg.GetAccepted())
	}

	runs, err := st.ListAdoptedRuns(store.GlobalOwner, "", []string{connID}, 0, 0, store.RunFilter{})
	if err != nil {
		t.Fatalf("ListAdoptedRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("adopted runs = %d, want 1: the report was dropped", len(runs))
	}
	got := runs[0]
	if got.ArgoName != "nightly-etl-abc12" || got.ArgoNamespace != "data" || got.WorkflowID != "" || got.Source != "" {
		t.Fatalf("adopted run = %+v", got)
	}
	// The ordinary history is untouched: this run answers a different question.
	if page, _ := st.ListRunsPaged(store.GlobalOwner, "", 0, 0, true, store.RunFilter{}); len(page) != 0 {
		t.Fatalf("adopted run leaked into the run history: %+v", page)
	}
}

// reportedRunState is a run as both teams can see it. It reads through ListRuns per owner because GetRun is owner-scoped and would render a row that changed hands as gone. Connectors are labelled because a failure message comparing two uuids says nothing. A row in no team is the string gone.
func reportedRunState(t *testing.T, st *store.Memory, clusters map[string]string, id string, owners ...string) string {
	t.Helper()
	for _, owner := range owners {
		runs, err := st.ListRuns(owner)
		if err != nil {
			t.Fatalf("ListRuns(%q): %v", owner, err)
		}
		for _, r := range runs {
			if r.ID != id {
				continue
			}
			cluster, ok := clusters[r.ConnectorID]
			if !ok {
				cluster = r.ConnectorID
			}
			return fmt.Sprintf("owner=%q cluster=%q uid=%q adopted=%v phase=%q message=%q",
				r.OwnerID, cluster, r.ArgoUID, r.Adopted, r.Phase, r.Message)
		}
	}
	return "gone"
}

// TestReportStatusReclaimCannotNameAnotherTenant drives the dispatch reclaim through ConnectorService.ReportStatus, its only production caller, with two teams on the wire.
//
// ReportStatus takes both scoping fields (u.OwnerID, u.ConnectorID) from the authenticated identity and statusUpdateToPatch sets neither, so nothing a connector sends can name a team. Here alice's connector says bob in every string a team could be read from (his owner id as the namespace, his connector id as the Argo instance, a command id from his dispatch), then reports its own submit on an argo uid bob's twin also carries. It must reclaim its own twin and nothing of his.
//
// The store's own guard is asserted in store/run_adopt_test.go (runDispatchReclaimScope). Bob's twin sits behind bob's connector because the wire cannot place it anywhere else.
func TestReportStatusReclaimCannotNameAnotherTenant(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	connA, keyA := enrolledOwnedConnector(t, st, "alice")
	connB, keyB := enrolledOwnedConnector(t, st, "bob")
	clusters := map[string]string{connA: "alice's cluster", connB: "bob's cluster"}

	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, dispatcher, nil)))
	defer srv.Close()
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)

	// One ReportStatus stream as one enrolled connector, returning the ack count.
	report := func(conn string, key ed25519.PrivateKey, updates ...*connectorv1.StatusUpdate) uint32 {
		t.Helper()
		rs := client.ReportStatus(ctx)
		rs.RequestHeader().Set("Authorization", bearerFor(t, key, conn))
		for i, u := range updates {
			if err := rs.Send(u); err != nil {
				t.Fatalf("Send update %d on %s: %v", i, clusters[conn], err)
			}
		}
		ack, err := rs.CloseAndReceive()
		if err != nil {
			t.Fatalf("CloseAndReceive on %s: %v", clusters[conn], err)
		}
		return ack.Msg.GetAccepted()
	}
	update := func(command, uid, namespace, instance string) *connectorv1.StatusUpdate {
		return &connectorv1.StatusUpdate{
			CommandId: command,
			WorkflowRef: &connectorv1.WorkflowRef{
				Uid: uid, Name: "nightly-etl-abc12", Namespace: namespace, ArgoInstanceId: instance,
			},
			Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
		}
	}
	adoptedCensus := func() []string {
		t.Helper()
		out := []string{}
		for _, owner := range []string{"alice", "bob"} {
			runs, err := st.ListAdoptedRuns(owner, "", []string{connA, connB}, 0, 0, store.RunFilter{})
			if err != nil {
				t.Fatalf("ListAdoptedRuns(%q): %v", owner, err)
			}
			for _, r := range runs {
				out = append(out, fmt.Sprintf("%s/%s/%s", r.OwnerID, clusters[r.ConnectorID], r.ArgoUID))
			}
		}
		slices.Sort(out)
		return out
	}
	onlyTwin := func(owner, conn string) store.Run {
		t.Helper()
		runs, err := st.ListAdoptedRuns(owner, "", []string{conn}, 0, 0, store.RunFilter{})
		if err != nil {
			t.Fatalf("ListAdoptedRuns(%q, %s): %v", owner, clusters[conn], err)
		}
		if len(runs) != 1 {
			t.Fatalf("%s's watcher report through %s adopted %d rows there, want 1; the tenant and the cluster an adopted row is filed under both come off the bearer identity, so a report that landed anywhere else is the wire having picked one", owner, clusters[conn], len(runs))
		}
		return runs[0]
	}

	// A uid is minted per Workflow by the cluster reporting it, so two teams carrying one means two clusters, which is where every adopted run comes from.
	const collide = "uid-collide"
	if n := report(connB, keyB, update("", collide, "data", "argo-bob")); n != 1 {
		t.Fatalf("bob's watcher report accepted = %d, want 1", n)
	}
	if n := report(connA, keyA, update("", collide, "data", "argo-alice")); n != 1 {
		t.Fatalf("alice's watcher report accepted = %d, want 1", n)
	}
	bobTwin, aliceTwin := onlyTwin("bob", connB), onlyTwin("alice", connA)
	if bobTwin.ID == aliceTwin.ID {
		t.Fatalf("one uid reported by two connectors became one row %s, so there is no second tenant below", bobTwin.ID)
	}

	// What a dispatch leaves behind for the submit report to bind a uid onto.
	aliceRun, err := st.CreateRun(store.Run{OwnerID: "alice", ConnectorID: connA, WorkflowID: "wf-alice", CommandID: "cmd-alice", Phase: "PENDING"})
	if err != nil {
		t.Fatalf("dispatch for alice: %v", err)
	}
	bobRun, err := st.CreateRun(store.Run{OwnerID: "bob", ConnectorID: connB, WorkflowID: "wf-bob", CommandID: "cmd-bob", Phase: "PENDING"})
	if err != nil {
		t.Fatalf("dispatch for bob: %v", err)
	}
	bobTwinBefore := reportedRunState(t, st, clusters, bobTwin.ID, "bob")
	bobRunBefore := reportedRunState(t, st, clusters, bobRun, "bob")
	aliceRunBefore := reportedRunState(t, st, clusters, aliceRun, "alice")

	// Two probes naming bob in every string that could be read as a team, then alice's own ordinary submit report, which is the update that reaches the reclaim.
	accepted := report(connA, keyA,
		update("cmd-bob", collide, "bob", connB),
		update("", "uid-a-poses-as-bob", "bob", connB),
		update("cmd-alice", collide, "data", "argo-alice"),
	)

	// Fatal and ahead of the subtests: a premise written as a case leaves every refusal green in the run where it goes red.
	if accepted != 3 {
		t.Fatalf("ack accepted = %d, want 3; the reclaim answers nobody, so each of these is accepted whatever it deleted or refused to delete, and a count under 3 means the stream broke for some other reason", accepted)
	}
	if got := reportedRunState(t, st, clusters, aliceTwin.ID, "alice", "bob"); got != "gone" {
		t.Fatalf("alice's own twin reads %s after her dispatch bound %s, want gone; the reclaim is how a dispatch takes over the run its twin abandoned, and a stream that reclaims nothing passes every refusal below", got, collide)
	}
	wantAliceRun := `owner="alice" cluster="alice's cluster" uid="uid-collide" adopted=false phase="RUNNING" message=""`
	if got := reportedRunState(t, st, clusters, aliceRun, "alice", "bob"); got != wantAliceRun {
		t.Fatalf("alice's dispatched run reads %s after her own submit report, want %s; it read %s before it, and nothing below is a refusal until her own patch has landed in her own tenant", got, wantAliceRun, aliceRunBefore)
	}

	for _, tc := range []struct {
		name string
		got  func() string
		want string
		why  string
	}{
		{"another tenant's twin carrying the uid the dispatch just bound",
			func() string { return reportedRunState(t, st, clusters, bobTwin.ID, "alice", "bob") }, bobTwinBefore,
			"the argo uid is the one correlation key a connector picks, so reusing another tenant's is free; alice's connector sent bob's uid, bob's namespace and bob's connector id, and the reclaim still compares against the tenant GetConnectorByID gave it"},
		{"another tenant's dispatched run named by its command id",
			func() string { return reportedRunState(t, st, clusters, bobRun, "alice", "bob") }, bobRunBefore,
			"command_id is the only routing field the wire carries, and pointing it at bob's dispatch has to miss before the reclaim is reached at all; runMatches scopes by owner and connector first, so another tenant's live command id and a stale one are the same miss"},
		{"the adopted rows the whole install holds",
			func() string { return fmt.Sprint(adoptedCensus()) },
			"[alice/alice's cluster/uid-a-poses-as-bob bob/bob's cluster/uid-collide]",
			"a StatusUpdate carries no owner field, so naming a tenant means the namespace or the argo instance being read as one; the row alice's watcher report minted is hers on her cluster, and bob's tenant neither gained a row nor lost one"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.got(); got != tc.want {
				t.Fatalf("%s: reads %s once alice's stream has closed, want %s; %s", tc.name, got, tc.want, tc.why)
			}
		})
	}

	// The one premise that cannot come first, because it consumes the two rows the cases above read.
	if n := report(connB, keyB, update("cmd-bob", collide, "data", "argo-bob")); n != 1 {
		t.Fatalf("bob's own submit report accepted = %d, want 1", n)
	}
	if got := reportedRunState(t, st, clusters, bobRun, "alice", "bob"); got == bobRunBefore {
		t.Fatalf("bob's own report on cmd-bob left his run reading %s, so cmd-bob named nothing alice could have hit and the case above refused an empty set", got)
	}
	if got := reportedRunState(t, st, clusters, bobTwin.ID, "alice", "bob"); got != "gone" {
		t.Fatalf("bob's own dispatch did not reclaim his twin, which reads %s; alice's stream was held off it by the tenant boundary only if bob's own is not, and his is the same uid on the same row", got)
	}
}

// adoptedRunsServer wires an RBAC-on server whose team grants uid the given coarse
// role, seeds a connector, and adopts one foreign run against it.
func adoptedRunsServer(t *testing.T, uid string, role authz.Role) (*Server, *store.Memory, auth.Store, string, store.Run) {
	t.Helper()
	st := store.NewMemory()
	as := auth.NewMemoryStore()
	if err := as.AddMember(context.Background(), auth.TeamMember{TeamID: uid, UserID: uid, Role: role}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, uid)
	run, err := st.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: uid, ConnectorID: connID,
		ArgoUID: "uid-1", SetArgoUID: "uid-1",
		SetArgoName: "nightly-etl-abc12", SetArgoNamespace: "data",
		Phase: "RUNNING", Adopt: true,
	})
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	s := &Server{Store: st, Connectors: st, Runs: st, Authz: BuildEmbeddedChecker(as, false, nil)}
	return s, st, as, connID, run
}

func adoptedList(t *testing.T, s *Server, uid string) []runSummary {
	t.Helper()
	w := httptest.NewRecorder()
	s.listAdoptedRuns(w, reqAs(http.MethodGet, "", uid))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/adopted status %d, body %s", w.Code, w.Body)
	}
	var out []runSummary
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

// TestAdoptedRunsHiddenFromPlainMembers: a run nobody dispatched has no owner to inherit from, so it would fall through to the team-wide read every other run rolls up to. It must not. An editor with no dispatch grant sees nothing and gets the same 404 a run in another team gets, so the list and the detail agree.
func TestAdoptedRunsHiddenFromPlainMembers(t *testing.T) {
	s, _, _, _, run := adoptedRunsServer(t, "u1", authz.RoleEditor)

	if got := adoptedList(t, s, "u1"); len(got) != 0 {
		t.Fatalf("an editor with no dispatch grant read %+v", got)
	}

	w := httptest.NewRecorder()
	r := reqAs(http.MethodGet, "", "u1")
	r.SetPathValue("id", run.ID)
	s.getRun(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET /api/runs/{id} status %d, want 404", w.Code)
	}
}

// TestAdoptedRunsVisibleToClusterAdmins covers the feature's main use: whoever
// administers the team's connectors sees their cluster's traffic as soon as the
// connector is added, with nothing to configure.
func TestAdoptedRunsVisibleToClusterAdmins(t *testing.T) {
	s, _, _, _, run := adoptedRunsServer(t, "u1", authz.RoleAdmin)

	got := adoptedList(t, s, "u1")
	if len(got) != 1 || got[0].ID != run.ID {
		t.Fatalf("admin read %+v, want the adopted run", got)
	}
	if !got[0].Adopted || got[0].Source != "" || got[0].ArgoName != "nightly-etl-abc12" {
		t.Fatalf("row does not say honestly where it came from: %+v", got[0])
	}

	w := httptest.NewRecorder()
	r := reqAs(http.MethodGet, "", "u1")
	r.SetPathValue("id", run.ID)
	s.getRun(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/{id} status %d, want 200", w.Code)
	}
}

// TestAdoptedRunsVisibleToDispatchGrantee is the other way in, and the reason the
// gate reuses namespace:dispatch: no coarse role rolls up to it, so being able to
// read a cluster dagweave does not run is always somebody's choice.
func TestAdoptedRunsVisibleToDispatchGrantee(t *testing.T) {
	s, _, as, connID, run := adoptedRunsServer(t, "u1", authz.RoleEditor)

	tuples, ok := as.(authz.TupleStore)
	if !ok {
		t.Fatal("auth memory store no longer carries grants")
	}
	if err := tuples.Put(context.Background(), authz.Object{Type: "connector", ID: connID},
		authz.RelationDispatcher, authz.Subject{UserID: "u1"}); err != nil {
		t.Fatalf("grant dispatcher: %v", err)
	}

	got := adoptedList(t, s, "u1")
	if len(got) != 1 || got[0].ID != run.ID {
		t.Fatalf("dispatch grantee read %+v, want the adopted run", got)
	}
}

// TestAdoptedRunsWithRBACOff covers the one case the gate cannot narrow: with no checker there is no role or grant to read, and every object in the install is already team-wide.
func TestAdoptedRunsWithRBACOff(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	if _, err := st.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: store.GlobalOwner, ConnectorID: connID,
		ArgoUID: "uid-1", SetArgoUID: "uid-1", Phase: "RUNNING", Adopt: true,
	}); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	s := &Server{Store: st, Connectors: st, Runs: st}

	if got := adoptedList(t, s, ""); len(got) != 1 {
		t.Fatalf("RBAC off read %+v, want the adopted run", got)
	}
}
