// What a dispatch is told when the connector's ack never comes. These are the two waits
// that stand between a run and the cluster, and the case they lacked was an ack lost to
// somebody else's over-limit report. Every case arranges the connector it describes: it
// holds a live Commands stream, and the refusal cases send a real over-limit
// ListResourcesResult over a real ReportStatus and let connect-go discard it.
package api

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// ackPath is one of the two dispatch waits: what has to be arranged for the
// connector to be asked at all, the sentinel the failure wears, the audit action
// that records it, and what the cluster says when it refuses outright, so that case
// can be told apart from this one.
type ackPath struct {
	name     string
	arrange  func(t *testing.T, s *Server, mem *store.Memory, connID string)
	sentinel error
	action   string
	refusal  string
}

func ackPaths() []ackPath {
	return []ackPath{{
		name: "the namespace a per-run scope needs",
		arrange: func(t *testing.T, s *Server, mem *store.Memory, connID string) {
			ephemeralScope(t, mem, connID, "prod", store.EphemeralNSPerRun)
			reportArgoScope(t, mem, connID, store.ArgoScopeCluster)
		},
		sentinel: errEphemeralNamespace,
		action:   auditActionNamespaceCreate,
		refusal:  `namespace "dw-runs-x" is outside the prefix "other-" this ArgoConnection authorises`,
	}, {
		name: "the identity an approved spec needs",
		arrange: func(t *testing.T, s *Server, mem *store.Memory, connID string) {
			approveSpec(t, s, mem, connID, store.SASubjectUser, "alice")
		},
		sentinel: errRunIdentity,
		action:   auditActionRunIdentityProvision,
		refusal:  `roles.rbac.authorization.k8s.io "dagweave-run-x" is forbidden: user cannot escalate to secrets/get`,
	}}
}

// Somebody else's namespace listing goes over the channel limit while a run is waiting
// on its ack, the report stream dies unread, and the run is told what happened rather
// than that its connector was quiet.
func TestAnAckLostToAnOversizedReportSaysWhatTookIt(t *testing.T) {
	for _, path := range ackPaths() {
		t.Run(path.name, func(t *testing.T) {
			shortenAckTimeouts(t, time.Second)
			s, mem, inst, connID, priv, wfID := ackReplica(t)
			path.arrange(t, s, mem, connID)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			refused := answersEveryCommandWithAnOversizedReport(t, ctx, inst, connID, priv)

			_, err := dispatch(t, s, connID, wfID, "prod")
			if refused() == 0 {
				t.Fatal("no report was refused for size, so this test is not arranging the thing it is about")
			}
			if !s.Dispatcher.CanReachConnector(connID) {
				t.Error("the connector came out unreachable; Commands is a separate RPC and the refusal is supposed to leave it alone")
			}
			assertExplainsTheLostAck(t, err, path.sentinel)
			if reason := ackAuditReason(t, mem, path.action); reason != "no_ack_oversized_report" {
				t.Errorf("the trail records reason=%q, which reads the same as a connector that said nothing at all", reason)
			}
		})
	}
}

// The common case, and the one a size hint would spoil. This connector is
// attached and its ReportStatus works, so a refusal is something that could have
// been recorded against it; nothing was, and it is merely slow.
func TestAConnectedConnectorThatIsMerelySlowIsNotBlamedForASize(t *testing.T) {
	for _, path := range ackPaths() {
		t.Run(path.name, func(t *testing.T) {
			shortenAckTimeouts(t, time.Second)
			s, mem, inst, connID, priv, wfID := ackReplica(t)
			path.arrange(t, s, mem, connID)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			holdsAStreamAndAnswersNothing(t, ctx, inst, connID, priv)

			_, err := dispatch(t, s, connID, wfID, "prod")
			assertBlamesNoSize(t, err, path.sentinel)
			if reason := ackAuditReason(t, mem, path.action); reason != "no_ack" {
				t.Errorf("the trail records reason=%q for a wait nothing was refused during", reason)
			}
		})
	}
}

// The window, on the dispatch-wait path. A connector that was refused something before
// the wait began answered nothing this time, and blaming the old refusal would turn
// the sentence into a permanent label.
func TestARefusalBeforeTheWaitIsNotBlamedOnTheAckThatFollows(t *testing.T) {
	for _, path := range ackPaths() {
		t.Run(path.name, func(t *testing.T) {
			shortenAckTimeouts(t, 500*time.Millisecond)
			s, mem, inst, connID, priv, wfID := ackReplica(t)
			path.arrange(t, s, mem, connID)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			holdsAStreamAndAnswersNothing(t, ctx, inst, connID, priv)
			refuseOneReportNow(t, inst, connID, priv)
			// Out the far side of the window the wait below will ask about.
			time.Sleep(600 * time.Millisecond)

			_, err := dispatch(t, s, connID, wfID, "prod")
			assertBlamesNoSize(t, err, path.sentinel)
		})
	}
}

// assertExplainsTheLostAck checks that the limit that took the answer is named, the
// reader is told the size was not theirs, and the sentinel is still on the error where
// the run row and every caller downstream read it.
func assertExplainsTheLostAck(t *testing.T, err error, sentinel error) {
	t.Helper()
	if err == nil {
		t.Fatal("the dispatch succeeded, so there is no lost ack here to explain")
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("the caller gets %v, which no longer wraps %q", err, sentinel)
	}
	msg := err.Error()
	if !strings.Contains(msg, strconv.Itoa(connectorReadMaxBytes)) {
		t.Errorf("the caller reads %q, which does not name the %d-byte limit that took the answer", msg, connectorReadMaxBytes)
	}
	if !strings.Contains(msg, "cut the connection") {
		t.Errorf("the caller reads %q, which never says what went missing: the report stream the ack was riding on", msg)
	}
	if !strings.Contains(msg, "another reply") {
		t.Errorf("the caller reads %q, which sends the reader off to shrink a request that was never the problem; an ack is never over the limit", msg)
	}
}

