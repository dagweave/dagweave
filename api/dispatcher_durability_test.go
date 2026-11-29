// Restart durability of the connector command queue. A dispatch that answered 2xx must
// survive a restart before the connector's Commands stream drains it. A restart here is
// a second Dispatcher over the same CommandStore, as a new process sees against a shared
// database. The memory store is not itself durable; it stands in for the backend so the
// persist/restore path runs without a database. store/command_postgres_integration_test.go
// covers the real one.
package api

import (
	"errors"
	"os"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// restart returns a fresh Dispatcher over the same queue, as a new process would.
func restart(t *testing.T, cmds store.CommandStore) *Dispatcher {
	t.Helper()
	d := NewDispatcher()
	d.Store = cmds
	if err := d.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	return d
}

// dispatchServer wires a run-dispatch server over a store-backed dispatcher.
func dispatchServer(t *testing.T, st *store.Memory) (*Server, *Dispatcher, string, string) {
	t.Helper()
	d := NewDispatcher()
	d.Store = st
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	return s, d, connID, wfID
}

func TestAcknowledgedRunSurvivesRestart(t *testing.T) {
	st := store.NewMemory()
	s, _, connID, wfID := dispatchServer(t, st)

	runID, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil)
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	run, err := st.GetRun(runID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}

	// dagweave dies before the connector ever attaches its Commands stream.
	after := restart(t, st)

	cmds := after.drain(connID)
	if len(cmds) != 1 {
		t.Fatalf("after restart drained %d commands, want the acknowledged SubmitWorkflow", len(cmds))
	}
	if cmds[0].GetCommandId() != run.CommandID {
		t.Fatalf("restored command id = %q, want the run's %q", cmds[0].GetCommandId(), run.CommandID)
	}
	submit := cmds[0].GetSubmitWorkflow()
	if submit == nil {
		t.Fatalf("restored payload = %T, want SubmitWorkflow", cmds[0].GetPayload())
	}
	if len(submit.GetManifestYaml()) == 0 {
		t.Fatal("restored SubmitWorkflow carries no manifest")
	}
	if tgt := submit.GetTarget(); tgt.GetNamespace() != "argo" || tgt.GetArgoInstanceId() != "inst-1" {
		t.Fatalf("restored target = %+v, want namespace=argo instance=inst-1", tgt)
	}
}

func TestDeliveredCommandIsNotRedelivered(t *testing.T) {
	st := store.NewMemory()
	s, d, connID, wfID := dispatchServer(t, st)

	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	// The Commands stream drains and sends, then acknowledges the delivery.
	for _, cmd := range d.drain(connID) {
		d.Delivered(cmd.GetCommandId())
	}

	if cmds := restart(t, st).drain(connID); len(cmds) != 0 {
		t.Fatalf("after restart drained %d commands, want 0 (already delivered)", len(cmds))
	}
}

func TestCommandDrainedButNotSentIsRedelivered(t *testing.T) {
	st := store.NewMemory()
	s, d, connID, wfID := dispatchServer(t, st)

	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	// Drained, but the stream broke before the Send, so it hands the claim back.
	cmds := d.drain(connID)
	if len(cmds) != 1 {
		t.Fatal("nothing to drain")
	}
	d.Release(cmds)

	if cmds := restart(t, st).drain(connID); len(cmds) != 1 {
		t.Fatalf("after restart drained %d commands, want the undelivered one back", len(cmds))
	}
}

func TestReadCommandsAreRecordedButNotReplayed(t *testing.T) {
	st := store.NewMemory()
	d := NewDispatcher()
	d.Store = st

	// A read still has to reach the replica holding the stream, so it is recorded too.
	reads := []*connectorv1.Command{
		{CommandId: "r1", Payload: &connectorv1.Command_ListResources{ListResources: &connectorv1.ListResources{}}},
		{CommandId: "r2", Payload: &connectorv1.Command_ListSourceItems{ListSourceItems: &connectorv1.ListSourceItems{}}},
		{CommandId: "r3", Payload: &connectorv1.Command_GetSourceItem{GetSourceItem: &connectorv1.GetSourceItem{}}},
	}
	for _, cmd := range reads {
		if err := d.Enqueue("c1", cmd); err != nil {
			t.Fatalf("Enqueue %s: %v", cmd.GetCommandId(), err)
		}
	}

	pending, err := st.PendingCommands()
	if err != nil {
		t.Fatalf("PendingCommands: %v", err)
	}
	if len(pending) != 3 {
		t.Fatalf("recorded %d read commands, want 3", len(pending))
	}
	for _, p := range pending {
		if !p.Ephemeral {
			t.Fatalf("read command %s recorded as durable, so a restart would replay it", p.CommandID)
		}
	}
	if cmds := d.drain("c1"); len(cmds) != 3 {
		t.Fatalf("drained %d reads, want 3", len(cmds))
	}

	// Nothing waits for a read once its request is gone, so it is reaped, not replayed.
	if err := st.ReapStaleCommands(0); err != nil {
		t.Fatalf("ReapStaleCommands: %v", err)
	}
	pending, err = st.PendingCommands()
	if err != nil {
		t.Fatalf("PendingCommands: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d read commands survived the reaper, want 0", len(pending))
	}
}

// failingCommands is a CommandStore whose writes always fail.
type failingCommands struct{ store.CommandStore }

var errQueueDown = errors.New("command queue unavailable")

func (failingCommands) EnqueueCommand(store.PendingCommand) error { return errQueueDown }

func TestDispatchFailsWhenTheCommandCannotBeRecorded(t *testing.T) {
	st := store.NewMemory()
	s, d, connID, wfID := dispatchServer(t, st)
	d.Store = failingCommands{CommandStore: st}

	// No run id may come back: a 2xx here would promise work nobody holds.
	runID, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil)
	if !errors.Is(err, errQueueDown) {
		t.Fatalf("dispatchRun err = %v, want %v", err, errQueueDown)
	}
	if runID != "" {
		t.Fatalf("dispatchRun returned run id %q alongside an error", runID)
	}
	if cmds := d.drain(connID); len(cmds) != 0 {
		t.Fatalf("buffered %d commands after a failed record, want 0", len(cmds))
	}
}
