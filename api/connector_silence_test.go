// What the browser reads when a connector read runs out of time, and in
// particular what it reads when the reason is that dagweave refused the answer.
// Every case here arranges the connector it describes: the over-limit ones send a
// real ListResourcesResult over a real ReportStatus stream and let connect-go
// discard it, and the case that asserts the size is not blamed arranges a
// connector whose ReportStatus works, because a connector nobody could have
// refused proves nothing either way.
package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// End to end on one replica. The connector lists the namespace, sends
// more than the channel takes, and dagweave throws the answer away; the user is
// then asked whether their connector is disconnected, and it is not.
func TestAnOversizedListIsNotReportedAsADisconnectedConnector(t *testing.T) {
	shortenListResourcesTimeout(t, 3*time.Second)
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	servesArgoNamespace(t, st, connID, "argo-a", "argo")
	a := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refused := answerListsTooBig(t, ctx, a, a, connID, priv, 1)

	msg := clusterListError(t, a, connID)
	if refused() == 0 {
		t.Fatal("no reply was refused for size, so this test is not arranging the thing it is about")
	}
	if !a.dispatcher.CanReachConnector(connID) {
		t.Error("the connector came out unreachable; the refusal is supposed to leave Commands alone, and without that the old sentence was not even false")
	}
	assertExplainsTheRefusal(t, msg)
}

// The same thing across two replicas, which is the half a process-local record
// would get wrong: the connector reports to B and the browser's POST lands on A,
// so the only thing that can carry the refusal between them is the store.
func TestAnOversizedListRefusedOnAnotherReplicaStillExplainsTheTimeout(t *testing.T) {
	shortenListResourcesTimeout(t, 3*time.Second)
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	servesArgoNamespace(t, st, connID, "argo-a", "argo")
	a := newAPIInstance(t, st)
	b := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refused := answerListsTooBig(t, ctx, b, b, connID, priv, 1)
	if a.dispatcher.HasSubscriber(connID) {
		t.Fatal("replica A holds the stream too, so this proves nothing about the hand-off")
	}

	msg := clusterListError(t, a, connID)
	if refused() == 0 {
		t.Fatal("no reply was refused for size, so this test is not arranging the thing it is about")
	}
	assertExplainsTheRefusal(t, msg)
}

// A connector that is connected and merely slow must not be told its reply was
// too big. It answers another command over the same ReportStatus stream and that
// answer is accepted, so a refusal is something that could have happened here.
func TestASilentConnectorIsNotBlamedForASizeItNeverExceeded(t *testing.T) {
	shortenListResourcesTimeout(t, 300*time.Millisecond)
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	servesArgoNamespace(t, st, connID, "argo-a", "argo")
	a := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	openCommands(t, ctx, a, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))
	reportUnderTheLimit(t, a, connID, priv)

	msg := clusterListError(t, a, connID)
	if strings.Contains(msg, strconv.Itoa(connectorReadMaxBytes)) {
		t.Errorf("the browser reads %q, which blames a limit nothing hit and sends the reader off to shrink a namespace that is not the problem", msg)
	}
	if !strings.Contains(msg, "is connected") {
		t.Errorf("the browser reads %q, which will not say the connector is connected; its Commands stream is attached to this very replica", msg)
	}
	assertNeverAsksIfItIsConnected(t, msg)
}

// The refusal explains the list it happened during and no later one. Blaming
// every subsequent timeout on a size the connector cleared last time is how a
// warning gets trained out of the reader.
func TestARefusalIsNotBlamedOnTheNextListAsWell(t *testing.T) {
	shortenListResourcesTimeout(t, 2*time.Second)
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	servesArgoNamespace(t, st, connID, "argo-a", "argo")
	a := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refused := answerListsTooBig(t, ctx, a, a, connID, priv, 1)

	first := clusterListError(t, a, connID)
	if refused() != 1 {
		t.Fatalf("%d replies were refused for size, want 1; without one there is no stale refusal to blame the second list on", refused())
	}
	assertExplainsTheRefusal(t, first)

	second := clusterListError(t, a, connID)
	if strings.Contains(second, strconv.Itoa(connectorReadMaxBytes)) {
		t.Errorf("the second list reads %q, blaming a refusal that belonged to the first; the connector answered nothing at all this time", second)
	}
}

// And the case where no replica holds this
// connector's stream, so saying so is an answer rather than a question.
func TestAConnectorNoReplicaCanReachIsReportedAsDisconnected(t *testing.T) {
	shortenListResourcesTimeout(t, 300*time.Millisecond)
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	servesArgoNamespace(t, st, connID, "argo-a", "argo")
	a := newAPIInstance(t, st)

	if a.dispatcher.CanReachConnector(connID) {
		t.Fatal("something can reach a connector that never opened a stream")
	}
	msg := clusterListError(t, a, connID)
	if !strings.Contains(msg, "isn't connected") {
		t.Errorf("the browser reads %q for a connector no replica holds a stream for, and never says it is disconnected", msg)
	}
	assertNeverAsksIfItIsConnected(t, msg)
}

