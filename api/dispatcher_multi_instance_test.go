// Two API replicas over one store, which is what a second replica has to survive. A
// connector holds one Commands stream, so it lands on one replica while the REST call
// that dispatches work lands on whichever replica the load balancer picked, and the reply
// comes back on the stream-holding replica while the request blocked on it waits elsewhere.
// Both instances are real: their own Dispatcher, ConnectorService and HTTP server,
// sharing only the store. These tests fail without the leasing or the reply hand-off.
package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// apiInstance is one replica: its own dispatcher and handler over a shared store.
type apiInstance struct {
	dispatcher *Dispatcher
	server     *httptest.Server
	health     *ConnectorHealth
}

// newAPIInstance starts a replica, sweeping fast so a test does not wait on the poll.
func newAPIInstance(t *testing.T, st *store.Memory) *apiInstance {
	t.Helper()
	d := NewDispatcher()
	d.Store = st
	d.PollInterval = 5 * time.Millisecond
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d}
	svc := NewConnectorService(st, st, d, nil)
	srv := httptest.NewServer(s.OuterHandler(svc))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go d.Run(ctx)
	return &apiInstance{dispatcher: d, server: srv, health: svc.Health}
}

// openCommands attaches the connector's one Commands stream to a replica and reports what comes down it.
func openCommands(t *testing.T, ctx context.Context, inst *apiInstance, connID, token string) <-chan *connectorv1.Command {
	t.Helper()
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, inst.server.URL)
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: connID})
	req.Header().Set("Authorization", "Bearer "+token)

	got := make(chan *connectorv1.Command, 4)
	go func() {
		// Over HTTP/1.1 this returns only once the server has something to send.
		stream, err := client.Commands(ctx, req)
		if err != nil {
			return
		}
		defer func() { _ = stream.Close() }()
		for stream.Receive() {
			got <- stream.Msg()
		}
	}()
	waitFor(t, "the connector's stream to attach", func() bool { return inst.dispatcher.HasSubscriber(connID) })
	return got
}

// nextCommand takes the next command the stream carried, or fails saying none came.
func nextCommand(t *testing.T, cmds <-chan *connectorv1.Command, what string) *connectorv1.Command {
	t.Helper()
	select {
	case cmd := <-cmds:
		return cmd
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return nil
	}
}

// waitFor blocks until cond holds, failing the test rather than hanging forever.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestCommandDispatchedOnOneInstanceIsDeliveredByAnother(t *testing.T) {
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

	a := newAPIInstance(t, st)
	b := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	token := mintAssertion(t, priv, connID, time.Now().Add(time.Minute))
	// The connector has one stream and it lands on B.
	cmds := openCommands(t, ctx, b, connID, token)

	// The run is dispatched on A, which holds no stream for this connector at all.
	var runResp struct {
		RunID string `json:"runId"`
	}
	body := []byte(`{"connectorId":"` + connID + `","namespace":"argo","argoInstanceId":"inst-1"}`)
	postJSON(t, a.server.URL+"/api/workflows/"+wfID+"/run", body, http.StatusOK, &runResp)
	if runResp.RunID == "" {
		t.Fatal("run dispatch returned empty runId")
	}
	if a.dispatcher.HasSubscriber(connID) {
		t.Fatal("instance A holds the stream too, so delivery proves nothing")
	}

	cmd := nextCommand(t, cmds, "instance B to deliver the command instance A dispatched")
	if sw := cmd.GetSubmitWorkflow(); sw == nil {
		t.Fatalf("command payload = %T, want SubmitWorkflow", cmd.GetPayload())
	}
}

