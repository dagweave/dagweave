// What one message on the connector channel actually costs on the socket, which
// is not proto.Size: there is an envelope, HTTP/2 framing, an HPACK header block
// carrying a fresh EdDSA assertion, and whatever compression connect-go
// negotiated. Every number here is read off a net.Conn wrapper underneath a real
// ConnectRPC client talking to a real OuterHandler, so nothing is computed from the schema.
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// wireCounter totals the bytes that crossed one client socket, by direction.
type wireCounter struct {
	up   atomic.Int64 // connector -> dagweave
	down atomic.Int64 // dagweave -> connector
}

// countedConn is the socket the counts come from. Wrapping net.Conn rather than
// the RoundTripper is what makes these wire bytes: framing, headers and
// compression have all already happened by the time they reach Read/Write.
type countedConn struct {
	net.Conn
	w *wireCounter
}

func (c *countedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.w.down.Add(int64(n))
	return n, err
}

func (c *countedConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.w.up.Add(int64(n))
	return n, err
}

func (w *wireCounter) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return &countedConn{Conn: conn, w: w}, nil
}

// transport builds the client half of one measured session and the func that
// tears its connection down.
type transport func(*wireCounter) (*http.Client, func())

// h2cTransport is the shape the connector really dials: prior-knowledge HTTP/2
// with no TLS, which is what OuterHandler's h2c wrapper serves and what Caddy
// forwards to. Header cost here is HPACK, so a repeated call is cheaper than the
// first one.
func h2cTransport(w *wireCounter) (*http.Client, func()) {
	tr := &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			return w.dial(ctx, network, addr)
		},
	}
	return &http.Client{Transport: tr}, tr.CloseIdleConnections
}

// http11Transport is the same session over keep-alive HTTP/1.1, measured because
// it is what the existing channel tests use and because it prices HPACK by
// showing what the headers cost without it.
func http11Transport(w *wireCounter) (*http.Client, func()) {
	tr := &http.Transport{DialContext: w.dial}
	return &http.Client{Transport: tr}, tr.CloseIdleConnections
}

// settle lets the transport's own late frames (window updates, settings acks)
// land before a session's counters are read.
func settle() { time.Sleep(200 * time.Millisecond) }

// channelFixture is one real api replica plus an enrolled connector and a stored
// workflow, so a Command can be produced by the dispatch path rather than by hand.
type channelFixture struct {
	st     *store.Memory
	d      *Dispatcher
	srv    *httptest.Server
	connID string
	priv   ed25519.PrivateKey
	wfID   string
}

func newChannelFixture(t *testing.T) *channelFixture {
	t.Helper()
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	d := NewDispatcher()
	d.Store = st
	d.PollInterval = 5 * time.Millisecond
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go d.Run(ctx)
	return &channelFixture{st: st, d: d, srv: srv, connID: connID, priv: priv, wfID: wfID}
}

// heartbeatWire runs n heartbeats down one connection and returns what the socket
// carried. Each call mints its own assertion, as the connector must: the channel
// spends the jti, so the header block is different every time and HPACK cannot
// index it away.
func (f *channelFixture) heartbeatWire(t *testing.T, msg *connectorv1.HeartbeatRequest, n int, dial transport) (up, down int64) {
	t.Helper()
	w := &wireCounter{}
	hc, closeIdle := dial(w)
	defer closeIdle()
	client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)
	for i := 0; i < n; i++ {
		req := connect.NewRequest(proto.Clone(msg).(*connectorv1.HeartbeatRequest))
		req.Header().Set("Authorization", bearerFor(t, f.priv, f.connID))
		if _, err := client.Heartbeat(context.Background(), req); err != nil {
			t.Fatalf("Heartbeat %d: %v", i, err)
		}
	}
	settle()
	return w.up.Load(), w.down.Load()
}

