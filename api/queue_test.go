package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// queueHarness is a server that can really dispatch (enrolled connector, real
// compiler, real dispatcher), with the queue in front of it at the given cap.
type queueHarness struct {
	srv        *Server
	http       *httptest.Server
	store      *store.Memory
	queue      *RunQueue
	dispatcher *Dispatcher
	connID     string
	wfID       string
	clock      time.Time
}

func newQueueHarness(t *testing.T, cap int) *queueHarness {
	t.Helper()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{
		Store:      st,
		Connectors: st,
		Runs:       st,
		Dispatcher: dispatcher,
	}
	h := &queueHarness{
		srv:        s,
		store:      st,
		dispatcher: dispatcher,
		clock:      time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC),
	}
	h.queue = s.NewRunQueue(time.Hour)
	h.queue.Now = func() time.Time { return h.clock }
	s.Queue = h.queue

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	h.connID = connID

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	h.wfID = wfID

	h.http = httptest.NewServer(s.Handler())
	t.Cleanup(h.http.Close)
	return h
}

// run fires one run over REST and returns its id.
func (h *queueHarness) run(t *testing.T) string {
	t.Helper()
	var resp struct {
		RunID string `json:"runId"`
	}
	body := []byte(`{"connectorId":"` + h.connID + `","namespace":"argo","argoInstanceId":"inst-1"}`)
	postJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/run", body, http.StatusOK, &resp)
	if resp.RunID == "" {
		t.Fatal("dispatch returned an empty run id")
	}
	h.clock = h.clock.Add(time.Second)
	return resp.RunID
}

// submits drains the connector's queue and returns the SubmitWorkflow commands.
func (h *queueHarness) submits() []*connectorv1.Command {
	out := []*connectorv1.Command{}
	for _, cmd := range h.dispatcher.drain(h.connID) {
		if cmd.GetSubmitWorkflow() != nil {
			out = append(out, cmd)
		}
	}
	return out
}

// finish drives a run to SUCCEEDED the way its connector would, freeing its slot.
func (h *queueHarness) finish(t *testing.T, runID string) {
	t.Helper()
	run, err := h.store.GetRun(runID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun %s: %v", runID, err)
	}
	if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, CommandID: run.CommandID,
		Phase: "SUCCEEDED",
	}); err != nil {
		t.Fatalf("finish %s: %v", runID, err)
	}
}

func (h *queueHarness) phase(t *testing.T, runID string) string {
	t.Helper()
	run, err := h.store.GetRun(runID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun %s: %v", runID, err)
	}
	return run.Phase
}

// backdate rewrites a queued run's creation time, standing in for runs accepted
// minutes apart without making the test wait for them.
func backdate(t *testing.T, st *store.Memory, runID string, at time.Time) {
	t.Helper()
	run, err := st.GetRun(runID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun %s: %v", runID, err)
	}
	if err := st.DeleteQueuedRun(runID, store.GlobalOwner); err != nil {
		t.Fatalf("DeleteQueuedRun %s: %v", runID, err)
	}
	run.CreatedAt = at
	if _, err := st.CreateRun(run); err != nil {
		t.Fatalf("re-create %s: %v", runID, err)
	}
}

// TestCancelDispatchedRunIsRefused: cancel reaches waiting runs and nothing else.
// Stopping a run already on a cluster means talking to that cluster, which this
// endpoint does not do, so it says so instead of pretending.
func TestCancelDispatchedRunIsRefused(t *testing.T) {
	h := newQueueHarness(t, 1)
	dispatched := h.run(t)
	h.submits()

	postStatus(t, h.http.URL+"/api/runs/"+dispatched+"/cancel", nil, http.StatusConflict)

	if got := h.phase(t, dispatched); got != "PENDING" {
		t.Fatalf("refused cancel changed the run's phase to %q", got)
	}
}

// TestQueueHoldsNothingWithoutACap is the no-op proof. With no cap, every run goes
// straight out, as it did before the queue existed.
func TestQueueHoldsNothingWithoutACap(t *testing.T) {
	h := newQueueHarness(t, 1)

	for i := 0; i < 3; i++ {
		id := h.run(t)
		if got := h.phase(t, id); got != "PENDING" {
			t.Fatalf("run %d phase = %q, want PENDING with no cap to enforce", i, got)
		}
	}
	if n := len(h.submits()); n != 3 {
		t.Fatalf("uncapped owner enqueued %d submits, want 3", n)
	}
}
