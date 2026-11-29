// Two hubs over one store, as with a second API replica. The connector holding the
// status stream reports to one replica, while the browser's EventSource may be on
// the other. These tests subscribe on A, publish on B and require the frame to
// arrive at A, so they fail if the bus wiring or the forward loop that re-reads the
// run is cut. The origin check has its own case, because a replica that
// re-published its own broadcast would send every browser the same frame twice.
package api

import (
	"context"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// newHub returns one replica's hub, wired to the shared bus and receiving.
func newHub(t *testing.T, st *store.Memory, instanceID string) *RunEvents {
	t.Helper()
	h := NewRunEvents()
	h.InstanceID = instanceID
	h.Bus = st
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := h.Start(ctx, st); err != nil {
		t.Fatalf("start hub %s: %v", instanceID, err)
	}
	return h
}

// seedPendingRun creates a PENDING run the connector can later report against.
func seedPendingRun(t *testing.T, st *store.Memory, owner, workflowID, commandID string) string {
	t.Helper()
	id, err := st.CreateRun(store.Run{
		OwnerID: owner, WorkflowID: workflowID, ConnectorID: "conn-1",
		CommandID: commandID, Phase: "PENDING", CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return id
}

// reportSucceeded patches the run the way ReportStatus does, and returns it.
func reportSucceeded(t *testing.T, st *store.Memory, owner, commandID string) store.Run {
	t.Helper()
	fin := time.Now()
	run, err := st.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: owner, ConnectorID: "conn-1", CommandID: commandID,
		Phase: "SUCCEEDED", FinishedAt: &fin,
	})
	if err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	return run
}

// awaitFrame takes the next frame, failing with what was being waited on.
func awaitFrame(t *testing.T, box *runMailbox, what string) RunEvent {
	t.Helper()
	ev, ok := nextFrame(box, 10*time.Second)
	if !ok {
		t.Fatalf("timed out waiting for %s", what)
	}
	return ev
}

func TestRunPublishedOnOneInstanceReachesRunSubscriberOnAnother(t *testing.T) {
	st := store.NewMemory()
	a := newHub(t, st, "replica-a")
	b := newHub(t, st, "replica-b")

	runID := seedPendingRun(t, st, "alice", "wf-1", "cmd-1")

	// The browser is on A, which the connector never reports to.
	ch, cancel := a.SubscribeRun(runID)
	defer cancel()

	// The connector's status stream lands on B.
	b.PublishRun(st, reportSucceeded(t, st, "alice", "cmd-1"))

	ev := awaitFrame(t, ch, "the frame B published to reach A's run subscriber")
	if ev.ID != runID || ev.WorkflowID != "wf-1" || ev.Phase != "SUCCEEDED" {
		t.Fatalf("frame = %+v, want run %s of wf-1 SUCCEEDED", ev, runID)
	}
	if ev.FinishedAt == nil {
		t.Fatalf("frame carries no finish time, so A did not re-read the run: %+v", ev)
	}
}

func TestRunPublishedOnOneInstanceReachesWorkflowSubscriberOnAnother(t *testing.T) {
	st := store.NewMemory()
	a := newHub(t, st, "replica-a")
	b := newHub(t, st, "replica-b")

	runID := seedPendingRun(t, st, "alice", "wf-1", "cmd-1")

	// An Executions list open on A, keyed by workflow and owner, not by run.
	ch, cancel := a.SubscribeWorkflow("wf-1", "alice")
	defer cancel()

	b.PublishRun(st, reportSucceeded(t, st, "alice", "cmd-1"))

	ev := awaitFrame(t, ch, "the frame B published to reach A's workflow subscriber")
	if ev.ID != runID || ev.Phase != "SUCCEEDED" {
		t.Fatalf("frame = %+v, want run %s SUCCEEDED", ev, runID)
	}
}

func TestPublishingInstanceDoesNotRepublishItsOwnBroadcast(t *testing.T) {
	st := store.NewMemory()
	a := newHub(t, st, "replica-a")
	b := newHub(t, st, "replica-b")

	runID := seedPendingRun(t, st, "alice", "wf-1", "cmd-1")

	// B both holds a subscriber and does the publishing.
	own, cancelOwn := b.SubscribeRun(runID)
	defer cancelOwn()
	other, cancelOther := a.SubscribeRun(runID)
	defer cancelOther()

	b.PublishRun(st, reportSucceeded(t, st, "alice", "cmd-1"))

	awaitFrame(t, own, "B's own subscriber to get the frame in process")
	// A's arrival means the broadcast has been round the loop, so B's would be here.
	awaitFrame(t, other, "the broadcast to reach A")
	time.Sleep(100 * time.Millisecond)
	if evs := own.take(); len(evs) > 0 {
		t.Fatalf("B republished its own broadcast: %+v", evs[0])
	}
}