// commandWire dispatches n runs over REST and counts what the connector's Commands
// stream carried. The REST calls go over http.DefaultClient, a different socket,
// so only the channel is counted.
func (f *channelFixture) commandWire(t *testing.T, n int, dial transport) (up, down int64, sample *connectorv1.Command) {
	t.Helper()
	// Otherwise the attach wait below is satisfied by the previous session's stream.
	waitFor(t, "the previous Commands stream to detach", func() bool { return !f.d.HasSubscriber(f.connID) })
	w := &wireCounter{}
	hc, closeIdle := dial(w)
	defer closeIdle()
	client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.connID})
	req.Header().Set("Authorization", bearerFor(t, f.priv, f.connID))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan *connectorv1.Command, n+4)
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

	body := []byte(`{"connectorId":"` + f.connID + `","namespace":"argo","argoInstanceId":"inst-1"}`)
	for i := 0; i < n; i++ {
		var runResp struct {
			RunID string `json:"runId"`
		}
		postJSON(t, f.srv.URL+"/api/workflows/"+f.wfID+"/run", body, http.StatusOK, &runResp)
		sample = nextCommand(t, got, "the command the dispatch produced")
		if sample.GetSubmitWorkflow() == nil {
			t.Fatalf("command payload = %T, want SubmitWorkflow", sample.GetPayload())
		}
	}
	settle()
	return w.up.Load(), w.down.Load(), sample
}

// statusWire sends n status updates up one ReportStatus stream and counts the socket.
func (f *channelFixture) statusWire(t *testing.T, msg *connectorv1.StatusUpdate, n int, dial transport) (up, down int64) {
	t.Helper()
	w := &wireCounter{}
	hc, closeIdle := dial(w)
	defer closeIdle()
	client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)
	rs := client.ReportStatus(context.Background())
	rs.RequestHeader().Set("Authorization", bearerFor(t, f.priv, f.connID))
	for i := 0; i < n; i++ {
		if err := rs.Send(proto.Clone(msg).(*connectorv1.StatusUpdate)); err != nil {
			t.Fatalf("Send status %d: %v", i, err)
		}
	}
	ack, err := rs.CloseAndReceive()
	if err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
	if got := ack.Msg.GetAccepted(); got != uint32(n) {
		t.Fatalf("server accepted %d updates, want %d", got, n)
	}
	settle()
	return w.up.Load(), w.down.Load()
}

// The two session sizes every marginal cost below is the difference of. Everything that does
// not scale with message count (the TCP handshake, the h2 preface, the stream's own headers,
// the teardown) is identical in both and cancels.
const (
	fewMessages  = 2
	manyMessages = 22
)

// marginal is the per-message wire cost with the session's fixed cost divided out.
func marginal(few, many int64) float64 {
	return float64(many-few) / float64(manyMessages-fewMessages)
}

// fixedCost is what a session cost before its first message: the intercept of the
// two-point line marginal fits.
func fixedCost(few int64, per float64) float64 {
	return float64(few) - per*fewMessages
}

// heartbeatsPerHour is the connector chart's ~30s cadence, the same number
// connectorOfflineThreshold is tuned against.
const heartbeatsPerHour = 120

// steadyHeartbeat is what a one-cluster connector reports: its version and one
// served Argo instance with the fields the chart fills in.
func steadyHeartbeat(connID string) *connectorv1.HeartbeatRequest {
	return &connectorv1.HeartbeatRequest{
		ConnectorId:      connID,
		ConnectorVersion: "v0.9.14",
		ServedInstances: []*connectorv1.ServedInstance{{
			ArgoInstanceId:    "inst-1",
			Namespace:         "argo",
			Healthy:           true,
			ArgoInstallScope:  "cluster",
			ArgoVersion:       "v3.6.5",
			KubernetesVersion: "v1.31.4",
			ArgoVersionSource: "deployment",
			TracingState:      connectorv1.TracingState_TRACING_STATE_DISABLED,
			Features: []*connectorv1.FeatureState{
				{Name: "submit", Enabled: true},
				{Name: "logs", Enabled: true},
				{Name: "clusterWorkflowTemplates", Enabled: false},
			},
		}},
	}
}

