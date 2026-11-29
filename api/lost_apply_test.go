// A connector's socket can outlive the connector. The Commands stream is still
// attached, so dagweave believes it can reach the cluster; nothing on the far side
// reads, so Send fills a buffer, returns nil, and Delivered deletes the command.
// The WorkflowTemplate never lands and nothing errors. Every test here arranges
// that stream for real, because the delivery that would record the install is the
// thing being asked about.
package api

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// deployFixture is one API replica with a registry, over a durable command queue.
type deployFixture struct {
	st     *store.Memory
	d      *Dispatcher
	s      *Server
	srv    *httptest.Server
	connID string
	priv   ed25519.PrivateKey
	name   string
}

// newDeployFixture registers one backing WorkflowTemplate and an enrolled
// connector to install it on, with the store behind the dispatcher so the queue is
// the durable one and not the in-memory buffer.
func newDeployFixture(t *testing.T) *deployFixture {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	d.Store = st
	d.PollInterval = 5 * time.Millisecond
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d, Templates: st}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)

	name, _, err := st.ResolveOrMint(store.GlobalOwner, "backing", "hash1", []byte(backingWFTYAML), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	return &deployFixture{st: st, d: d, s: s, srv: srv, connID: connID, priv: priv, name: name}
}

// deploy runs the catalog deploy path for the fixture's backing template.
func (f *deployFixture) deploy() error {
	return f.s.ensureTemplatesInstalled(store.GlobalOwner, f.connID, "argo-inst", "argo-ns", deployRefManifest(f.name), nil)
}

// attachDeafConnector opens the connector's Commands stream and never reads it,
// which is what a connector whose path died without a FIN leaves behind: a live
// subscriber on a socket with nobody at the other end. It returns a func that ends
// the stream, for the tests that need the connector to come back.
func (f *deployFixture) attachDeafConnector(t *testing.T) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.srv.URL)
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.connID})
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
	return func() {
		cancel()
		waitFor(t, "the deaf connector's stream to end", func() bool { return !f.d.HasSubscriber(f.connID) })
	}
}

// queueLen is how many commands are still on the connector's durable queue.
func (f *deployFixture) queueLen(t *testing.T) int {
	t.Helper()
	pending, err := f.st.PendingCommands()
	if err != nil {
		t.Fatalf("PendingCommands: %v", err)
	}
	return len(pending)
}

