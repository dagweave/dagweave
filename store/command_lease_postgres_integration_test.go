//go:build pg_integration

// Real-Postgres integration test for the parts the Memory twin cannot vouch for:
// the FOR UPDATE SKIP LOCKED claim, the lease expiry that frees a dead replica's
// work, and the delete-as-you-read reply hand-off. Memory reimplements all three in
// Go, so only a real database with the embedded schema applied catches a missing
// column, an interval that does not compare the way it reads, or a claim two
// replicas can both win. Gated behind pg_integration (needs docker). Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresCommandLeaseIntegration -v
package store

import (
	"bytes"
	"testing"
	"time"
)

func TestPostgresCommandLeaseIntegration(t *testing.T) {
	p := startPostgres(t)

	first := []byte{0x0a, 0x00, 0xff}
	second := []byte{0x12, 0x00, 0x7f}
	if err := p.EnqueueCommand(PendingCommand{CommandID: "wft", ConnectorID: "c1", Payload: first}); err != nil {
		t.Fatalf("EnqueueCommand wft: %v", err)
	}
	if err := p.EnqueueCommand(PendingCommand{CommandID: "submit", ConnectorID: "c1", Payload: second}); err != nil {
		t.Fatalf("EnqueueCommand submit: %v", err)
	}
	// Another connector's work must never come back on this connector's claim.
	if err := p.EnqueueCommand(PendingCommand{CommandID: "other", ConnectorID: "c2", Payload: first}); err != nil {
		t.Fatalf("EnqueueCommand other: %v", err)
	}

	claimed, err := p.ClaimCommands([]string{"c1"}, "replica-a", time.Minute)
	if err != nil {
		t.Fatalf("ClaimCommands: %v", err)
	}
	if len(claimed) != 2 {
		t.Fatalf("claimed %d commands, want c1's 2", len(claimed))
	}
	// The WorkflowTemplate apply has to land before the run that references it.
	if claimed[0].CommandID != "wft" || claimed[1].CommandID != "submit" {
		t.Fatalf("claim order = %s,%s, want wft,submit", claimed[0].CommandID, claimed[1].CommandID)
	}
	if !bytes.Equal(claimed[0].Payload, first) {
		t.Fatalf("payload = %x, want %x", claimed[0].Payload, first)
	}

	// A live lease is what stops a second replica delivering the same command twice.
	stolen, err := p.ClaimCommands([]string{"c1"}, "replica-b", time.Minute)
	if err != nil {
		t.Fatalf("ClaimCommands (second replica): %v", err)
	}
	if len(stolen) != 0 {
		t.Fatalf("second replica claimed %d commands already leased to a live one, want 0", len(stolen))
	}

	// The stream got the apply away and broke on the run: one delivered, one handed back.
	if err := p.DeleteCommand("wft"); err != nil {
		t.Fatalf("DeleteCommand: %v", err)
	}
	if err := p.ReleaseCommand("submit"); err != nil {
		t.Fatalf("ReleaseCommand: %v", err)
	}
	reclaimed, err := p.ClaimCommands([]string{"c1"}, "replica-b", time.Minute)
	if err != nil {
		t.Fatalf("ClaimCommands after release: %v", err)
	}
	if len(reclaimed) != 1 || reclaimed[0].CommandID != "submit" {
		t.Fatalf("after release claimed %+v, want just submit", reclaimed)
	}

	// A zero lease is what a replica that died mid-delivery leaves behind.
	if _, err := p.ClaimCommands([]string{"c2"}, "replica-dead", 0); err != nil {
		t.Fatalf("ClaimCommands (dead replica): %v", err)
	}
	survivor, err := p.ClaimCommands([]string{"c2"}, "replica-b", time.Minute)
	if err != nil {
		t.Fatalf("ClaimCommands (survivor): %v", err)
	}
	if len(survivor) != 1 || survivor[0].CommandID != "other" {
		t.Fatalf("survivor reclaimed %+v, want the stranded other", survivor)
	}
}

