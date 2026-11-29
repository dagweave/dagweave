package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

func enrollReq(token string, pub []byte) *connect.Request[connectorv1.EnrollRequest] {
	return connect.NewRequest(&connectorv1.EnrollRequest{
		EnrollmentToken:    token,
		ConnectorPublicKey: pub,
		ClusterId:          "cluster-1",
		ConnectorVersion:   "v1",
	})
}

// A second use of the token fails because the token is spent, not because a key is already bound.
func TestEnrollTokenIsSingleUse(t *testing.T) {
	st := store.NewMemory()
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	id, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	if _, err := svc.Enroll(context.Background(), enrollReq(token, pub)); err != nil {
		t.Fatalf("first Enroll: %v", err)
	}

	// Spent: the hash no longer resolves to a connector at all.
	if _, err := st.GetConnectorByTokenHash(store.HashToken(token)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("token still resolves after enrollment: err = %v, want ErrNotFound", err)
	}

	// So a stolen token presenting a fresh key reads as an unknown token.
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	_, err := svc.Enroll(context.Background(), enrollReq(token, other))
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("re-use of a spent token: want Unauthenticated, got %v (err=%v)", got, err)
	}
	c, _ := st.GetConnectorByID(id)
	if !bytes.Equal(c.PublicKey, pub) {
		t.Fatal("a spent token rebound the connector to another key")
	}
}

func TestEnrollFirstBinds(t *testing.T) {
	st := store.NewMemory()
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	id, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	// First enroll binds the presented key and marks the connector enrolled.
	resp, err := svc.Enroll(context.Background(), enrollReq(token, pub))
	if err != nil {
		t.Fatalf("first Enroll: %v", err)
	}
	if !resp.Msg.Accepted || resp.Msg.ConnectorId != id {
		t.Fatalf("unexpected response: %+v", resp.Msg)
	}
	c, _ := st.GetConnectorByID(id)
	if !c.Enrolled {
		t.Fatalf("connector should be enrolled after first Enroll")
	}

}

// Unauthenticated does not mean unlimited: token guessing is throttled per source IP.
func TestEnrollIsThrottledPerSourceIP(t *testing.T) {
	st := store.NewMemory()
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	var err error
	for i := 0; i < enrollBurst+2; i++ {
		_, err = svc.Enroll(context.Background(), enrollReq("guess-"+strconv.Itoa(i), pub))
	}
	if got := connect.CodeOf(err); got != connect.CodeResourceExhausted {
		t.Fatalf("attempt %d: want ResourceExhausted, got %v (err=%v)", enrollBurst+2, got, err)
	}
}

// A store whose token hash outlives the bind, standing in for a clear that failed.
type stickyTokenStore struct {
	*store.Memory
	id string
}

func (s stickyTokenStore) GetConnectorByTokenHash(string) (store.Connector, error) {
	return s.Memory.GetConnectorByID(s.id)
}

// The first-key-wins check still holds if the token somehow survives the bind.
func TestEnrollFirstKeyWins(t *testing.T) {
	st := store.NewMemory()
	id, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sticky := stickyTokenStore{Memory: st, id: id}
	svc := NewConnectorService(sticky, st, NewDispatcher(), nil)

	if _, err := svc.Enroll(context.Background(), enrollReq(token, pub)); err != nil {
		t.Fatalf("first Enroll: %v", err)
	}

	// The same key is the real connector re-enrolling: idempotent success.
	if _, err := svc.Enroll(context.Background(), enrollReq(token, pub)); err != nil {
		t.Fatalf("idempotent re-enroll: %v", err)
	}

	// A different key is a stolen token and is refused.
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	_, err := svc.Enroll(context.Background(), enrollReq(token, other))
	if got := connect.CodeOf(err); got != connect.CodePermissionDenied {
		t.Fatalf("mismatched-key re-enroll: want PermissionDenied, got %v (err=%v)", got, err)
	}
}

