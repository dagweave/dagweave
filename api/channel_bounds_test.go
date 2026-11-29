// What OuterHandler lets through in one connector-channel message, and what the connector
// reads when it sends one that is too big. connect-go buffers a message whole, so the
// assertions are about allocations as much as errors: an over-limit report has to be discarded
// off the socket, not read into memory and then rejected.
package api

import (
	"context"
	"crypto/rand"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
)

// TestChannelRefusesAnOversizedReport is the upward half of the limit. The accepted case is
// sized to the byte: connectorReadMaxBytes has to clear a 20 MiB artifact with room, and an
// off-by-one in what the limit counts would break that.
func TestChannelRefusesAnOversizedReport(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"at the limit", connectorReadMaxBytes},
		{"one byte over", connectorReadMaxBytes + 1},
		{"four times over", 4 * connectorReadMaxBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChannelFixture(t)
			cmdID := "cmd-bounds-" + strconv.Itoa(tc.size)
			ch, release := f.d.AwaitSourceItem(f.connID, cmdID)
			defer release()
			msg := statusUpdateOfSize(t, cmdID, tc.size)
			sent := len(msg.GetGetSourceItemResult().GetItemJson())

			hc, closeIdle := h2cTransport(&wireCounter{})
			defer closeIdle()
			client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)
			rs := client.ReportStatus(context.Background())
			rs.RequestHeader().Set("Authorization", bearerFor(t, f.priv, f.connID))

			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			// A client stream only learns the handler's verdict when it half-closes.
			if err := rs.Send(msg); err != nil {
				t.Fatalf("Send of a %d-byte report: %v", tc.size, err)
			}
			_, err := rs.CloseAndReceive()
			runtime.ReadMemStats(&after)
			allocated := after.TotalAlloc - before.TotalAlloc
			t.Logf("a %d-byte report allocated %.1f MiB (%.2f copies of itself)",
				tc.size, float64(allocated)/(1<<20), float64(allocated)/float64(tc.size))

			if tc.size <= connectorReadMaxBytes {
				if err != nil {
					t.Fatalf("a report of exactly connectorReadMaxBytes (%d) was refused: %v", tc.size, err)
				}
				select {
				case got := <-ch:
					if len(got.GetItemJson()) != sent {
						t.Errorf("the waiter got %d bytes, the connector sent %d", len(got.GetItemJson()), sent)
					}
				case <-time.After(30 * time.Second):
					t.Fatal("a report at the limit never reached the waiter")
				}
				return
			}

			if err == nil {
				t.Fatalf("a %d-byte report was accepted against a %d-byte limit", tc.size, connectorReadMaxBytes)
			}
			// resource_exhausted and not internal: the answer to this is a smaller message, never the same one again.
			if got := connect.CodeOf(err); got != connect.CodeResourceExhausted {
				t.Errorf("an over-limit report failed with %v, want resource_exhausted; the connector reads %q", got, err)
			}
			// The operator reading the connector's log cannot see connectorReadMaxBytes from where they are.
			for _, want := range []string{strconv.Itoa(tc.size), strconv.Itoa(connectorReadMaxBytes), "larger than configured max"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the connector reads %q, which does not mention %q", err, want)
				}
			}
			// Carrying a report at the limit costs 4.7 copies of it; discarding one off the socket costs the server none.
			if allocated > uint64(2*tc.size) {
				t.Errorf("refusing a %d-byte report allocated %d bytes, over 2x: it was buffered, not discarded", tc.size, allocated)
			}
			select {
			case got := <-ch:
				t.Errorf("the handler was given %d bytes of a report that should never have been unmarshalled", len(got.GetItemJson()))
			default:
			}
		})
	}
}

