package store

import "testing"

func TestCommandQueueKeepsEnqueueOrder(t *testing.T) {
	m := NewMemory()
	// A backing WorkflowTemplate apply is enqueued ahead of its SubmitWorkflow.
	for _, id := range []string{"apply", "submit", "later"} {
		if err := m.EnqueueCommand(PendingCommand{CommandID: id, ConnectorID: "c1", Payload: []byte(id)}); err != nil {
			t.Fatalf("EnqueueCommand %s: %v", id, err)
		}
	}

	pending, err := m.PendingCommands()
	if err != nil {
		t.Fatalf("PendingCommands: %v", err)
	}
	want := []string{"apply", "submit", "later"}
	if len(pending) != len(want) {
		t.Fatalf("PendingCommands returned %d, want %d", len(pending), len(want))
	}
	for i, c := range pending {
		if c.CommandID != want[i] {
			t.Fatalf("PendingCommands[%d] = %q, want %q", i, c.CommandID, want[i])
		}
		if string(c.Payload) != want[i] {
			t.Fatalf("payload[%d] = %q, want %q", i, c.Payload, want[i])
		}
		if c.ConnectorID != "c1" {
			t.Fatalf("connector[%d] = %q, want c1", i, c.ConnectorID)
		}
		if c.CreatedAt.IsZero() {
			t.Fatalf("CreatedAt[%d] not stamped", i)
		}
	}
}

func TestDeleteCommandDropsOnlyThatCommand(t *testing.T) {
	m := NewMemory()
	for _, id := range []string{"a", "b"} {
		if err := m.EnqueueCommand(PendingCommand{CommandID: id, ConnectorID: "c1", Payload: []byte(id)}); err != nil {
			t.Fatalf("EnqueueCommand %s: %v", id, err)
		}
	}
	if err := m.DeleteCommand("a"); err != nil {
		t.Fatalf("DeleteCommand: %v", err)
	}
	// Deleting an already-delivered command stays a no-op, not an error.
	if err := m.DeleteCommand("a"); err != nil {
		t.Fatalf("DeleteCommand (repeat): %v", err)
	}

	pending, err := m.PendingCommands()
	if err != nil {
		t.Fatalf("PendingCommands: %v", err)
	}
	if len(pending) != 1 || pending[0].CommandID != "b" {
		t.Fatalf("PendingCommands = %+v, want just b", pending)
	}
}

func TestAckCommandRetiresOnlyTheSendersOwnCommand(t *testing.T) {
	m := NewMemory()
	if err := m.EnqueueCommand(PendingCommand{CommandID: "a", ConnectorID: "c1", Payload: []byte("a")}); err != nil {
		t.Fatalf("EnqueueCommand: %v", err)
	}

	// A command id is not a secret, so a receipt naming one queued elsewhere does nothing.
	if err := m.AckCommand("a", "c2"); err != nil {
		t.Fatalf("AckCommand (stranger): %v", err)
	}
	if pending, err := m.PendingCommands(); err != nil || len(pending) != 1 {
		t.Fatalf("after a stranger's receipt: %d rows (err %v), want 1", len(pending), err)
	}

	if err := m.AckCommand("a", "c1"); err != nil {
		t.Fatalf("AckCommand: %v", err)
	}
	// A receipt that raced a redelivery finds nothing left, which is not an error.
	if err := m.AckCommand("a", "c1"); err != nil {
		t.Fatalf("AckCommand (repeat): %v", err)
	}
	if pending, err := m.PendingCommands(); err != nil || len(pending) != 0 {
		t.Fatalf("after the receipt: %d rows (err %v), want 0", len(pending), err)
	}
}