func TestReplyArrivingAtOneInstanceResolvesAWaiterOnAnother(t *testing.T) {
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)

	a := newAPIInstance(t, st)
	b := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmds := openCommands(t, ctx, b, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))

	// The deploy runs on A: it registers the waiter, then enqueues the apply.
	const cmdID = "cmd-apply-cross-instance"
	ch, release := a.dispatcher.AwaitApply(connID, cmdID)
	defer release()
	if err := a.dispatcher.Enqueue(connID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_ApplyWorkflowTemplate{
			ApplyWorkflowTemplate: &connectorv1.ApplyWorkflowTemplate{},
		},
	}); err != nil {
		t.Fatalf("Enqueue on instance A: %v", err)
	}

	delivered := nextCommand(t, cmds, "instance B to deliver the apply")
	if got := delivered.GetCommandId(); got != cmdID {
		t.Fatalf("delivered command id = %q, want %q", got, cmdID)
	}

	// The connector answers on B, the only replica it has a connection to.
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, b.server.URL)
	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId:   cmdID,
		ApplyResult: &connectorv1.ApplyResourceResult{Ok: true, Kind: "WorkflowTemplate"},
	}); err != nil {
		t.Fatalf("Send apply result to instance B: %v", err)
	}
	if _, err := rs.CloseAndReceive(); err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}

	select {
	case ack := <-ch:
		if !ack.GetOk() {
			t.Fatalf("ack = %+v, want ok", ack)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the waiter on instance A never saw the reply that arrived at instance B")
	}
}