// TestChannelRefusesAnOversizedCommand is the downward half. On a compressed stream connect-go
// compares the compressed size, so this sends incompressible bytes and the limit bounds the
// wire, not the manifest that produced it.
func TestChannelRefusesAnOversizedCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		manifest int
	}{
		{"under the limit", 3 << 20},
		{"over the limit", connectorSendMaxBytes + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChannelFixture(t)
			// Queued first: Commands drains before it blocks.
			if err := f.d.Enqueue(f.connID, &connectorv1.Command{
				CommandId: "cmd-bounds-down",
				Payload: &connectorv1.Command_SubmitWorkflow{SubmitWorkflow: &connectorv1.SubmitWorkflow{
					ManifestYaml: incompressibleBytes(t, tc.manifest),
				}},
			}); err != nil {
				t.Fatalf("Enqueue: %v", err)
			}

			w := &wireCounter{}
			hc, closeIdle := h2cTransport(w)
			defer closeIdle()
			client := connectorv1connect.NewConnectorServiceClient(hc, f.srv.URL)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.connID})
			req.Header().Set("Authorization", bearerFor(t, f.priv, f.connID))
			stream, err := client.Commands(ctx, req)
			if err != nil {
				t.Fatalf("Commands: %v", err)
			}
			defer func() { _ = stream.Close() }()

			received := stream.Receive()
			if tc.manifest < connectorSendMaxBytes {
				if !received {
					t.Fatalf("a %d-byte manifest never arrived: %v", tc.manifest, stream.Err())
				}
				if got := len(stream.Msg().GetSubmitWorkflow().GetManifestYaml()); got != tc.manifest {
					t.Errorf("the connector got a %d-byte manifest, dagweave sent %d", got, tc.manifest)
				}
				return
			}

			if received {
				t.Fatalf("a %d-byte manifest crossed a %d-byte send limit", tc.manifest, connectorSendMaxBytes)
			}
			if got := connect.CodeOf(stream.Err()); got != connect.CodeResourceExhausted {
				t.Errorf("an over-limit command failed with %v, want resource_exhausted; the connector reads %q", got, stream.Err())
			}
			if got := stream.Err(); !strings.Contains(got.Error(), strconv.Itoa(connectorSendMaxBytes)) {
				t.Errorf("the connector reads %q, which does not name the %d-byte limit it hit", got, connectorSendMaxBytes)
			}
			// Refused before it is written.
			if down := w.down.Load(); down > 64<<10 {
				t.Errorf("%d bytes came down for a command that was refused; the limit stopped nothing", down)
			}
		})
	}
}

// TestEnrollRefusesAnOversizedRequest bounds the one connector RPC that cannot be
// authenticated, so a caller who has enrolled nothing cannot make dagweave hold
// an arbitrary body.
func TestEnrollRefusesAnOversizedRequest(t *testing.T) {
	f := newChannelFixture(t)
	hc, closeIdle := h2cTransport(&wireCounter{})
	defer closeIdle()
	client := connectorv1connect.NewEnrollmentServiceClient(hc, f.srv.URL)

	_, err := client.Enroll(context.Background(), connect.NewRequest(&connectorv1.EnrollRequest{
		EnrollmentToken: strings.Repeat("t", enrollMaxBytes),
	}))
	if err == nil {
		t.Fatalf("an EnrollRequest over %d bytes was accepted", enrollMaxBytes)
	}
	if got := connect.CodeOf(err); got != connect.CodeResourceExhausted {
		t.Errorf("an over-limit Enroll failed with %v, want resource_exhausted; the caller reads %q", got, err)
	}
	if !strings.Contains(err.Error(), strconv.Itoa(enrollMaxBytes)) {
		t.Errorf("the caller reads %q, which does not name the %d-byte limit it hit", err, enrollMaxBytes)
	}
}

// statusUpdateOfSize builds a StatusUpdate that marshals to exactly n bytes. The
// payload is not n: the field tag, the length varint and the nested message add
// about thirty bytes, which is the whole reason the read limit is not 20 MiB.
func statusUpdateOfSize(t *testing.T, cmdID string, n int) *connectorv1.StatusUpdate {
	t.Helper()
	payload := n - 64
	for range 8 {
		msg := &connectorv1.StatusUpdate{
			CommandId:           cmdID,
			GetSourceItemResult: &connectorv1.GetSourceItemResult{ItemJson: make([]byte, payload)},
		}
		got := proto.Size(msg)
		if got == n {
			return msg
		}
		payload += n - got
	}
	t.Fatalf("could not build a StatusUpdate of exactly %d bytes", n)
	return nil
}

// incompressibleBytes is what a size limit has to be measured with: gzip is on
// the downward half, so a run of zeroes would be compared against its own
// compressed size rather than against its real one.
func incompressibleBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("read random: %v", err)
	}
	return b
}
