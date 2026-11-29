// What retires a command from the durable queue. stream.Send returning nil says the
// kernel took the bytes and nothing about who read them: a stream whose client had
// gone could claim a command, send it into a socket nobody was draining, and delete
// the row. A receipt from the connector retires the row instead.
package api

import (
	"context"
	"crypto/rand"
	"net/http"
	"testing"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// attachConnector opens a Commands stream over hc and feeds what it receives down
// the returned channel. acks is the connector's promise to receipt every command.
// The detach func waits for the registration to clear, so the next attach cannot
// be satisfied by this stream.
func (f *deployFixture) attachConnector(t *testing.T, hc *http.Client, acks bool) (<-chan *connectorv1.Command, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.connID, AcksCommands: acks})
	req.Header().Set("Authorization", bearerFor(t, f.priv, f.connID))
	got := make(chan *connectorv1.Command, 8)
	go func() {
		stream, err := client.Commands(ctx, req)
		if err != nil {
			return
		}
		defer func() { _ = stream.Close() }()
		for stream.Receive() {
			got <- stream.Msg()
		}
	}()
	waitFor(t, "the connector's stream to attach", func() bool { return f.d.HasSubscriber(f.connID) })
	return got, func() {
		cancel()
		waitFor(t, "the connector's stream to end", func() bool { return !f.d.HasSubscriber(f.connID) })
	}
}

// attachDeafAckingConnector is attachDeafConnector for a connector that promises
// receipts: the stream is live and the far side never reads. It returns the socket
// counter, because bytes arriving at the client's connection is the only evidence
// available here that the server's Send happened at all.
func (f *deployFixture) attachDeafAckingConnector(t *testing.T) (*wireCounter, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	w := &wireCounter{}
	hc, closeIdle := h2cTransport(w)
	t.Cleanup(closeIdle)
	client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.connID, AcksCommands: true})
	req.Header().Set("Authorization", bearerFor(t, f.priv, f.connID))
	go func() {
		stream, err := client.Commands(ctx, req)
		if err != nil {
			return
		}
		defer func() { _ = stream.Close() }()
		<-ctx.Done() // Receive is never called: whatever arrives sits in the buffer.
	}()
	waitFor(t, "the deaf connector's stream to attach", func() bool { return f.d.HasSubscriber(f.connID) })
	return w, func() {
		cancel()
		waitFor(t, "the deaf connector's stream to end", func() bool { return !f.d.HasSubscriber(f.connID) })
	}
}

// reportReceipt is the connector telling dagweave a command reached it, on the
// stream the connector really sends it on.
func (f *deployFixture) reportReceipt(t *testing.T, commandID string) {
	t.Helper()
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.srv.URL)
	rs := client.ReportStatus(context.Background())
	rs.RequestHeader().Set("Authorization", bearerFor(t, f.priv, f.connID))
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId:      commandID,
		CommandReceipt: &connectorv1.CommandReceipt{},
	}); err != nil {
		t.Fatalf("send the receipt: %v", err)
	}
	if _, err := rs.CloseAndReceive(); err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
}

// bulkySubmit is a durable command big enough that its arrival at the client is
// unmistakable on the socket counter, and random so the channel's gzip cannot
// shrink it back into the noise of a settings frame.
func bulkySubmit(t *testing.T, commandID string) *connectorv1.Command {
	t.Helper()
	manifest := make([]byte, 4096)
	if _, err := rand.Read(manifest); err != nil {
		t.Fatalf("read random: %v", err)
	}
	return &connectorv1.Command{
		CommandId: commandID,
		Payload: &connectorv1.Command_SubmitWorkflow{
			SubmitWorkflow: &connectorv1.SubmitWorkflow{ManifestYaml: manifest},
		},
	}
}

// bulkySubmitOnTheWire is how much of one has to cross the socket before the send
// is beyond doubt; no framing or flow-control chatter comes close.
const bulkySubmitOnTheWire = 2048

