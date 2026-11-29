// Deleting a connector has to end the Commands stream it is holding, not wait for
// that stream to reconnect into a bearer check it would now fail. The stream lands
// on one replica and the delete lands on whichever one the load balancer picked, so
// both halves are tested here: the local case and the cross-replica case, the second
// riding the same store hand-off the command queue and its replies ride.
package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// openCommandsUntilDone attaches the connector's stream and closes the returned channel when it ends.
func openCommandsUntilDone(t *testing.T, ctx context.Context, inst *apiInstance, connID, token string) <-chan struct{} {
	t.Helper()
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, inst.server.URL)
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: connID})
	req.Header().Set("Authorization", "Bearer "+token)

	done := make(chan struct{})
	go func() {
		defer close(done)
		stream, err := client.Commands(ctx, req)
		if err != nil {
			return
		}
		defer func() { _ = stream.Close() }()
		for stream.Receive() {
		}
	}()
	waitFor(t, "the connector's stream to attach", func() bool { return inst.dispatcher.HasSubscriber(connID) })
	return done
}

// deleteConnectorHTTP calls the REST delete the operator's browser calls.
func deleteConnectorHTTP(t *testing.T, url string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE %s = %d, want 204", url, resp.StatusCode)
	}
}

// requireStreamEnded fails unless the connector's stream has been hung up.
func requireStreamEnded(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the connector's stream outlived the connector it belongs to")
	}
}

func TestDeletingAConnectorEndsItsStream(t *testing.T) {
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	a := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := openCommandsUntilDone(t, ctx, a, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))

	deleteConnectorHTTP(t, a.server.URL+"/api/connectors/"+connID)

	requireStreamEnded(t, done)
	if a.dispatcher.HasSubscriber(connID) {
		t.Fatal("the deleted connector still has a stream registered")
	}
}

func TestDeletingAConnectorEndsAStreamHeldByAnotherReplica(t *testing.T) {
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	a := newAPIInstance(t, st)
	b := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The connector's one stream lands on B; the operator's delete lands on A.
	done := openCommandsUntilDone(t, ctx, b, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))
	if a.dispatcher.HasSubscriber(connID) {
		t.Fatal("instance A holds the stream too, so revoking from A proves nothing")
	}

	deleteConnectorHTTP(t, a.server.URL+"/api/connectors/"+connID)

	requireStreamEnded(t, done)
	if b.dispatcher.HasSubscriber(connID) {
		t.Fatal("the deleted connector still has a stream registered on instance B")
	}
}