// runningStatus is one watch event on a two-node workflow: the shape the
// connector's watcher sends repeatedly while a run is in flight.
func runningStatus() *connectorv1.StatusUpdate {
	start := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	return &connectorv1.StatusUpdate{
		CommandId: "cmd-01K1YQ9Z3X4V5W6T7S8R9Q0P1N",
		WorkflowRef: &connectorv1.WorkflowRef{
			Uid:            "3f2b1c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d",
			Name:           "hello-world-x7k2p",
			Namespace:      "argo",
			ArgoInstanceId: "inst-1",
		},
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
		StartedAt: timestamppb.New(start),
		Nodes: []*connectorv1.NodeStatus{
			{
				Id:                 "hello-world-x7k2p",
				Name:               "hello-world-x7k2p",
				Phase:              connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
				StartedAt:          timestamppb.New(start),
				ContainerStartedAt: timestamppb.New(start.Add(2 * time.Second)),
				Resources: &connectorv1.NodeResources{
					Requests: &connectorv1.ResourceQuantities{Cpu: "100m", Memory: "128Mi"},
					Limits:   &connectorv1.ResourceQuantities{Cpu: "250m", Memory: "256Mi"},
				},
			},
			{
				Id:        "hello-world-x7k2p-2841193296",
				Name:      "hello-world-x7k2p.echo",
				Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
				StartedAt: timestamppb.New(start.Add(time.Second)),
			},
		},
	}
}

// TestChannelWireCost measures the connector channel's wire cost. It prints the table and pins
// one number: what a connector at rest costs per hour. The ceiling is roughly double what is
// measured, so framing drift does not fail it and a new required header or a second heartbeat
// field does.
func TestChannelWireCost(t *testing.T) {
	f := newChannelFixture(t)
	hb := steadyHeartbeat(f.connID)
	su := runningStatus()

	for _, tc := range []struct {
		name string
		dial transport
	}{
		{"h2c (what the connector dials)", h2cTransport},
		{"http/1.1 keep-alive", http11Transport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hbFewUp, hbFewDown := f.heartbeatWire(t, hb, fewMessages, tc.dial)
			hbManyUp, hbManyDown := f.heartbeatWire(t, hb, manyMessages, tc.dial)
			hbUp, hbDown := marginal(hbFewUp, hbManyUp), marginal(hbFewDown, hbManyDown)

			cmdFewUp, cmdFewDown, sample := f.commandWire(t, fewMessages, tc.dial)
			cmdManyUp, cmdManyDown, _ := f.commandWire(t, manyMessages, tc.dial)
			cmdUp, cmdDown := marginal(cmdFewUp, cmdManyUp), marginal(cmdFewDown, cmdManyDown)

			suFewUp, suFewDown := f.statusWire(t, su, fewMessages, tc.dial)
			suManyUp, suManyDown := f.statusWire(t, su, manyMessages, tc.dial)
			suUp, suDown := marginal(suFewUp, suManyUp), marginal(suFewDown, suManyDown)

			t.Logf("proto.Size: Heartbeat=%d Command=%d StatusUpdate=%d",
				proto.Size(hb), proto.Size(sample), proto.Size(su))
			t.Logf("gzip of the same: Heartbeat=%d Command=%d StatusUpdate=%d",
				gzipLen(t, hb), gzipLen(t, sample), gzipLen(t, su))
			t.Logf("one Authorization header value: %d bytes", len(bearerFor(t, f.priv, f.connID)))
			t.Logf("marginal wire bytes per message (up = connector->dagweave):")
			t.Logf("  Heartbeat     up %7.1f  down %7.1f  total %7.1f", hbUp, hbDown, hbUp+hbDown)
			t.Logf("  Command       up %7.1f  down %7.1f  total %7.1f", cmdUp, cmdDown, cmdUp+cmdDown)
			t.Logf("  StatusUpdate  up %7.1f  down %7.1f  total %7.1f", suUp, suDown, suUp+suDown)
			t.Logf("session fixed cost (bytes before the first message):")
			t.Logf("  Heartbeat     up %7.1f  down %7.1f", fixedCost(hbFewUp, hbUp), fixedCost(hbFewDown, hbDown))
			t.Logf("  Commands      up %7.1f  down %7.1f", fixedCost(cmdFewUp, cmdUp), fixedCost(cmdFewDown, cmdDown))
			t.Logf("  ReportStatus  up %7.1f  down %7.1f", fixedCost(suFewUp, suUp), fixedCost(suFewDown, suDown))
			t.Logf("heartbeat at %d/hour: %.0f bytes/hour per connector (%.1f B/s)",
				heartbeatsPerHour, (hbUp+hbDown)*heartbeatsPerHour, (hbUp+hbDown)*heartbeatsPerHour/3600)

			if got := (hbUp + hbDown) * heartbeatsPerHour; got > 250_000 {
				t.Errorf("a connector at rest costs %.0f bytes/hour, over the 250 KB/hour the doc claims", got)
			}
		})
	}
}