// A reconnect leaves the replica the connector left holding a lease it can no
// longer deliver on, while the one it moved to drains the same queue. SKIP LOCKED
// alone hands the second replica the run while the WorkflowTemplate it
// references is still leased to the first, so the claim is a prefix: nothing goes
// out with an outstanding lease in front of it. Memory reimplements
// this in Go under one mutex, so only the real predicate is tested here.
func TestPostgresClaimStopsAtTheFirstLiveLeaseIntegration(t *testing.T) {
	p := startPostgres(t)

	if err := p.EnqueueCommand(PendingCommand{CommandID: "wft", ConnectorID: "c1", Payload: []byte{0x0a}}); err != nil {
		t.Fatalf("EnqueueCommand wft: %v", err)
	}

	// The old stream leases the apply and never reaches Delivered, so nothing releases it.
	stale, err := p.ClaimCommands([]string{"c1"}, "replica-a", time.Minute)
	if err != nil {
		t.Fatalf("ClaimCommands (old stream): %v", err)
	}
	if len(stale) != 1 || stale[0].CommandID != "wft" {
		t.Fatalf("the old stream claimed %+v, want just wft", stale)
	}

	// The apply ack times out, so the dispatch puts the run on the queue behind it.
	if err := p.EnqueueCommand(PendingCommand{CommandID: "submit", ConnectorID: "c1", Payload: []byte{0x12}}); err != nil {
		t.Fatalf("EnqueueCommand submit: %v", err)
	}
	blocked, err := p.ClaimCommands([]string{"c1"}, "replica-b", time.Minute)
	if err != nil {
		t.Fatalf("ClaimCommands (reconnected replica): %v", err)
	}
	if len(blocked) != 0 {
		t.Fatalf("the reconnected replica claimed %+v while wft was still leased: the run reaches Argo in front of the template it references", blocked)
	}

	// Another connector's queue has nothing outstanding, so this one must not stall it.
	if err := p.EnqueueCommand(PendingCommand{CommandID: "other", ConnectorID: "c2", Payload: []byte{0x1a}}); err != nil {
		t.Fatalf("EnqueueCommand other: %v", err)
	}
	elsewhere, err := p.ClaimCommands([]string{"c1", "c2"}, "replica-b", time.Minute)
	if err != nil {
		t.Fatalf("ClaimCommands (two connectors): %v", err)
	}
	if len(elsewhere) != 1 || elsewhere[0].CommandID != "other" {
		t.Fatalf("claimed %+v across two connectors, want just c2's other; the block is per connector", elsewhere)
	}

	// Once the old stream lets go, the whole queue goes out in enqueue order.
	if err := p.ReleaseCommand("wft"); err != nil {
		t.Fatalf("ReleaseCommand: %v", err)
	}
	freed, err := p.ClaimCommands([]string{"c1"}, "replica-b", time.Minute)
	if err != nil {
		t.Fatalf("ClaimCommands after release: %v", err)
	}
	if len(freed) != 2 || freed[0].CommandID != "wft" || freed[1].CommandID != "submit" {
		t.Fatalf("after the release claimed %+v, want wft then submit", freed)
	}
}