// Single-use only retires a token once somebody spends it; this is the window before that, which a leaked token would otherwise keep open forever.
func TestEnrollRejectsExpiredToken(t *testing.T) {
	st := store.NewMemory()
	st.EnrollmentTokenTTL = -time.Minute
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	id, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	_, err := svc.Enroll(context.Background(), enrollReq(token, pub))
	if got := connect.CodeOf(err); got != connect.CodePermissionDenied {
		t.Fatalf("expired token: want PermissionDenied, got %v (err=%v)", got, err)
	}
	c, _ := st.GetConnectorByID(id)
	if c.Enrolled || len(c.PublicKey) != 0 {
		t.Fatalf("an expired token still enrolled the connector: %+v", c)
	}

	// A token still inside its window is unaffected by the check.
	fresh := store.NewMemory()
	freshSvc := NewConnectorService(fresh, fresh, NewDispatcher(), nil)
	_, liveToken, _ := fresh.CreateConnector("alice", "c")
	if _, err := freshSvc.Enroll(context.Background(), enrollReq(liveToken, pub)); err != nil {
		t.Fatalf("unexpired token: %v", err)
	}
}

// The rotation case: a reinstall keeps its keypair Secret, arrives with a fresh token, and must not become a second connector holding the first one's key.
func TestEnrollRefusesKeyBoundToAnotherConnector(t *testing.T) {
	st := store.NewMemory()
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	firstID, firstToken, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	if _, err := svc.Enroll(context.Background(), enrollReq(firstToken, pub)); err != nil {
		t.Fatalf("first Enroll: %v", err)
	}

	// Same cluster, same keypair Secret, brand-new unspent token.
	secondID, rotated, _ := st.CreateConnector("alice", "c-again")
	_, err := svc.Enroll(context.Background(), enrollReq(rotated, pub))
	if got := connect.CodeOf(err); got != connect.CodePermissionDenied {
		t.Fatalf("rotated token with an already-bound key: want PermissionDenied, got %v (err=%v)", got, err)
	}

	second, _ := st.GetConnectorByID(secondID)
	if second.Enrolled {
		t.Fatalf("a rotated token bound a second connector to the first one's key")
	}
	if bound, err := st.GetConnectorByPublicKey(pub); err != nil || bound.ID != firstID {
		t.Fatalf("key now resolves to %q (err %v), want %q", bound.ID, err, firstID)
	}

	// A different cluster generating its own keypair still enrolls on that token.
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := svc.Enroll(context.Background(), enrollReq(rotated, other)); err != nil {
		t.Fatalf("unrelated key on the same token: %v", err)
	}
}

func TestEnrollRejections(t *testing.T) {
	st := store.NewMemory()
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	_, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	// Blank token.
	_, err := svc.Enroll(context.Background(), enrollReq("", pub))
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("blank token: want Unauthenticated, got %v", got)
	}

	// Unknown token.
	_, err = svc.Enroll(context.Background(), enrollReq("not-a-real-token", pub))
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("unknown token: want Unauthenticated, got %v", got)
	}

	// Wrong-size public key.
	_, err = svc.Enroll(context.Background(), enrollReq(token, []byte("too-short")))
	if got := connect.CodeOf(err); got != connect.CodeInvalidArgument {
		t.Fatalf("bad key size: want InvalidArgument, got %v", got)
	}
}

// enrolAuditIP runs one Enroll through the real OuterHandler from httptest's
// 127.0.0.1 peer, carrying the given X-Forwarded-For, and returns the address the
// audit row recorded.
func enrolAuditIP(t *testing.T, trusted []*net.IPNet, xff string) string {
	t.Helper()
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, TrustedProxies: trusted}
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	svc.Audit = st

	srv := httptest.NewServer(s.OuterHandler(svc))
	defer srv.Close()

	_, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)

	client := connectorv1connect.NewEnrollmentServiceClient(http.DefaultClient, srv.URL)
	req := enrollReq(token, pub)
	if xff != "" {
		req.Header().Set("X-Forwarded-For", xff)
	}
	if _, err := client.Enroll(context.Background(), req); err != nil {
		t.Fatalf("Enroll: %v", err)
	}

	rows, err := st.ListAudit(store.AuditFilter{OwnerID: "alice"})
	if err != nil || len(rows) == 0 {
		t.Fatalf("ListAudit: %v rows=%d", err, len(rows))
	}
	return rows[0].ActorIP
}