// installRows is what dagweave believes it has put on the owner's clusters.
func (f *deployFixture) installRows(t *testing.T) []store.InstalledTemplate {
	t.Helper()
	rows, err := f.st.ListInstalledTemplates(store.GlobalOwner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	return rows
}

// shortenApplyAckTimeout brings the twenty-second production wait down to
// something a test can sit through. Nothing in this package runs in parallel.
func shortenApplyAckTimeout(t *testing.T) {
	t.Helper()
	was := applyAckTimeout
	applyAckTimeout = 500 * time.Millisecond
	t.Cleanup(func() { applyAckTimeout = was })
}

// The premise the rest of this file rests on, checked rather than assumed: a Send
// into a socket nobody reads succeeds, so the command is deleted as delivered and
// the queue is left with nothing to redeliver and nothing to order.
func TestASendNobodyReadsStillDeletesTheApply(t *testing.T) {
	f := newDeployFixture(t)
	defer f.attachDeafConnector(t)()

	cmdID := "wft-apply"
	ch, release := f.d.AwaitApply(f.connID, cmdID)
	defer release()
	if err := f.d.Enqueue(f.connID, &connectorv1.Command{
		CommandId: cmdID,
		Payload:   &connectorv1.Command_ApplyWorkflowTemplate{ApplyWorkflowTemplate: &connectorv1.ApplyWorkflowTemplate{}},
	}); err != nil {
		t.Fatalf("Enqueue the apply: %v", err)
	}

	waitFor(t, "the apply to be taken off the queue as delivered", func() bool { return f.queueLen(t) == 0 })
	select {
	case ack := <-ch:
		t.Fatalf("the deaf connector acked the apply (%+v); it cannot have, so this test is not arranging what it claims to", ack)
	case <-time.After(50 * time.Millisecond):
	}
}

// A reachable connector took the apply and said nothing back, which is
// indistinguishable from having swallowed it, so the install must not be written
// down: a recorded install short-circuits the apply on every later run of the same
// template body and no retry ever puts it back.
func TestASilentConnectorDoesNotRecordTheInstall(t *testing.T) {
	shortenApplyAckTimeout(t)
	f := newDeployFixture(t)
	defer f.attachDeafConnector(t)()

	err := f.deploy()

	waitFor(t, "the apply to be taken off the queue as delivered", func() bool { return f.queueLen(t) == 0 })
	if rows := f.installRows(t); len(rows) != 0 {
		t.Errorf("the connector never acked the apply and dagweave recorded %s on %s/%s as installed anyway; every later run of that body now skips the apply and is refused at admission",
			rows[0].WFTName, rows[0].ArgoInstanceID, rows[0].Namespace)
	}
	if err == nil {
		t.Fatal("the deploy succeeded on an apply nothing acknowledged; a run dispatched on the back of it cannot start")
	}
	if !strings.Contains(err.Error(), f.name) {
		t.Fatalf("the error does not name the template that was not confirmed: %v", err)
	}
}

// The other half of not recording it: the next dispatch has to actually re-apply.
// A fix that suppresses the error and leaves the record standing passes the test
// above and changes nothing a user would notice.
func TestTheDispatchAfterASilentApplyAppliesAgain(t *testing.T) {
	shortenApplyAckTimeout(t)
	f := newDeployFixture(t)

	detach := f.attachDeafConnector(t)
	_ = f.deploy()
	detach()

	// The connector is back and answering, on a stream that is not a black hole.
	f.d.Subscribe(f.connID)
	applied := playApplyingConnector(f.d, f.connID)

	if err := f.deploy(); err != nil {
		t.Fatalf("the deploy against a healthy connector failed: %v", err)
	}
	select {
	case <-applied:
	default:
		t.Fatalf("the second dispatch asked the connector for nothing: the install recorded on the swallowed apply says %s is already resident, and no retry ever puts it there", f.name)
	}
	if rows := f.installRows(t); len(rows) != 1 {
		t.Fatalf("%d installs recorded after a confirmed apply, want 1", len(rows))
	}
}

// playApplyingConnector answers one ApplyWorkflowTemplate with a success ack and
// reports on the returned channel that it was asked at all, which is the part
// playApplyConnector's caller cannot see.
func playApplyingConnector(d *Dispatcher, connectorID string) <-chan string {
	applied := make(chan string, 1)
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, cmd := range d.drain(connectorID) {
				if cmd.GetApplyWorkflowTemplate() == nil {
					continue
				}
				applied <- cmd.GetCommandId()
				d.ResolveApply(connectorID, cmd.GetCommandId(), &connectorv1.ApplyResourceResult{Ok: true, Kind: "WorkflowTemplate", Action: "configured"})
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	return applied
}

// The optimistic fallback still applies when nobody asked the connector anything:
// the apply is durably queued for whenever it reconnects, so the install is
// recorded.
func TestAConnectorNobodyCanReachStillRecordsTheInstall(t *testing.T) {
	f := newDeployFixture(t)

	if err := f.deploy(); err != nil {
		t.Fatalf("deploy to an unreachable connector: %v", err)
	}
	if rows := f.installRows(t); len(rows) != 1 {
		t.Fatalf("%d installs recorded, want 1: a connector nobody can ask has always been recorded optimistically", len(rows))
	}
	if n := f.queueLen(t); n != 1 {
		t.Fatalf("%d commands on the queue, want the apply waiting for the connector to reconnect", n)
	}
}