func TestPostgresCommandReplyIntegration(t *testing.T) {
	p := startPostgres(t)

	reply := []byte{0x0a, 0x00, 0xde, 0xad}
	if err := p.PutCommandReply("cmd-1", "conn-1", reply); err != nil {
		t.Fatalf("PutCommandReply: %v", err)
	}
	// A redelivered answer must not overwrite the one already waiting to be read.
	if err := p.PutCommandReply("cmd-1", "conn-1", []byte{0x99}); err != nil {
		t.Fatalf("PutCommandReply (duplicate): %v", err)
	}

	got, err := p.TakeCommandReplies([]string{"cmd-1", "cmd-absent"})
	if err != nil {
		t.Fatalf("TakeCommandReplies: %v", err)
	}
	if len(got) != 1 || !bytes.Equal(got["cmd-1"].Payload, reply) {
		t.Fatalf("took %v, want just cmd-1 = %x", got, reply)
	}
	// The connector that answered rides along, so the collecting replica can check it.
	if got["cmd-1"].ConnectorID != "conn-1" {
		t.Fatalf("reply connector = %q, want conn-1", got["cmd-1"].ConnectorID)
	}

	// Taking deletes, so exactly one replica can ever resolve a given waiter.
	again, err := p.TakeCommandReplies([]string{"cmd-1"})
	if err != nil {
		t.Fatalf("TakeCommandReplies (repeat): %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("a second take returned %v, want nothing", again)
	}
}

func TestPostgresReapStaleCommandsIntegration(t *testing.T) {
	p := startPostgres(t)

	if err := p.EnqueueCommand(PendingCommand{CommandID: "read", ConnectorID: "c1", Payload: []byte{0x01}, Ephemeral: true}); err != nil {
		t.Fatalf("EnqueueCommand read: %v", err)
	}
	if err := p.EnqueueCommand(PendingCommand{CommandID: "run", ConnectorID: "c1", Payload: []byte{0x02}}); err != nil {
		t.Fatalf("EnqueueCommand run: %v", err)
	}
	if err := p.PutCommandReply("stale", "conn-1", []byte{0x03}); err != nil {
		t.Fatalf("PutCommandReply: %v", err)
	}
	if err := p.PutConnectorRevocation("c-gone"); err != nil {
		t.Fatalf("PutConnectorRevocation: %v", err)
	}

	if err := p.ReapStaleCommands(0); err != nil {
		t.Fatalf("ReapStaleCommands: %v", err)
	}
	left, err := p.PendingCommands()
	if err != nil {
		t.Fatalf("PendingCommands: %v", err)
	}
	// A mutation is somebody's 2xx, so the reaper must never touch it.
	if len(left) != 1 || left[0].CommandID != "run" {
		t.Fatalf("after reap = %+v, want just the durable run command", left)
	}
	if got, err := p.TakeCommandReplies([]string{"stale"}); err != nil || len(got) != 0 {
		t.Fatalf("uncollected reply survived the reaper: %v (err %v)", got, err)
	}
	if got, err := p.TakeConnectorRevocations([]string{"c-gone"}); err != nil || len(got) != 0 {
		t.Fatalf("uncollected revocation survived the reaper: %v (err %v)", got, err)
	}
}

// A revocation crosses replicas exactly as a parked reply does: written by one, taken once.
func TestPostgresConnectorRevocationIntegration(t *testing.T) {
	p := startPostgres(t)

	if err := p.PutConnectorRevocation("c1"); err != nil {
		t.Fatalf("PutConnectorRevocation: %v", err)
	}
	// Two deletes racing must leave one row, not a duplicate-key error.
	if err := p.PutConnectorRevocation("c1"); err != nil {
		t.Fatalf("PutConnectorRevocation (duplicate): %v", err)
	}

	got, err := p.TakeConnectorRevocations([]string{"c1", "c-absent"})
	if err != nil {
		t.Fatalf("TakeConnectorRevocations: %v", err)
	}
	if len(got) != 1 || got[0] != "c1" {
		t.Fatalf("took %v, want just c1", got)
	}

	again, err := p.TakeConnectorRevocations([]string{"c1"})
	if err != nil {
		t.Fatalf("TakeConnectorRevocations (repeat): %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("a second take returned %v, want nothing", again)
	}
}

// The other column on connectors a replica writes for a replica it cannot see,
// and the other window a Go twin cannot vouch for: the refusal is dated by the
// database and the reader's window is turned into an interval by it too.
func TestPostgresOversizedReportIntegration(t *testing.T) {
	p := startPostgres(t)

	id, _, err := p.CreateConnector("acme", "cluster-1")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}

	seen, err := p.OversizedReportWithin(id, time.Minute)
	if err != nil {
		t.Fatalf("OversizedReportWithin (fresh): %v", err)
	}
	if seen {
		t.Fatal("a connector that has never had a report refused reports one; every timed-out read would blame a size")
	}

	if err := p.NoteOversizedReport(id); err != nil {
		t.Fatalf("NoteOversizedReport: %v", err)
	}
	if seen, err = p.OversizedReportWithin(id, time.Minute); err != nil || !seen {
		t.Fatalf("OversizedReportWithin a minute of the refusal = %v (err %v), want true", seen, err)
	}

	// A window that ended before the refusal, which is every later read.
	if seen, err = p.OversizedReportWithin(id, -time.Minute); err != nil || seen {
		t.Fatalf("a refusal a minute outside the window still reads as inside it: seen=%v err=%v", seen, err)
	}

	// A connector that is not there answers false rather than erroring the read.
	if seen, err = p.OversizedReportWithin("c-absent", time.Minute); err != nil || seen {
		t.Fatalf("OversizedReportWithin for an unknown connector = %v (err %v), want false, nil", seen, err)
	}
	if err := p.NoteOversizedReport("c-absent"); err != nil {
		t.Fatalf("NoteOversizedReport for an unknown connector: %v", err)
	}
}

func TestPostgresConnectorStreamLeaseIntegration(t *testing.T) {
	p := startPostgres(t)

	id, _, err := p.CreateConnector("acme", "cluster-1")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}

	held, err := p.ConnectorStreamHeld(id)
	if err != nil {
		t.Fatalf("ConnectorStreamHeld (fresh): %v", err)
	}
	if held {
		t.Fatal("a connector that has never opened a stream reports one held")
	}

	if err := p.HoldConnectorStream(id, "replica-a", time.Minute); err != nil {
		t.Fatalf("HoldConnectorStream: %v", err)
	}
	if held, err = p.ConnectorStreamHeld(id); err != nil || !held {
		t.Fatalf("ConnectorStreamHeld after a live hold = %v (err %v), want true", held, err)
	}

	// The stream moved to replica-b, so replica-a's teardown must not clear it.
	if err := p.HoldConnectorStream(id, "replica-b", time.Minute); err != nil {
		t.Fatalf("HoldConnectorStream (replica-b): %v", err)
	}
	if err := p.DropConnectorStream(id, "replica-a"); err != nil {
		t.Fatalf("DropConnectorStream (stale holder): %v", err)
	}
	if held, err = p.ConnectorStreamHeld(id); err != nil || !held {
		t.Fatalf("a stale replica's teardown cleared the live lease: held=%v err=%v", held, err)
	}

	// An interval that does not compare the way it reads is what this file is for.
	if err := p.HoldConnectorStream(id, "replica-b", -time.Minute); err != nil {
		t.Fatalf("HoldConnectorStream (expired): %v", err)
	}
	if held, err = p.ConnectorStreamHeld(id); err != nil || held {
		t.Fatalf("a lapsed lease still reads as held: held=%v err=%v", held, err)
	}

	if err := p.HoldConnectorStream(id, "replica-b", time.Minute); err != nil {
		t.Fatalf("HoldConnectorStream (retake): %v", err)
	}
	if err := p.DropConnectorStream(id, "replica-b"); err != nil {
		t.Fatalf("DropConnectorStream: %v", err)
	}
	if held, err = p.ConnectorStreamHeld(id); err != nil || held {
		t.Fatalf("the holder's own drop left the lease standing: held=%v err=%v", held, err)
	}

	// A connector that is not there answers false rather than erroring the dispatch.
	if held, err = p.ConnectorStreamHeld("c-absent"); err != nil || held {
		t.Fatalf("ConnectorStreamHeld for an unknown connector = %v (err %v), want false, nil", held, err)
	}
}
