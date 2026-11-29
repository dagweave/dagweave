package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// callAs runs one handler as a signed-in user, with the path values the mux would have set.
func callAs(h http.HandlerFunc, method, target, uid string, pv map[string]string, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range pv {
		r.SetPathValue(k, v)
	}
	r = r.WithContext(contextWithUser(r.Context(), auth.User{ID: uid}))
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

type fakeArchive struct {
	updates []*connectorv1.StatusUpdate
	asked   []string
}

func (f *fakeArchive) ListArchived(_ context.Context, connectorID string, _ ArchiveQuery) ([]*connectorv1.StatusUpdate, error) {
	f.asked = append(f.asked, connectorID)
	return f.updates, nil
}

type fakeEvents struct{ events []PodEvent }

func (f fakeEvents) PodEvents(context.Context, store.Run, string) ([]PodEvent, error) {
	return f.events, nil
}

func archivedUpdate(uid, name, ns string, phase connectorv1.WorkflowPhase, at time.Time) *connectorv1.StatusUpdate {
	return &connectorv1.StatusUpdate{
		WorkflowRef: &connectorv1.WorkflowRef{Uid: uid, Name: name, Namespace: ns, ArgoInstanceId: "inst-1"},
		Phase:       phase,
		Nodes:       []*connectorv1.NodeStatus{{Id: name, Name: name, Phase: phase}},
		StartedAt:   timestamppb.New(at),
	}
}

func serving(t *testing.T, st *store.Memory, owner string, features ...string) string {
	t.Helper()
	id, _, err := st.CreateConnector(owner, "c")
	if err != nil {
		t.Fatal(err)
	}
	var fs []store.FeatureState
	for _, f := range features {
		fs = append(fs, store.FeatureState{Name: f, Enabled: true})
	}
	if err := st.TouchHeartbeat(id, "v1", []store.ServedInstance{{ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true, Features: fs}}, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSyncedArchiveRowsListBesideLiveRuns(t *testing.T) {
	st := store.NewMemory()
	conn := serving(t, st, store.GlobalOwner, featureArchive)
	now := time.Now()
	arch := &fakeArchive{updates: []*connectorv1.StatusUpdate{
		archivedUpdate("u-1", "etl-nightly-aaa", "data", connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED, now.Add(-time.Hour)),
		archivedUpdate("u-2", "report-bbb", "ops", connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED, now.Add(-2*time.Hour)),
	}}
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(), Archive: arch}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	if _, err := st.CreateRun(store.Run{OwnerID: store.GlobalOwner, ConnectorID: conn, WorkflowID: "wf-live", Phase: "RUNNING", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	var synced struct{ Synced int }
	postJSON(t, srv.URL+"/api/runs/archived/sync", nil, http.StatusOK, &synced)
	if synced.Synced != 2 {
		t.Fatalf("synced = %d, want 2", synced.Synced)
	}
	// A second sync updates the same rows rather than adding twins.
	postJSON(t, srv.URL+"/api/runs/archived/sync", nil, http.StatusOK, &synced)

	list := func(q string) []runSummary {
		t.Helper()
		var out []runSummary
		getJSON(t, srv.URL+"/api/runs?"+q, &out)
		return out
	}
	if got := list(""); len(got) != 1 || got[0].Archived {
		t.Fatalf("plain list = %+v, want only the live run", got)
	}
	all := list("archived=include")
	if len(all) != 3 || all[0].WorkflowID != "wf-live" {
		t.Fatalf("merged list = %+v, want live run first then two archived", all)
	}
	for _, r := range all[1:] {
		if !r.Archived {
			t.Errorf("row %s lost its archived mark", r.ArgoName)
		}
	}
	if got := list("archived=include&namespace=data"); len(got) != 1 || got[0].ArgoName != "etl-nightly-aaa" {
		t.Errorf("namespace filter = %+v", got)
	}
	if got := list("archived=include&namePrefix=report"); len(got) != 1 || got[0].ArgoName != "report-bbb" {
		t.Errorf("name prefix filter = %+v", got)
	}
	if got := list("archived=include&phase=failed"); len(got) != 1 || got[0].ArgoName != "report-bbb" {
		t.Errorf("phase filter = %+v", got)
	}
	var adopted []runSummary
	getJSON(t, srv.URL+"/api/runs/adopted", &adopted)
	if len(adopted) != 0 {
		t.Errorf("adopted list carries archived rows: %+v", adopted)
	}
	// The archived run opens with its graph.
	var detail runDetail
	getJSON(t, srv.URL+"/api/runs/"+all[1].ID, &detail)
	if !detail.Archived || len(detail.Nodes) != 1 || detail.PodEvents {
		t.Errorf("detail = archived %v nodes %d podEvents %v", detail.Archived, len(detail.Nodes), detail.PodEvents)
	}
}

func TestSyncArchiveCapabilityChecks(t *testing.T) {
	st := store.NewMemory()
	serving(t, st, store.GlobalOwner) // reports no archive toggle
	arch := &fakeArchive{}
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	postStatus(t, srv.URL+"/api/runs/archived/sync", nil, http.StatusNotImplemented)

	s.Archive = arch
	var out struct {
		Synced  int
		Skipped []string
	}
	postJSON(t, srv.URL+"/api/runs/archived/sync", nil, http.StatusOK, &out)
	if out.Synced != 0 || len(out.Skipped) != 1 || len(arch.asked) != 0 {
		t.Fatalf("sync = %+v asked %v, want the silent connector skipped and never asked", out, arch.asked)
	}
}

func TestSyncArchiveRefusesAUserWithoutRunRead(t *testing.T) {
	st := store.NewMemory()
	serving(t, st, "u1", featureArchive)
	arch := &fakeArchive{updates: []*connectorv1.StatusUpdate{archivedUpdate("u-1", "a", "n", connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED, time.Now())}}
	s := &Server{Store: st, Connectors: st, Runs: st, Archive: arch, Authz: allowing()}
	if w := callAs(s.syncArchive, http.MethodPost, "/api/runs/archived/sync", "u2", nil, ""); w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	// Allowed, but u1's cluster is not u2's: nothing is read from it.
	s.Authz = allowing(authz.ActionRunRead)
	w := callAs(s.syncArchive, http.MethodPost, "/api/runs/archived/sync", "u2", nil, "")
	if w.Code != http.StatusOK || len(arch.asked) != 0 {
		t.Fatalf("status %d, asked %v: a user outside the team reached the team's cluster", w.Code, arch.asked)
	}
}

func TestNodeEvents(t *testing.T) {
	st := store.NewMemory()
	conn := serving(t, st, "u1", featurePodEvents)
	silent := serving(t, st, "u1")
	ev := fakeEvents{events: []PodEvent{{Type: "Warning", Reason: "BackOff", Message: "Back-off restarting", Count: 3}}}
	s := &Server{Store: st, Connectors: st, Runs: st, PodEvents: ev, Authz: allowing(authz.ActionRunLogs)}
	seed := func(connector string, archived bool) string {
		nodes, _ := json.Marshal([]runNode{{ID: "n1", Name: "n1", Phase: "FAILED"}})
		id, err := st.CreateRun(store.Run{OwnerID: "u1", ConnectorID: connector, WorkflowID: "wf", Phase: "FAILED", Nodes: nodes, Archived: archived})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	get := func(uid, id, node string) *httptest.ResponseRecorder {
		return callAs(s.getNodeEvents, http.MethodGet, "/x", uid, map[string]string{"id": id, "nodeId": node}, "")
	}

	id := seed(conn, false)
	w := get("u1", id, "n1")
	var body struct{ Events []PodEvent }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK || len(body.Events) != 1 || body.Events[0].Reason != "BackOff" {
		t.Fatalf("events = %d %s", w.Code, w.Body)
	}
	if w := get("u1", id, "nope"); w.Code != http.StatusNotFound {
		t.Errorf("unknown node = %d, want 404", w.Code)
	}
	if w := get("u2", id, "n1"); w.Code != http.StatusNotFound {
		t.Errorf("user outside the team = %d, want 404", w.Code)
	}
	s.Authz = allowing(authz.ActionRunRead)
	if w := get("u1", id, "n1"); w.Code != http.StatusForbidden {
		t.Errorf("without run:logs = %d, want 403", w.Code)
	}
	s.Authz = allowing(authz.ActionRunLogs)
	if w := get("u1", seed(silent, false), "n1"); w.Code != http.StatusConflict {
		t.Errorf("connector without the toggle = %d, want 409", w.Code)
	}
	if w := get("u1", seed(conn, true), "n1"); w.Code != http.StatusConflict {
		t.Errorf("archived run = %d, want 409", w.Code)
	}
	s.PodEvents = nil
	if w := get("u1", id, "n1"); w.Code != http.StatusNotImplemented {
		t.Errorf("no source = %d, want 501", w.Code)
	}
}

func TestRetryOneStepSendsItsSelector(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startFailed(t, h)
	run, _ := h.store.GetRun(id, store.GlobalOwner)
	nodes, _ := json.Marshal([]runNode{{ID: "hello-abc-123", Name: "a", Phase: "FAILED"}, {ID: "hello-abc-456", Name: "b", Phase: "SUCCEEDED"}})
	if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, Phase: "FAILED", Nodes: nodes, CommandID: run.CommandID}); err != nil {
		t.Fatal(err)
	}
	seen := answerControls(t, h, true)

	postStatus(t, h.http.URL+"/api/runs/"+id+"/nodes/hello-abc-123/retry", nil, http.StatusNoContent)
	if len(*seen) != 1 || (*seen)[0].GetRetryWorkflow().GetNodeFieldSelector() != "id=hello-abc-123" || !(*seen)[0].GetRetryWorkflow().GetRestartSuccessful() {
		t.Fatalf("sent %v, want one retry selecting the step", *seen)
	}
	postStatus(t, h.http.URL+"/api/runs/"+id+"/nodes/hello-abc-456/retry", nil, http.StatusConflict)
	postStatus(t, h.http.URL+"/api/runs/"+id+"/nodes/ghost/retry", nil, http.StatusConflict)
}

func TestRetryOneStepRefusals(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Runs: st, Authz: allowing(authz.ActionWorkflowRun)}
	nodes, _ := json.Marshal([]runNode{{ID: "n1", Phase: "FAILED"}})
	id, _ := st.CreateRun(store.Run{OwnerID: "u1", WorkflowID: "wf", Phase: "FAILED", Nodes: nodes})
	pv := map[string]string{"id": id, "nodeId": "n1"}
	if w := callAs(s.retryRunNode, http.MethodPost, "/x", "u2", pv, ""); w.Code != http.StatusNotFound {
		t.Errorf("user outside the team = %d, want 404", w.Code)
	}
	s.Authz = allowing(authz.ActionRunRead)
	if w := callAs(s.retryRunNode, http.MethodPost, "/x", "u1", pv, ""); w.Code != http.StatusForbidden {
		t.Errorf("without workflow:run = %d, want 403", w.Code)
	}
}

func TestRunTreeShowsParentAndChildren(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Runs: st, Dispatcher: NewDispatcher()}
	mk := func(owner, parent string, ago time.Duration) string {
		id, err := st.CreateRun(store.Run{OwnerID: owner, WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: time.Now().Add(-ago)})
		if err != nil {
			t.Fatal(err)
		}
		if parent != "" {
			if err := st.SetRunParent(id, owner, parent); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	parent := mk(store.GlobalOwner, "", 3*time.Minute)
	c1 := mk(store.GlobalOwner, parent, 2*time.Minute)
	c2 := mk(store.GlobalOwner, parent, time.Minute)
	mk(store.GlobalOwner, "", 0) // unrelated
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	for _, from := range []string{parent, c1, c2} {
		var tree struct {
			RootID string
			Runs   []runSummary
		}
		getJSON(t, srv.URL+"/api/runs/"+from+"/tree", &tree)
		if tree.RootID != parent || len(tree.Runs) != 3 {
			t.Fatalf("tree from %s = root %s, %d runs; want %s with 3", from, tree.RootID, len(tree.Runs), parent)
		}
		for _, r := range tree.Runs[1:] {
			if r.ParentRunID != parent {
				t.Errorf("child %s names parent %q", r.ID, r.ParentRunID)
			}
		}
	}
}

func TestRunTreeRefusals(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Runs: st, Authz: allowing(authz.ActionRunRead)}
	id, _ := st.CreateRun(store.Run{OwnerID: "u1", WorkflowID: "wf", Phase: "SUCCEEDED"})
	pv := map[string]string{"id": id}
	if w := callAs(s.runTree, http.MethodGet, "/x", "u2", pv, ""); w.Code != http.StatusNotFound {
		t.Errorf("user outside the team = %d, want 404", w.Code)
	}
	s.Authz = allowing()
	if w := callAs(s.runTree, http.MethodGet, "/x", "u1", pv, ""); w.Code != http.StatusForbidden {
		t.Errorf("without run:read = %d, want 403", w.Code)
	}
}

func TestRunWorkflowLinksItsParent(t *testing.T) {
	h := newQueueHarness(t, 5)
	parent := h.run(t)
	var out map[string]string
	postJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/run", []byte(`{"connectorId":"`+h.connID+`","namespace":"argo","parentRunId":"`+parent+`"}`), http.StatusOK, &out)
	child, err := h.store.GetRun(out["runId"], store.GlobalOwner)
	if err != nil || child.ParentRunID != parent {
		t.Fatalf("child = %+v err %v, want parent %s", child, err, parent)
	}
	postJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/run", []byte(`{"connectorId":"`+h.connID+`","namespace":"argo","parentRunId":"nope"}`), http.StatusNotFound, nil)
}