// The beat measured over h2c, and the slack the assertion below allows it. Framing and HPACK
// move the total by a byte or two between runs; a whole field does not fit in eight.
const (
	measuredHeartbeatBytes = 448
	heartbeatBytesSlack    = 8
	// Decimal megabytes, so 448 B/beat reads as 39.2 MB.
	hoursPerMonth = 730
)

// TestLoadSignalCostsTheHeartbeatNothing pins the heartbeat at 448 bytes. The load signal a
// cluster reports is derived by dagweave from status updates that already arrive, so it
// travels on no new heartbeat field. The heartbeat repeats forever, so one extra field
// multiplied across every connector adds up; if capacity numbers are later added to
// ServedInstance, this fails with the new monthly cost in the message.
func TestLoadSignalCostsTheHeartbeatNothing(t *testing.T) {
	f := newChannelFixture(t)
	hb := steadyHeartbeat(f.connID)

	few, fewDown := f.heartbeatWire(t, hb, fewMessages, h2cTransport)
	many, manyDown := f.heartbeatWire(t, hb, manyMessages, h2cTransport)
	total := marginal(few, many) + marginal(fewDown, manyDown)

	perMonth := total * heartbeatsPerHour * hoursPerMonth / 1e6
	t.Logf("a beat costs %.1f bytes over h2c, %.1f MB per connector per month", total, perMonth)

	if diff := total - measuredHeartbeatBytes; diff > heartbeatBytesSlack || diff < -heartbeatBytesSlack {
		t.Errorf("a heartbeat now costs %.1f bytes against the %d bytes measured, "+
			"a change of %+.1f bytes a beat and %+.1f MB per connector per month.\n"+
			"A new load field on the heartbeat adds a cost to every beat of every connector.",
			total, measuredHeartbeatBytes, diff, diff*heartbeatsPerHour*hoursPerMonth/1e6)
	}
}

// gzipLen is what connect-go's default compressor makes of a message, for reading
// the downward wire numbers against.
func gzipLen(t *testing.T, m proto.Message) int {
	t.Helper()
	raw, err := proto.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Len()
}

// TestChannelCarriesAnArtifactSizedReply asks how big one message may be on the way back up,
// through ConnectRPC and the reply waiter an artifact proxy would use. OuterHandler sets
// ReadMaxBytes at 24 MiB, so the largest case below (20 MiB) is 4 MiB under the ceiling; the
// test measures that a payload that size arrives and what it costs to carry.
func TestChannelCarriesAnArtifactSizedReply(t *testing.T) {
	f := newChannelFixture(t)
	for _, mib := range []int{1, 8, 20} {
		t.Run(fmt.Sprintf("%dMiB", mib), func(t *testing.T) {
			payload := make([]byte, mib<<20)
			// Incompressible, so nothing about this is accidentally free.
			if _, err := rand.Read(payload); err != nil {
				t.Fatalf("read random: %v", err)
			}
			cmdID := fmt.Sprintf("cmd-artifact-%dmib", mib)
			ch, release := f.d.AwaitSourceItem(f.connID, cmdID)
			defer release()

			w := &wireCounter{}
			hc, closeIdle := h2cTransport(w)
			defer closeIdle()
			client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)
			rs := client.ReportStatus(context.Background())
			rs.RequestHeader().Set("Authorization", bearerFor(t, f.priv, f.connID))

			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			started := time.Now()
			if err := rs.Send(&connectorv1.StatusUpdate{
				CommandId:           cmdID,
				GetSourceItemResult: &connectorv1.GetSourceItemResult{ItemJson: payload},
			}); err != nil {
				t.Fatalf("send %d MiB reply: %v", mib, err)
			}
			if _, err := rs.CloseAndReceive(); err != nil {
				t.Fatalf("CloseAndReceive after %d MiB: %v", mib, err)
			}
			select {
			case res := <-ch:
				if len(res.GetItemJson()) != len(payload) {
					t.Fatalf("waiter got %d bytes, sent %d", len(res.GetItemJson()), len(payload))
				}
			case <-time.After(30 * time.Second):
				t.Fatalf("the reply waiter never saw the %d MiB answer", mib)
			}
			elapsed := time.Since(started)
			runtime.ReadMemStats(&after)
			up, down := w.up.Load(), w.down.Load()
			t.Logf("%d MiB reply: %d bytes up, %d down, %.3f%% overhead, %v over loopback",
				mib, up, down, 100*(float64(up)/float64(len(payload))-1), elapsed.Round(time.Millisecond))
			// Client and server share this process, so the two sides' copies are summed.
			t.Logf("%d MiB reply allocated %.1f MiB, %.1f copies of the payload",
				mib, float64(after.TotalAlloc-before.TotalAlloc)/(1<<20),
				float64(after.TotalAlloc-before.TotalAlloc)/float64(len(payload)))
		})
	}
}

