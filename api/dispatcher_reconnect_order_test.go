// The overlap a reconnect leaves behind: the connector has moved to a new replica
// while the old one still has a live subscriber and a command leased to it. Both
// replicas drain the same connector's queue, so a test that reconnects without
// overlapping the two streams proves nothing. Every test here arranges the overlap
// explicitly and then asks what the connector would have received.
package api

import (
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// enqueueApply puts the backing WorkflowTemplate on the queue, which is the first
// half of the ordered pair every run with a template reference produces: Argo
// rejects the Workflow at admission if the template it names is not resident yet.
func enqueueApply(t *testing.T, d *Dispatcher, connID string) {
	t.Helper()
	if err := d.Enqueue(connID, &connectorv1.Command{
		CommandId: "wft-apply",
		Payload: &connectorv1.Command_ApplyWorkflowTemplate{
			ApplyWorkflowTemplate: &connectorv1.ApplyWorkflowTemplate{},
		},
	}); err != nil {
		t.Fatalf("Enqueue the backing template apply: %v", err)
	}
}

// enqueueSubmit puts the run itself on the queue, the second half of the pair.
func enqueueSubmit(t *testing.T, d *Dispatcher, connID string) {
	t.Helper()
	if err := d.Enqueue(connID, &connectorv1.Command{
		CommandId: "run-submit",
		Payload:   &connectorv1.Command_SubmitWorkflow{SubmitWorkflow: &connectorv1.SubmitWorkflow{}},
	}); err != nil {
		t.Fatalf("Enqueue the run: %v", err)
	}
}

// commandIDs names what a drain came back with, so a failure says which commands
// went where rather than how many.
func commandIDs(cmds []*connectorv1.Command) []string {
	out := make([]string, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, c.GetCommandId())
	}
	return out
}

// A connector whose stream moves to another replica leaves the old one holding a
// command it can no longer deliver: nothing tells replica A, so its lease stands until
// it expires. Replica B must not step over that lease and take the run's SubmitWorkflow
// while the WorkflowTemplate it references is still ahead of it.
func TestTheReconnectedReplicaWillNotStepOverACommandTheOldStreamStillHolds(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	a := NewDispatcher()
	a.Store = st
	b := NewDispatcher()
	b.Store = st
	// A's connection died without a FIN, so it still believes it serves this connector.
	a.Subscribe(connID)
	b.Subscribe(connID)
	if !a.HasSubscriber(connID) || !b.HasSubscriber(connID) {
		t.Fatal("the two streams do not overlap, so nothing here can race")
	}

	enqueueApply(t, a, connID)

	// A leased it and has not reached Delivered, so it is neither delivered nor released.
	stale := a.drain(connID)
	if len(stale) != 1 || stale[0].GetCommandId() != "wft-apply" {
		t.Fatalf("the old stream claimed %v, want just the apply", commandIDs(stale))
	}

	// applyAckTimeout passes with no ack, so the dispatch records the install and enqueues the run.
	enqueueSubmit(t, b, connID)

	got := b.drain(connID)
	for _, cmd := range got {
		if cmd.GetCommandId() == "run-submit" {
			t.Fatalf("the reconnected replica delivered %v while wft-apply was still leased to the stream the connector left behind: the run reaches Argo in front of the WorkflowTemplate it references", commandIDs(got))
		}
	}

	// Holding the queue back is only correct if it lets go when the old stream breaks.
	a.Release(stale)
	drained := b.drain(connID)
	if len(drained) != 2 || drained[0].GetCommandId() != "wft-apply" || drained[1].GetCommandId() != "run-submit" {
		t.Fatalf("after the old stream let go the reconnected replica drained %v, want wft-apply then run-submit", commandIDs(drained))
	}
}

// The head of the queue holds back what is behind it, not what is in front of it:
// a command released back onto the queue must still be claimable even though a
// later one is leased, or a broken stream's work waits out a lease it precedes.
func TestACommandInFrontOfALiveLeaseIsStillClaimable(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	a := NewDispatcher()
	a.Store = st
	b := NewDispatcher()
	b.Store = st

	enqueueApply(t, a, connID)
	enqueueSubmit(t, a, connID)

	// A takes both and breaks after sending the run but before the apply.
	claimed := a.drain(connID)
	if len(claimed) != 2 {
		t.Fatalf("the first replica claimed %v, want both", commandIDs(claimed))
	}
	if err := st.ReleaseCommand("wft-apply"); err != nil {
		t.Fatalf("ReleaseCommand: %v", err)
	}

	got := b.drain(connID)
	if len(got) != 1 || got[0].GetCommandId() != "wft-apply" {
		t.Fatalf("the second replica drained %v, want the released wft-apply; a lease behind it must not hold it back", commandIDs(got))
	}
}

// A lease that has lapsed stops holding anything back, or a replica that died
// mid-send freezes its connector's queue rather than merely delaying it.
func TestALapsedLeaseHoldsNothingBack(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	dead := NewDispatcher()
	dead.Store = st
	// A zero TTL is what a replica that died mid-delivery leaves behind.
	dead.LeaseTTL = 0
	live := NewDispatcher()
	live.Store = st

	enqueueApply(t, dead, connID)
	if len(dead.drain(connID)) != 1 {
		t.Fatal("the dying replica did not claim the apply")
	}
	enqueueSubmit(t, live, connID)
	time.Sleep(time.Millisecond)

	got := live.drain(connID)
	if len(got) != 2 || got[0].GetCommandId() != "wft-apply" || got[1].GetCommandId() != "run-submit" {
		t.Fatalf("the survivor drained %v, want both in order; a lapsed lease must not block the queue behind it", commandIDs(got))
	}
}