// A stream whose client has gone claims a run's SubmitWorkflow, sends it into a
// socket nobody is reading, and the connector that reconnects a millisecond later
// has to get it. Deleting the row on the send would leave the run at PENDING forever.
func TestACommandSentAtAGoneStreamReachesTheNextOne(t *testing.T) {
	f := newDeployFixture(t)
	w, detach := f.attachDeafAckingConnector(t)

	before := w.down.Load()
	if err := f.d.Enqueue(f.connID, bulkySubmit(t, "submit-into-the-void")); err != nil {
		t.Fatalf("Enqueue the submit: %v", err)
	}
	// The send really happened, so this is not passing on a command that was never sent.
	waitFor(t, "the submit to cross the abandoned socket", func() bool {
		return w.down.Load()-before > bulkySubmitOnTheWire
	})
	detach()

	// The connector is back, on a stream somebody is reading.
	got, detachNext := f.attachConnector(t, http.DefaultClient, true)
	defer detachNext()
	cmd := nextCommand(t, got, "the submit the abandoned stream swallowed")
	if cmd.GetCommandId() != "submit-into-the-void" {
		t.Fatalf("the reconnected connector got %q, want the submit", cmd.GetCommandId())
	}
}

// The send retires nothing; only the receipt does. Deleting on send and merely
// redelivering faster fails here.
func TestAnAckingStreamHoldsTheCommandUntilTheReceipt(t *testing.T) {
	f := newDeployFixture(t)
	got, detach := f.attachConnector(t, http.DefaultClient, true)
	defer detach()

	if err := f.d.Enqueue(f.connID, bulkySubmit(t, "submit-awaiting-receipt")); err != nil {
		t.Fatalf("Enqueue the submit: %v", err)
	}
	nextCommand(t, got, "the submit the connector was sent")

	if n := f.queueLen(t); n != 1 {
		t.Fatalf("%d commands left on the queue, want the submit held until the connector confirms it", n)
	}
	f.reportReceipt(t, "submit-awaiting-receipt")
	waitFor(t, "the receipt to retire the command", func() bool { return f.queueLen(t) == 0 })
}

// A connector too old to promise receipts keeps the send-retires behaviour, so the
// promise is per stream. Parking its commands behind a receipt that is never coming
// would break every install that has not upgraded.
func TestAStreamThatPromisesNoReceiptKeepsTheDeleteOnSend(t *testing.T) {
	f := newDeployFixture(t)
	got, detach := f.attachConnector(t, http.DefaultClient, false)
	defer detach()

	if err := f.d.Enqueue(f.connID, bulkySubmit(t, "submit-from-an-old-connector")); err != nil {
		t.Fatalf("Enqueue the submit: %v", err)
	}
	nextCommand(t, got, "the submit the connector was sent")
	waitFor(t, "the send to retire the command", func() bool { return f.queueLen(t) == 0 })
}

// The check every Resolve on this path already makes, on the one message that
// deletes durable work. A command id is not a secret and the sender is the only
// authenticated thing in the message.
func TestAReceiptFromAnotherConnectorLeavesTheCommandQueued(t *testing.T) {
	f := newDeployFixture(t)
	stranger, strangerKey := enrolledOwnedConnector(t, f.st, store.GlobalOwner)

	if err := f.d.Enqueue(f.connID, bulkySubmit(t, "submit-somebody-else-claims")); err != nil {
		t.Fatalf("Enqueue the submit: %v", err)
	}
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.srv.URL)
	rs := client.ReportStatus(context.Background())
	rs.RequestHeader().Set("Authorization", bearerFor(t, strangerKey, stranger))
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId:      "submit-somebody-else-claims",
		CommandReceipt: &connectorv1.CommandReceipt{},
	}); err != nil {
		t.Fatalf("send the stranger's receipt: %v", err)
	}
	if _, err := rs.CloseAndReceive(); err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}

	if n := f.queueLen(t); n != 1 {
		t.Fatalf("a receipt from a connector the command was never queued for retired it; %d commands left, want 1", n)
	}
}