// TestChannelCompressesOneWay pins what the transport does to a payload, because every
// per-message number in this file is read against it. The asymmetry is connect-go's: a client
// advertises gzip and sends identity, so responses are compressed and requests are not, and no
// server option changes that (WithSendGzip is a client option and the connector owns it). The
// threshold is ours: connect-go's default compressMinBytes of 0 gzips a 13-byte heartbeat
// reply into 38 bytes, and connectorCompressMinBytes is where OuterHandler stops that.
func TestChannelCompressesOneWay(t *testing.T) {
	f := newChannelFixture(t)
	w := &wireCounter{}
	hc, closeIdle := h2cTransport(w)
	defer closeIdle()
	client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)

	req := connect.NewRequest(steadyHeartbeat(f.connID))
	req.Header().Set("Authorization", bearerFor(t, f.priv, f.connID))
	resp, err := client.Heartbeat(context.Background(), req)
	if err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	// The reply is the message that repeats forever, and gzip makes it bigger.
	if got := proto.Size(resp.Msg); got >= connectorCompressMinBytes {
		t.Fatalf("a HeartbeatResponse is %d bytes, no longer under the %d-byte threshold this asserts against", got, connectorCompressMinBytes)
	}
	if got := resp.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("a %d-byte HeartbeatResponse came back %s-encoded, which gzip inflates to %d bytes",
			proto.Size(resp.Msg), got, gzipLen(t, resp.Msg))
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Queued first: Commands blocks until the server has something to send.
	if err := f.d.Enqueue(f.connID, &connectorv1.Command{
		CommandId: "cmd-compression-probe",
		Payload: &connectorv1.Command_SubmitWorkflow{SubmitWorkflow: &connectorv1.SubmitWorkflow{
			ManifestYaml: bytes.Repeat([]byte("kind: Workflow\n"), 512),
		}},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	sreq := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.connID})
	sreq.Header().Set("Authorization", bearerFor(t, f.priv, f.connID))
	beforeStream := w.down.Load()
	stream, err := client.Commands(ctx, sreq)
	if err != nil {
		t.Fatalf("Commands: %v", err)
	}
	defer func() { _ = stream.Close() }()
	if !stream.Receive() {
		t.Fatalf("Commands stream carried nothing: %v", stream.Err())
	}
	// A manifest is the one downward message worth compressing, and the threshold has to leave it alone.
	if got := proto.Size(stream.Msg()); got <= connectorCompressMinBytes {
		t.Fatalf("the probe Command is %d bytes, not over the %d-byte threshold this asserts against", got, connectorCompressMinBytes)
	}
	if got := stream.ResponseHeader().Get("Connect-Content-Encoding"); got != "gzip" {
		t.Errorf("Commands stream Connect-Content-Encoding = %q, want gzip", got)
	}
	// The header only says what the stream negotiated; the socket says what it did.
	if carried, size := w.down.Load()-beforeStream, int64(proto.Size(stream.Msg())); carried >= size {
		t.Errorf("a %d-byte Command cost %d bytes on the wire, so it came down uncompressed; it gzips to %d",
			size, carried, gzipLen(t, stream.Msg()))
	}
}