// TestEnrolNamesTheClusterNotTheProxy: an enrolment arriving through a trusted
// reverse proxy must audit the cluster's address, and an untrusted peer's
// X-Forwarded-For must be ignored. Reading the socket peer alone would record the
// proxy for every enrolment.
func TestEnrolNamesTheClusterNotTheProxy(t *testing.T) {
	_, loopback, err := net.ParseCIDR("127.0.0.0/8")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}

	if got := enrolAuditIP(t, []*net.IPNet{loopback}, "203.0.113.9"); got != "203.0.113.9" {
		t.Errorf("behind a trusted proxy the audit kept %q, want 203.0.113.9: every enrolment row would name the proxy and none would name a cluster", got)
	}
	if got := enrolAuditIP(t, nil, "198.51.100.7"); got != "127.0.0.1" {
		t.Errorf("with no trusted proxy the audit kept %q, want 127.0.0.1: a forged X-Forwarded-For chose its own identity", got)
	}
}

// enrolThrottleClient serves Enroll over the real OuterHandler with 127.0.0.0/8
// trusted, which is where httptest's peer sits. So the peer is a proxy the api
// believes, and with no header naming a client the walk runs out and clientIP has
// nowhere to fall back to but the proxy.
func enrolThrottleClient(t *testing.T) connectorv1connect.EnrollmentServiceClient {
	t.Helper()
	_, loopback, err := net.ParseCIDR("127.0.0.0/8")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, TrustedProxies: []*net.IPNet{loopback}}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, NewDispatcher(), nil)))
	t.Cleanup(srv.Close)
	return connectorv1connect.NewEnrollmentServiceClient(http.DefaultClient, srv.URL)
}

// enrolCode presents token and returns the connect code, so the throttle's
// ResourceExhausted is distinguishable from the Unauthenticated an invented token
// earns on its way past it.
func enrolCode(t *testing.T, c connectorv1connect.EnrollmentServiceClient, token, xff string) connect.Code {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	req := enrollReq(token, pub)
	if xff != "" {
		req.Header().Set("X-Forwarded-For", xff)
	}
	_, callErr := c.Enroll(context.Background(), req)
	return connect.CodeOf(callErr)
}

// TestEnrolThrottleIsNotOneBucketForTheInternet: Enroll is the one limiter on a
// route that is public and unauthenticated, and behind a CDN the api often cannot
// name the caller. When it cannot, keying the address it does have keys the proxy
// itself, so twenty requests a minute from one script would empty the bucket every
// install draws from. The token is the fallback; where the address does name a
// caller it stays the key, or rotating tokens would buy a fresh bucket per attempt.
func TestEnrolThrottleIsNotOneBucketForTheInternet(t *testing.T) {
	drained := enrolThrottleClient(t)
	exhausted := false
	for i := 0; i < enrollBurst+3; i++ {
		if enrolCode(t, drained, "token-a", "") == connect.CodeResourceExhausted {
			exhausted = true
			break
		}
	}
	if !exhausted {
		t.Fatalf("%d Enrolls on one token were never throttled, so the rest of this test proves nothing", enrollBurst+3)
	}
	if got := enrolCode(t, drained, "token-b", ""); got == connect.CodeResourceExhausted {
		t.Errorf("a second caller was refused off somebody else's flood: with no client address to key, the bucket is our own proxy and one script denies enrolment to everyone")
	}

	rotating := enrolThrottleClient(t)
	for i := 0; i < enrollBurst+3; i++ {
		if enrolCode(t, rotating, fmt.Sprintf("token-%d", i), "203.0.113.9") == connect.CodeResourceExhausted {
			return
		}
	}
	t.Fatalf("%d Enrolls from one client address went unthrottled: a fresh token bought a fresh bucket and the per-address limit is off", enrollBurst+3)
}
