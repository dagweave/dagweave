// Store.Get is the owner scoping for every workflow read this package makes, and on the eleven routes below it is the only one: authorize() decides a role, not a row, it is a no-op with RBAC off (the default), and publish never asks it about the workflow at all. Each leg runs bob's own workflow through the same handler first, so a 404 on alice's id cannot come from an unenrolled connector, an IR that will not compile or a fixture that was never built, only from the guard.
package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// wfReqAs is a request from uid with {id} bound the way the mux would bind it.
func wfReqAs(method, uid, wfID, body string) *http.Request {
	r := reqAs(method, body, uid)
	r.SetPathValue("id", wfID)
	return r
}

// doneReq hands r an already-cancelled context so an SSE loop returns at once.
func doneReq(r *http.Request) *http.Request {
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	return r.WithContext(ctx)
}

// ownedIDs is the set of workflow ids owner holds, for proving a refusal left nothing behind.
func ownedIDs(t *testing.T, st *store.Memory, owner string) map[string]bool {
	out := map[string]bool{}
	for _, s := range mustList(t, st, owner) {
		out[s.ID] = true
	}
	return out
}

// failedRunOf stores one owner's failed run of a workflow, root cause and all.
func failedRunOf(t *testing.T, st *store.Memory, owner, wfID, rootCause string) store.Run {
	t.Helper()
	id, err := st.CreateRun(store.Run{
		OwnerID: owner, WorkflowID: wfID, Phase: "FAILED",
		RootCauseNode: "step-1", RootCauseMessage: rootCause, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("CreateRun for %s: %v", owner, err)
	}
	run, err := st.GetRun(id, owner)
	if err != nil {
		t.Fatalf("GetRun for %s: %v", owner, err)
	}
	return run
}

// cronIR compiles to a CronWorkflow, the only document deploy-schedule will apply.
func cronIR(name string) []byte {
	return fmt.Appendf(nil,
		`{"workflowId":%q,"name":%q,"kind":"CronWorkflow","cron":{"schedule":"0 * * * *"},"nodes":[],"edges":[]}`,
		name, name)
}

func TestWorkflowReadsAreOwnerScoped(t *testing.T) {
	st := store.NewMemory()
	d := NewDispatcher()
	pub := &fakePublisher{}
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Schedules: st,
		Dispatcher: d, Events: NewRunEvents(), Publisher: pub}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	aliceWF, err := st.Create(ir, "alice's graph", "", "alice")
	if err != nil {
		t.Fatalf("Create alice's workflow: %v", err)
	}
	bobWF, err := st.Create(ir, "bob's graph", "", "bob")
	if err != nil {
		t.Fatalf("Create bob's workflow: %v", err)
	}
	aliceCron, err := st.Create(cronIR("alice-hourly"), "alice's schedule", "", "alice")
	if err != nil {
		t.Fatalf("Create alice's schedule: %v", err)
	}
	bobCron, err := st.Create(cronIR("bob-hourly"), "bob's schedule", "", "bob")
	if err != nil {
		t.Fatalf("Create bob's schedule: %v", err)
	}

	// Enrolled and bob's own, so the bind and dispatch legs turn on nothing else.
	bobConn, _ := enrolledOwnedConnector(t, st, "bob")
	runBody := `{"connectorId":"` + bobConn + `","namespace":"argo","argoInstanceId":"inst-1"}`
	triggerBody := func(wfID string) string {
		return `{"workflowId":"` + wfID + `","connectorId":"` + bobConn +
			`","namespace":"argo","type":"manual","enabled":true}`
	}
	// A PAT in the body with no App configured is the fallback path, which asks nothing of the caller.
	publishBody := func(repo string) string {
		return `{"repo":"` + repo + `","path":"workflows/hello.yaml","branch":"main","mode":"pr","token":"ghp_test"}`
	}

	t.Run("GET /api/workflows/{id}", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.getWorkflow(w, wfReqAs(http.MethodGet, "alice", aliceWF, ""))
		if w.Code != http.StatusOK || w.Body.Len() == 0 {
			t.Fatalf("alice reading her own workflow = %d %s; the refusal below would prove nothing", w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		s.getWorkflow(w, wfReqAs(http.MethodGet, "bob", aliceWF, ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob reading alice's workflow by id = %d with %d bytes of her IR in the body, want 404; the store's owner clause is the only thing in the way", w.Code, w.Body.Len())
		}
	})

	t.Run("POST /api/triggers", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.createTrigger(w, reqAs(http.MethodPost, triggerBody(bobWF), "bob"))
		if w.Code != http.StatusOK {
			t.Fatalf("bob binding a trigger to his own workflow = %d %s; the refusal below would prove nothing", w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		s.createTrigger(w, reqAs(http.MethodPost, triggerBody(aliceWF), "bob"))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob binding a trigger to alice's workflow = %d, want 404; the same connector took the bind above, so only Store.Get can refuse this one and a bound trigger fires her graph on his cluster", w.Code)
		}
	})

	// An empty list is a claim about the workflow, so on these two a non-404 refusal is a lie.
	t.Run("GET /api/workflows/{id}/triggers", func(t *testing.T) {
		cron := func(owner, wfID string) store.Trigger {
			return store.Trigger{OwnerID: owner, WorkflowID: wfID, ConnectorID: bobConn,
				Namespace: "argo", ArgoInstanceID: "inst-1", Type: "cron", CronSpec: "0 * * * *", Enabled: true}
		}
		if _, err := st.CreateTrigger(cron("alice", aliceWF)); err != nil {
			t.Fatalf("CreateTrigger for alice: %v", err)
		}
		bobTrigger, err := st.CreateTrigger(cron("bob", bobWF))
		if err != nil {
			t.Fatalf("CreateTrigger for bob: %v", err)
		}

		w := httptest.NewRecorder()
		s.listWorkflowTriggers(w, wfReqAs(http.MethodGet, "bob", bobWF, ""))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), bobTrigger) {
			t.Fatalf("bob listing his own workflow's triggers = %d %s, want his trigger %s; the refusal below would prove nothing", w.Code, w.Body.String(), bobTrigger)
		}

		w = httptest.NewRecorder()
		s.listWorkflowTriggers(w, wfReqAs(http.MethodGet, "bob", aliceWF, ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob listing triggers on alice's workflow = %d %s, want 404; alice has a cron on it, so the only two answers this route can give bob are a 404 and the lie that her workflow exists and fires nothing", w.Code, strings.TrimSpace(w.Body.String()))
		}
	})

	t.Run("GET /api/workflows/{id}/runs", func(t *testing.T) {
		aliceRun := failedRunOf(t, st, "alice", aliceWF, "alice's step exited 1")
		bobRun := failedRunOf(t, st, "bob", bobWF, "bob's step exited 1")

		w := httptest.NewRecorder()
		s.listWorkflowRuns(w, wfReqAs(http.MethodGet, "bob", bobWF, ""))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), bobRun.ID) {
			t.Fatalf("bob listing his own workflow's runs = %d %s, want his run %s; the refusal below would prove nothing", w.Code, w.Body.String(), bobRun.ID)
		}

		w = httptest.NewRecorder()
		s.listWorkflowRuns(w, wfReqAs(http.MethodGet, "bob", aliceWF, ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob listing runs on alice's workflow = %d %s, want 404; her run %s failed on it, so a 200 here reports no failures on a workflow that has one", w.Code, strings.TrimSpace(w.Body.String()), aliceRun.ID)
		}
	})

	// The picker and the summary, where the refusal hands back the caller's own infrastructure.
	t.Run("GET /api/workflows/{id}/clusters", func(t *testing.T) {
		if err := st.TouchHeartbeat(bobConn, "v1",
			[]store.ServedInstance{{ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true}}, nil, "online"); err != nil {
			t.Fatalf("TouchHeartbeat: %v", err)
		}

		w := httptest.NewRecorder()
		s.listRunClusters(w, wfReqAs(http.MethodGet, "bob", bobWF, ""))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), bobConn) {
			t.Fatalf("bob asking where his own workflow could run = %d %s, want his connector %s; the refusal below would prove nothing", w.Code, w.Body.String(), bobConn)
		}

		w = httptest.NewRecorder()
		s.listRunClusters(w, wfReqAs(http.MethodGet, "bob", aliceWF, ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob asking where alice's workflow could run = %d, want 404", w.Code)
		}
		if strings.Contains(w.Body.String(), bobConn) {
			t.Fatalf("a question about alice's workflow was answered with bob's own connector %s and the namespace it serves: %s", bobConn, w.Body.String())
		}
	})

	t.Run("GET /api/workflows/{id}/metrics", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.workflowMetrics(w, wfReqAs(http.MethodGet, "bob", bobWF, ""))
		if w.Code != http.StatusOK {
			t.Fatalf("bob reading his own workflow's metrics = %d %s; the refusal below would prove nothing", w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		s.workflowMetrics(w, wfReqAs(http.MethodGet, "bob", aliceWF, ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob reading metrics on alice's workflow = %d %s, want 404; her run failed on it, and a zeroed aggregate reports a workflow with nothing wrong", w.Code, strings.TrimSpace(w.Body.String()))
		}
	})

	t.Run("GET /api/workflows/{id}/runs/events", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.workflowRunEventsStream(w, doneReq(wfReqAs(http.MethodGet, "bob", bobWF, "")))
		if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
			t.Fatalf("bob subscribing to his own workflow = %d %q, want an event stream; the refusal below would prove nothing", w.Code, ct)
		}

		w = httptest.NewRecorder()
		s.workflowRunEventsStream(w, doneReq(wfReqAs(http.MethodGet, "bob", aliceWF, "")))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob subscribing to run events on alice's workflow = %d, want 404; Store.Get is the whole of the owner scoping on the subscribe", w.Code)
		}
	})

	// Older builds seeded the bundled examples under GlobalOwner, and GET /api/blueprints publishes their ids.
	t.Run("GET /api/workflows/{id}/runs/events on an empty-owner workflow", func(t *testing.T) {
		unowned, err := st.Create(ir, "bundled example", "", store.GlobalOwner)
		if err != nil {
			t.Fatalf("Create the empty-owner workflow: %v", err)
		}
		w := httptest.NewRecorder()
		s.workflowRunEventsStream(w, doneReq(wfReqAs(http.MethodGet, "bob", unowned, "")))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob subscribing to an empty-owner workflow = %d, want 404; a row with no owner is nobody's", w.Code)
		}
	})

	t.Run("POST /api/workflows/{id}/run", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.runWorkflow(w, wfReqAs(http.MethodPost, "bob", bobWF, runBody))
		if w.Code != http.StatusOK {
			t.Fatalf("bob running his own workflow = %d %s; the refusal below would prove nothing", w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		s.runWorkflow(w, wfReqAs(http.MethodPost, "bob", aliceWF, runBody))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob dispatching alice's workflow = %d, want 404; the connector and the IR both worked above, so only Store.Get stands between her graph and a submit on his cluster", w.Code)
		}
		runs, err := st.ListRuns("bob")
		if err != nil {
			t.Fatalf("ListRuns: %v", err)
		}
		for _, r := range runs {
			if r.WorkflowID == aliceWF {
				t.Fatalf("bob holds run %s of alice's workflow", r.ID)
			}
		}
	})

	// The PAT path calls authorize nothing at all, so here the read is the whole boundary.
	t.Run("POST /api/workflows/{id}/publish", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.publish(w, wfReqAs(http.MethodPost, "bob", bobWF, publishBody("acme/bobs-repo")))
		if w.Code != http.StatusOK {
			t.Fatalf("bob publishing his own workflow = %d %s; the refusal below would prove nothing", w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		s.publish(w, wfReqAs(http.MethodPost, "bob", aliceWF, publishBody("acme/bobs-exfil")))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob publishing alice's workflow = %d, want 404; the same body pushed his own graph above, and nothing on this route ever asks authorize about the workflow, so Store.Get is the entire access control", w.Code)
		}
		if pub.got.Repo == "acme/bobs-exfil" {
			t.Fatalf("alice's IR was compiled and pushed to %s, a repo bob named", pub.got.Repo)
		}
	})

	t.Run("POST /api/workflows/{id}/duplicate", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.duplicateWorkflow(w, wfReqAs(http.MethodPost, "bob", bobWF, ""))
		if w.Code != http.StatusOK {
			t.Fatalf("bob duplicating his own workflow = %d %s; the refusal below would prove nothing", w.Code, w.Body.String())
		}
		before := ownedIDs(t, st, "bob")

		w = httptest.NewRecorder()
		s.duplicateWorkflow(w, wfReqAs(http.MethodPost, "bob", aliceWF, ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob duplicating alice's workflow = %d, want 404; the create gate and the quota both let his own copy through above, so only Store.Get can refuse this one", w.Code)
		}
		for id := range ownedIDs(t, st, "bob") {
			if !before[id] {
				t.Fatalf("bob owns a new workflow %s, a permanent copy of alice's graph", id)
			}
		}
	})

	t.Run("POST /api/workflows/{id}/deploy-schedule", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.deploySchedule(w, wfReqAs(http.MethodPost, "bob", bobCron, runBody))
		if w.Code != http.StatusOK {
			t.Fatalf("bob deploying his own schedule = %d %s; the refusal below would prove nothing", w.Code, w.Body.String())
		}
		d.drain(bobConn)

		w = httptest.NewRecorder()
		s.deploySchedule(w, wfReqAs(http.MethodPost, "bob", aliceCron, runBody))
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob deploying alice's schedule = %d, want 404; the connector took his own schedule above and a missing connector is a 404 too, so only Store.Get can refuse this one", w.Code)
		}
		if cmds := d.drain(bobConn); len(cmds) != 0 {
			t.Fatalf("a refused deploy still enqueued %d commands for bob's connector", len(cmds))
		}
		installed, err := st.ListSchedules("bob")
		if err != nil {
			t.Fatalf("ListSchedules: %v", err)
		}
		for _, sch := range installed {
			if sch.WorkflowID == aliceCron {
				t.Fatalf("bob holds a standing schedule %q of alice's workflow", sch.Name)
			}
		}
	})
}