// assertExplainsTheRefusal checks the reply existed, dagweave refused
// it, and the reader is left with something to do about it.
func assertExplainsTheRefusal(t *testing.T, msg string) {
	t.Helper()
	assertNeverAsksIfItIsConnected(t, msg)
	if !strings.Contains(msg, "answered") {
		t.Errorf("the browser reads %q, which never says the connector answered; it did, and the answer is the thing that went missing", msg)
	}
	if !strings.Contains(msg, strconv.Itoa(connectorReadMaxBytes)) {
		t.Errorf("the browser reads %q, which does not name the %d-byte limit the reply crossed", msg, connectorReadMaxBytes)
	}
	if !strings.Contains(msg, "fewer definitions") {
		t.Errorf("the browser reads %q, which is true and leaves the reader nothing to do about it", msg)
	}
}

// The old sentence. It asks the reader to check something dagweave is
// better placed to check, and in the refusal case the answer is yes.
func assertNeverAsksIfItIsConnected(t *testing.T, msg string) {
	t.Helper()
	if strings.Contains(msg, "is it connected?") {
		t.Errorf("the browser reads %q, which asks whether a connector dagweave can answer for is connected", msg)
	}
}

// shortenListResourcesTimeout brings the twenty-second production wait down to
// something a test can sit through. Nothing in this package runs in parallel.
func shortenListResourcesTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	was := listResourcesTimeout
	listResourcesTimeout = d
	t.Cleanup(func() { listResourcesTimeout = was })
}

// answerListsTooBig plays a connector that lists the namespace and answers over
// the limit, which is what more than 24 MiB of manifest in one namespace makes it
// do. Its Commands stream attaches to cmdOn and it reports to reportTo; it goes
// quiet after `answers` of them, and the returned func counts the answers
// connect-go refused for size, so a test can show the refusal it asserts about
// really happened.
func answerListsTooBig(t *testing.T, ctx context.Context, cmdOn, reportTo *apiInstance, connID string, priv ed25519.PrivateKey, answers int) func() int {
	t.Helper()
	cmds := openCommands(t, ctx, cmdOn, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))
	hc, closeIdle := h2cTransport(&wireCounter{})
	t.Cleanup(closeIdle)
	client := connectorv1connect.NewConnectorServiceClient(hc, reportTo.server.URL)

	var refused atomic.Int64
	go func() {
		sent := 0
		for {
			select {
			case <-ctx.Done():
				return
			case cmd := <-cmds:
				if cmd.GetListResources() == nil || sent >= answers {
					continue
				}
				sent++
				// The refusal ends the stream, so each list gets a ReportStatus of its own.
				rs := client.ReportStatus(ctx)
				rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
				_ = rs.Send(oversizedListResult(cmd.GetCommandId()))
				if _, err := rs.CloseAndReceive(); connect.CodeOf(err) == connect.CodeResourceExhausted {
					refused.Add(1)
				}
			}
		}
	}()
	return func() int { return int(refused.Load()) }
}

// oversizedListResult is one namespace listing the channel will not carry. The
// boundary is pinned to the byte in channel_bounds_test.go; this only has to be
// over it.
func oversizedListResult(cmdID string) *connectorv1.StatusUpdate {
	return &connectorv1.StatusUpdate{
		CommandId: cmdID,
		ListResult: &connectorv1.ListResourcesResult{Items: []*connectorv1.ListResourcesResult_Item{{
			Kind: "WorkflowTemplate", Name: "fat-namespace", Namespace: "argo",
			ManifestYaml: make([]byte, connectorReadMaxBytes),
		}}},
	}
}

// reportUnderTheLimit sends one status update the channel is happy to take, which
// is how a test shows this connector's ReportStatus works before asserting that
// nothing on it was refused.
func reportUnderTheLimit(t *testing.T, inst *apiInstance, connID string, priv ed25519.PrivateKey) {
	t.Helper()
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, inst.server.URL)
	rs := client.ReportStatus(context.Background())
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId:  "cmd-somebody-elses-list",
		ListResult: &connectorv1.ListResourcesResult{},
	}); err != nil {
		t.Fatalf("send a report under the limit: %v", err)
	}
	ack, err := rs.CloseAndReceive()
	if err != nil {
		t.Fatalf("a small report was refused: %v", err)
	}
	if ack.Msg.GetAccepted() == 0 {
		t.Fatal("the channel accepted nothing, so this is not the working ReportStatus the test needs")
	}
}

// clusterListError runs the picker's POST against a replica and returns what the
// browser puts on screen, which is this string and nothing else.
func clusterListError(t *testing.T, inst *apiInstance, connID string) string {
	t.Helper()
	body, _ := json.Marshal(clusterListRequest{ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo"})
	resp, err := http.Post(inst.server.URL+"/api/cluster/list", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/cluster/list: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		out, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/cluster/list = %d, want 502: %s", resp.StatusCode, out)
	}
	var out struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode the error body: %v", err)
	}
	return out.Error
}
