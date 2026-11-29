//go:build pg_integration

// Real-Postgres integration test for the connector command queue. The memory store
// round-trips a Go struct trivially, so only a real database with the embedded
// schema applied can catch a missing column, a BYTEA payload that does not survive
// the round trip, or a seq that fails to preserve enqueue order. Gated behind the
// pg_integration build tag (needs docker), so excluded from `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresCommandQueueIntegration -v
package store

import (
	"bytes"
	"testing"
)

func TestPostgresCommandQueueIntegration(t *testing.T) {
	p := startPostgres(t)

	// Binary payloads with NULs, because a Command is protobuf wire format.
	apply := []byte{0x0a, 0x00, 0xff, 0x01}
	submit := []byte{0x12, 0x00, 0x7f}
	if err := p.EnqueueCommand(PendingCommand{CommandID: "apply", ConnectorID: "c1", Payload: apply}); err != nil {
		t.Fatalf("EnqueueCommand apply: %v", err)
	}
	if err := p.EnqueueCommand(PendingCommand{CommandID: "submit", ConnectorID: "c1", Payload: submit}); err != nil {
		t.Fatalf("EnqueueCommand submit: %v", err)
	}

	pending, err := p.PendingCommands()
	if err != nil {
		t.Fatalf("PendingCommands: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("PendingCommands returned %d rows, want 2", len(pending))
	}
	if pending[0].CommandID != "apply" || pending[1].CommandID != "submit" {
		t.Fatalf("order = %s,%s, want apply,submit", pending[0].CommandID, pending[1].CommandID)
	}
	if !bytes.Equal(pending[0].Payload, apply) {
		t.Fatalf("apply payload = %x, want %x", pending[0].Payload, apply)
	}
	if pending[0].ConnectorID != "c1" || pending[0].CreatedAt.IsZero() {
		t.Fatalf("apply row = %+v, want connector c1 and a created_at", pending[0])
	}

	// Re-enqueuing the same command id must not duplicate the row.
	if err := p.EnqueueCommand(PendingCommand{CommandID: "apply", ConnectorID: "c1", Payload: apply}); err != nil {
		t.Fatalf("EnqueueCommand duplicate: %v", err)
	}
	if again, err := p.PendingCommands(); err != nil || len(again) != 2 {
		t.Fatalf("after duplicate: %d rows (err %v), want 2", len(again), err)
	}

	if err := p.DeleteCommand("apply"); err != nil {
		t.Fatalf("DeleteCommand: %v", err)
	}
	// Deleting an already-delivered command stays a no-op, not an error.
	if err := p.DeleteCommand("apply"); err != nil {
		t.Fatalf("DeleteCommand (repeat): %v", err)
	}
	left, err := p.PendingCommands()
	if err != nil {
		t.Fatalf("PendingCommands after delete: %v", err)
	}
	if len(left) != 1 || left[0].CommandID != "submit" {
		t.Fatalf("after delete = %+v, want just submit", left)
	}

	// A receipt retires a command only for the connector its row names.
	if err := p.AckCommand("submit", "c2"); err != nil {
		t.Fatalf("AckCommand (stranger): %v", err)
	}
	if after, err := p.PendingCommands(); err != nil || len(after) != 1 {
		t.Fatalf("after a stranger's receipt: %d rows (err %v), want 1", len(after), err)
	}
	if err := p.AckCommand("submit", "c1"); err != nil {
		t.Fatalf("AckCommand: %v", err)
	}
	// A receipt that raced a redelivery finds nothing left, which is not an error.
	if err := p.AckCommand("submit", "c1"); err != nil {
		t.Fatalf("AckCommand (repeat): %v", err)
	}
	if after, err := p.PendingCommands(); err != nil || len(after) != 0 {
		t.Fatalf("after the receipt: %d rows (err %v), want 0", len(after), err)
	}
}