func TestOnlyOneInstanceClaimsACommand(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	a := NewDispatcher()
	a.Store = st
	b := NewDispatcher()
	b.Store = st

	if err := a.Enqueue(connID, &connectorv1.Command{
		CommandId: "cmd-once",
		Payload:   &connectorv1.Command_SubmitWorkflow{SubmitWorkflow: &connectorv1.SubmitWorkflow{}},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	// Both replicas reach for it; the lease is what stops the connector seeing it twice.
	got := len(a.drain(connID)) + len(b.drain(connID))
	if got != 1 {
		t.Fatalf("two instances drained %d copies of one command, want exactly 1", got)
	}
}

func TestAClaimLeftByADeadInstanceIsReclaimed(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	dead := NewDispatcher()
	dead.Store = st
	// A lease that has already run out is what a replica that died mid-delivery leaves.
	dead.LeaseTTL = 0
	live := NewDispatcher()
	live.Store = st

	if err := dead.Enqueue(connID, &connectorv1.Command{
		CommandId: "cmd-stranded",
		Payload:   &connectorv1.Command_SubmitWorkflow{SubmitWorkflow: &connectorv1.SubmitWorkflow{}},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if len(dead.drain(connID)) != 1 {
		t.Fatal("the instance that then died never claimed the command")
	}

	cmds := live.drain(connID)
	if len(cmds) != 1 {
		t.Fatalf("surviving instance reclaimed %d commands, want the stranded one", len(cmds))
	}
	if cmds[0].GetCommandId() != "cmd-stranded" {
		t.Fatalf("reclaimed %q, want cmd-stranded", cmds[0].GetCommandId())
	}
}

func TestALiveClaimIsNotStolen(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	holder := NewDispatcher()
	holder.Store = st
	other := NewDispatcher()
	other.Store = st

	if err := holder.Enqueue(connID, &connectorv1.Command{
		CommandId: "cmd-in-flight",
		Payload:   &connectorv1.Command_SubmitWorkflow{SubmitWorkflow: &connectorv1.SubmitWorkflow{}},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if len(holder.drain(connID)) != 1 {
		t.Fatal("holder did not claim the command")
	}

	// The holder is alive and mid-send, so its lease has to hold the other replica off.
	if cmds := other.drain(connID); len(cmds) != 0 {
		t.Fatalf("another instance took %d commands still leased to a live one, want 0", len(cmds))
	}
}

// streamOnB attaches the connector's one Commands stream to dispatcher b and
// answers every EnsureNamespace and EnsureRunIdentity on it, the way the real
// ReportStatus handler does: through RouteReply, so a reply nobody here wants is
// parked for the replica that does.
func streamOnB(t *testing.T, b *Dispatcher, connID string) {
	t.Helper()
	sub := b.Subscribe(connID)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range b.drain(connID) {
				var msg *connectorv1.StatusUpdate
				switch {
				case cmd.GetEnsureNamespace() != nil:
					msg = &connectorv1.StatusUpdate{CommandId: cmd.GetCommandId(),
						NamespaceResult: &connectorv1.NamespaceResult{
							Ok: true, Name: cmd.GetEnsureNamespace().GetTarget().GetNamespace()}}
				case cmd.GetEnsureRunIdentity() != nil:
					msg = &connectorv1.StatusUpdate{CommandId: cmd.GetCommandId(),
						RunIdentityResult: &connectorv1.RunIdentityResult{Ok: true, ServiceAccountName: "sa-run"}}
				}
				if msg != nil {
					b.RouteReply(connID, msg)
				}
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		b.Unsubscribe(connID, sub)
	})
}

// A per-run ephemeral namespace is the strongest form of the cross-replica case: the
// dispatch cannot proceed until the connector says the namespace exists, so the replica
// serving the REST call has to reach a connector it has no stream to and collect the answer.
func TestARunNeedingANamespaceDispatchesFromTheReplicaWithoutTheStream(t *testing.T) {
	sA, mem, _, connID, wfID := scopeServer(t)
	sA.EphemeralNamespaces = mem
	sA.Dispatcher.Store = mem
	sA.Dispatcher.PollInterval = 5 * time.Millisecond

	b := NewDispatcher()
	b.Store = mem
	b.PollInterval = 5 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sA.Dispatcher.Run(ctx)
	go b.Run(ctx)

	streamOnB(t, b, connID)
	reportArgoScope(t, mem, connID, store.ArgoScopeCluster)
	ephemeralScope(t, mem, connID, "prod", store.EphemeralNSPerRun)

	if sA.Dispatcher.HasSubscriber(connID) {
		t.Fatal("instance A holds the stream too, so dispatching from it proves nothing")
	}

	runID, err := dispatch(t, sA, connID, wfID, "prod")
	if err != nil {
		t.Fatalf("dispatch on the replica without the connector's stream: %v", err)
	}
	if runID == "" {
		t.Fatal("dispatch returned no run id")
	}

	// Ready lands only once the ack reached A, so this is the round trip, not the gate.
	row, err := mem.FindEphemeralNamespaceForRun("acme", runID)
	if err != nil {
		t.Fatalf("FindEphemeralNamespaceForRun: %v", err)
	}
	if row.State != store.EphemeralNSReady {
		t.Fatalf("namespace ledger state = %q, want %q; the connector's ack never reached the waiter on A",
			row.State, store.EphemeralNSReady)
	}
}

// The run-identity ack over the real wire: enqueued on A, delivered by B, and answered
// on B's ReportStatus, the only connection the connector has. A run cannot proceed
// without this ack.
func TestARunIdentityAckReachesItsWaiterOnAnotherInstance(t *testing.T) {
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)

	a := newAPIInstance(t, st)
	b := newAPIInstance(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmds := openCommands(t, ctx, b, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))

	const cmdID = "cmd-identity-cross-instance"
	ch, release := a.dispatcher.AwaitRunIdentity(connID, cmdID)
	defer release()
	if err := a.dispatcher.Enqueue(connID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_EnsureRunIdentity{
			EnsureRunIdentity: &connectorv1.EnsureRunIdentity{},
		},
	}); err != nil {
		t.Fatalf("Enqueue on instance A: %v", err)
	}

	delivered := nextCommand(t, cmds, "instance B to deliver the EnsureRunIdentity")
	if got := delivered.GetCommandId(); got != cmdID {
		t.Fatalf("delivered command id = %q, want %q", got, cmdID)
	}

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, b.server.URL)
	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId:         cmdID,
		RunIdentityResult: &connectorv1.RunIdentityResult{Ok: true, ServiceAccountName: "sa-run"},
	}); err != nil {
		t.Fatalf("Send run-identity result to instance B: %v", err)
	}
	if _, err := rs.CloseAndReceive(); err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}

	select {
	case ack := <-ch:
		if got := ack.GetServiceAccountName(); got != "sa-run" {
			t.Fatalf("ack service account = %q, want sa-run", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the run-identity waiter on instance A never saw the ack that arrived at instance B")
	}
}

// A replica that dies holding a stream stops answering for it, or every dispatch
// on the survivor waits out an ack timeout for a connector that is plainly gone.
func TestAStreamLeaseFromADeadReplicaLapses(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	dead := NewDispatcher()
	dead.Store = st
	live := NewDispatcher()
	live.Store = st

	dead.Subscribe(connID)
	if !live.CanReachConnector(connID) {
		t.Fatal("the survivor cannot see a stream another live replica is holding")
	}

	if err := st.HoldConnectorStream(connID, dead.InstanceID, -time.Second); err != nil {
		t.Fatalf("HoldConnectorStream: %v", err)
	}
	if live.CanReachConnector(connID) {
		t.Fatal("a lapsed lease still reports the connector as reachable, so a dead replica answers for it forever")
	}
}
