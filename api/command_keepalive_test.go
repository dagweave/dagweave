// A load balancer with an HTTP idle timeout ends a stream that carries no bytes,
// and between commands the Commands stream carries none. A stream that asks gets
// a Keepalive while it would otherwise sit idle. One that does not ask gets
// nothing new, because an older connector reports an unknown command as a
// dispatch error.
package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// keepaliveFixture is newDeployFixture with a keepalive interval short enough to test.
func keepaliveFixture(t *testing.T) *deployFixture {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	d.Store = st
	d.PollInterval = 5 * time.Millisecond
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d, Templates: st}
	svc := NewConnectorService(st, st, d, nil)
	svc.keepaliveEvery = 20 * time.Millisecond
	srv := httptest.NewServer(s.OuterHandler(svc))
	t.Cleanup(srv.Close)
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	return &deployFixture{st: st, d: d, s: s, srv: srv, connID: connID, priv: priv}
}

func (f *deployFixture) attachWantingKeepalives(t *testing.T, want bool) <-chan *connectorv1.Command {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.srv.URL)
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.connID, AcksCommands: true, WantsKeepalive: want})
	req.Header().Set("Authorization", bearerFor(t, f.priv, f.connID))
	got := make(chan *connectorv1.Command, 64)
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
	return got
}

func TestAnIdleStreamThatAskedGetsKeepalives(t *testing.T) {
	f := keepaliveFixture(t)
	got := f.attachWantingKeepalives(t, true)
	for range 2 {
		cmd := nextCommand(t, got, "a keepalive on the idle stream")
		if cmd.GetKeepalive() == nil || cmd.GetCommandId() != "" {
			t.Fatalf("idle stream got %v, want a bare keepalive", cmd)
		}
	}
}

func TestAStreamThatDidNotAskGetsNoKeepalive(t *testing.T) {
	f := keepaliveFixture(t)
	got := f.attachWantingKeepalives(t, false)
	select {
	case cmd := <-got:
		t.Fatalf("a stream that never asked got %v", cmd)
	case <-time.After(200 * time.Millisecond):
	}
}

// A keepalive on ReportStatus is skipped and left out of the accepted count,
// which the connector compares against what it sent.
func TestAStatusKeepaliveIsNotAccepted(t *testing.T) {
	f := keepaliveFixture(t)
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.srv.URL)
	rs := client.ReportStatus(context.Background())
	rs.RequestHeader().Set("Authorization", bearerFor(t, f.priv, f.connID))
	for range 3 {
		if err := rs.Send(&connectorv1.StatusUpdate{Keepalive: &connectorv1.Keepalive{}}); err != nil {
			t.Fatalf("send a keepalive: %v", err)
		}
	}
	ack, err := rs.CloseAndReceive()
	if err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
	if n := ack.Msg.GetAccepted(); n != 0 {
		t.Fatalf("accepted = %d, want 0 for keepalives", n)
	}
}