// assertBlamesNoSize is the other direction. Most timeouts are an ordinary slow
// connector, and a message that reaches for the limit whenever anything is slow
// is worth less than the bare sentence it replaced.
func assertBlamesNoSize(t *testing.T, err error, sentinel error) {
	t.Helper()
	if err == nil {
		t.Fatal("the dispatch succeeded, so nothing here waited out an ack")
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("the caller gets %v, which no longer wraps %q", err, sentinel)
	}
	msg := err.Error()
	if strings.Contains(msg, strconv.Itoa(connectorReadMaxBytes)) {
		t.Errorf("the caller reads %q, blaming a limit nothing hit during this wait", msg)
	}
	if strings.Contains(msg, "somebody else's") {
		t.Errorf("the caller reads %q, handing the reader a culprit this wait has no evidence of", msg)
	}
	if !strings.Contains(msg, "is connected") {
		t.Errorf("the caller reads %q, and will not say the connector is connected; its Commands stream is attached to this very replica", msg)
	}
}

// ackReplica is one replica that both dispatches and serves the connector's own
// RPCs, which is what an outstanding ack and a refused report have to share. The
// hand-off between replicas is pinned elsewhere; what needs a real server here is
// the refusal, which only connect-go can produce.
func ackReplica(t *testing.T) (*Server, *store.Memory, *apiInstance, string, ed25519.PrivateKey, string) {
	t.Helper()
	s, mem, _, _, wfID := scopeServer(t)
	s.EphemeralNamespaces = mem
	s.SASpecs = mem
	s.Dispatcher.Store = mem
	s.Dispatcher.PollInterval = 5 * time.Millisecond

	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(mem, mem, s.Dispatcher, nil)))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go s.Dispatcher.Run(ctx)

	connID, priv := enrolledOwnedConnector(t, mem, "acme")
	return s, mem, &apiInstance{dispatcher: s.Dispatcher, server: srv}, connID, priv, wfID
}

// shortenAckTimeouts brings the two thirty-second production waits down to
// something a test can sit through. Nothing in this package runs in parallel.
func shortenAckTimeouts(t *testing.T, d time.Duration) {
	t.Helper()
	ns, ri := namespaceAckTimeout, runIdentityAckTimeout
	namespaceAckTimeout, runIdentityAckTimeout = d, d
	t.Cleanup(func() { namespaceAckTimeout, runIdentityAckTimeout = ns, ri })
}

// answersEveryCommandWithAnOversizedReport plays a connector that loses acks to an
// oversized report. It takes the command it is meant to ack, never acks it, and answers
// on the same report stream with an over-limit list result for a command nobody here
// asked about, which is what one big namespace does to everybody else's acks.
func answersEveryCommandWithAnOversizedReport(t *testing.T, ctx context.Context, inst *apiInstance, connID string, priv ed25519.PrivateKey) func() int {
	t.Helper()
	cmds := openCommands(t, ctx, inst, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))
	hc, closeIdle := h2cTransport(&wireCounter{})
	t.Cleanup(closeIdle)
	client := connectorv1connect.NewConnectorServiceClient(hc, inst.server.URL)

	var refused atomic.Int64
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-cmds:
				rs := client.ReportStatus(ctx)
				rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
				_ = rs.Send(oversizedListResult("cmd-somebody-elses-list"))
				if _, err := rs.CloseAndReceive(); connect.CodeOf(err) == connect.CodeResourceExhausted {
					refused.Add(1)
				}
			}
		}
	}()
	return func() int { return int(refused.Load()) }
}

// holdsAStreamAndAnswersNothing is the ordinary wedged connector: attached, with a
// ReportStatus that works, and no answer to the command it was sent.
func holdsAStreamAndAnswersNothing(t *testing.T, ctx context.Context, inst *apiInstance, connID string, priv ed25519.PrivateKey) {
	t.Helper()
	openCommands(t, ctx, inst, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))
	reportUnderTheLimit(t, inst, connID, priv)
}

// refuseOneReportNow puts a real refusal on the connector and waits for connect-go
// to return it, so the record is in the past before the wait under test starts.
func refuseOneReportNow(t *testing.T, inst *apiInstance, connID string, priv ed25519.PrivateKey) {
	t.Helper()
	hc, closeIdle := h2cTransport(&wireCounter{})
	defer closeIdle()
	client := connectorv1connect.NewConnectorServiceClient(hc, inst.server.URL)
	rs := client.ReportStatus(context.Background())
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	_ = rs.Send(oversizedListResult("cmd-somebody-elses-list"))
	if _, err := rs.CloseAndReceive(); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("the over-limit report came back %v, so there is no stale refusal for this test to leave alone", err)
	}
}

// ackAuditReason reads the reason off the one event the failed wait recorded.
func ackAuditReason(t *testing.T, mem *store.Memory, action string) string {
	t.Helper()
	events := specEvents(t, mem, action)
	if len(events) != 1 {
		t.Fatalf("recorded %d %s events, want the one the failed wait wrote", len(events), action)
	}
	var details map[string]any
	if err := json.Unmarshal(events[0].Details, &details); err != nil {
		t.Fatalf("decode audit details: %v", err)
	}
	reason, _ := details["reason"].(string)
	return reason
}
