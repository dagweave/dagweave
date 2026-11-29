package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// connectorLogsServer wires a server over a Memory store with a
// real Dispatcher, so the read helper can round-trip to a stub connector. checker
// may be nil, which is RBAC off.
func connectorLogsServer(checker authz.Checker) (*Server, *store.Memory) {
	mem := store.NewMemory()
	return &Server{
		Store:      mem,
		Connectors: mem,
		Audit:      mem,
		Dispatcher: NewDispatcher(),
		Authz:      checker,
	}, mem
}

// seedConnector registers an enrolled connector owned by uid.
func seedConnector(t *testing.T, mem *store.Memory, uid string) string {
	t.Helper()
	id, _, err := mem.CreateConnector(uid, "prod")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	return id
}

// playLogConnector stands in for a live connector: it polls the dispatcher for the
// enqueued GetConnectorLogs command and answers it with the canned result,
// correlated by the command_id dagweave generated. Mirrors playSourceConnector.
func playLogConnector(d *Dispatcher, connectorID string, res *connectorv1.GetConnectorLogsResult) {
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, cmd := range d.drain(connectorID) {
				if cmd.GetGetConnectorLogs() != nil {
					d.ResolveConnectorLogs(connectorID, cmd.GetCommandId(), res)
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

func logsReq(s *Server, uid, connectorID, query string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := reqAs(http.MethodGet, "", uid)
	if query != "" {
		r.URL.RawQuery = query
	}
	r.SetPathValue("id", connectorID)
	s.connectorLogsHandler(w, r)
	return w
}

// auditActions lists the recorded actions for uid, so a test can assert the trail.
func auditActions(t *testing.T, mem *store.Memory, uid string) []store.AuditEvent {
	t.Helper()
	events, err := mem.ListAudit(store.AuditFilter{OwnerID: uid})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	return events
}

// The headline: an admin reads the connector's own log lines through the channel
// the connector already holds, and the read lands in the audit trail.
func TestConnectorLogsRoundTrip(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleAdmin))
	id := seedConnector(t, mem, "u1")

	playLogConnector(s.Dispatcher, id, &connectorv1.GetConnectorLogsResult{
		Lines:     []string{"reconciling ArgoConnection", "submit refused: forbidden"},
		Truncated: true,
		PodName:   "connector-0",
	})

	w := logsReq(s, "u1", id, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", w.Code, w.Body.String())
	}
	var got connectorLogsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if strings.Join(got.Lines, "|") != "reconciling ArgoConnection|submit refused: forbidden" {
		t.Fatalf("lines = %q, want the connector's two lines", got.Lines)
	}
	if !got.Truncated {
		t.Fatal("truncated was dropped between connector and caller")
	}
	if got.PodName != "connector-0" {
		t.Fatalf("podName = %q, want connector-0 so the reader knows which replica answered", got.PodName)
	}

	events := auditActions(t, mem, "u1")
	if len(events) != 1 || events[0].Action != auditActionConnectorLogs {
		t.Fatalf("audit = %+v, want one %s event", events, auditActionConnectorLogs)
	}
	if events[0].Outcome != store.AuditOutcomeSuccess || events[0].ObjectID != id {
		t.Fatalf("audit event = %+v, want a success on connector %s", events[0], id)
	}
	// The lines are what makes this a privileged read; they must not be in the trail.
	if strings.Contains(string(events[0].Details), "submit refused") {
		t.Fatalf("audit details carried the log lines: %s", events[0].Details)
	}
}

// This is gated tighter than editing a workflow. An editor holds
// connector:read and every write verb, and must still be refused here.
func TestConnectorLogsRefusesEditor(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleEditor))
	id := seedConnector(t, mem, "u1")

	w := logsReq(s, "u1", id, "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 for an editor: %s", w.Code, w.Body.String())
	}
}

func TestConnectorLogsRefusesViewer(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleViewer))
	id := seedConnector(t, mem, "u1")

	if w := logsReq(s, "u1", id, ""); w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 for a viewer", w.Code)
	}
}

func TestConnectorLogsAllowsOwner(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleOwner))
	id := seedConnector(t, mem, "u1")
	playLogConnector(s.Dispatcher, id, &connectorv1.GetConnectorLogsResult{Lines: []string{"ok"}})

	if w := logsReq(s, "u1", id, ""); w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 for an owner", w.Code)
	}
}

// A refusal has to land in the trail too, or it cannot answer who has been trying.
func TestConnectorLogsAuditsTheRefusal(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleEditor))
	id := seedConnector(t, mem, "u1")

	logsReq(s, "u1", id, "")

	events := auditActions(t, mem, "u1")
	if len(events) != 1 {
		t.Fatalf("audit holds %d events, want the refused attempt", len(events))
	}
	want := auditActionForRefusal(authz.ActionConnectorLogs)
	if events[0].Action != want || events[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("audit event = %+v, want a denied %s", events[0], want)
	}
	if events[0].ObjectID != id {
		t.Fatalf("audit object = %q, want the connector that was refused", events[0].ObjectID)
	}
}

// Someone else's connector is a uniform 404: the gate passes on the caller's own
// team, so ownership is what stops the read, and it must not leak existence.
func TestConnectorLogsHidesAnotherTenantsConnector(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleOwner))
	other := seedConnector(t, mem, "u2")

	if w := logsReq(s, "u1", other, ""); w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 for another tenant's connector", w.Code)
	}
	if w := logsReq(s, "u1", "no-such-connector", ""); w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 for an unknown connector", w.Code)
	}
}

// An offline connector drains nothing, so the read times out. That is the answer
// to "why did my dispatch not arrive", so it must be reported, not hung on.
func TestConnectorLogsFromASilentConnector(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleOwner))
	id := seedConnector(t, mem, "u1")

	r := reqAs(http.MethodGet, "", "u1")
	// Cut the wait short rather than sitting out connectorLogsTimeout.
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Millisecond)
	defer cancel()
	w := httptest.NewRecorder()
	r = r.WithContext(ctx)
	r.SetPathValue("id", id)
	s.connectorLogsHandler(w, r)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502 when the connector never answers: %s", w.Code, w.Body.String())
	}
	events := auditActions(t, mem, "u1")
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeFailure {
		t.Fatalf("audit = %+v, want the failed read recorded", events)
	}
}

// A connector that cannot answer says so in the result, and that is a 502 with
// its message rather than an empty 200 pretending there were no logs.
func TestConnectorLogsSurfacesTheConnectorError(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleOwner))
	id := seedConnector(t, mem, "u1")
	playLogConnector(s.Dispatcher, id, &connectorv1.GetConnectorLogsResult{
		Error: "connector log capture is not enabled on this connector",
	})

	w := logsReq(s, "u1", id, "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "not enabled") {
		t.Fatalf("body = %s, want the connector's own reason", w.Body.String())
	}
}

// RBAC off must not gate: the seam is opt-in like every other authorize() call site.
func TestConnectorLogsRBACOff(t *testing.T) {
	s, mem := connectorLogsServer(nil)
	id := seedConnector(t, mem, "u1")
	playLogConnector(s.Dispatcher, id, &connectorv1.GetConnectorLogsResult{Lines: []string{"line"}})

	if w := logsReq(s, "u1", id, ""); w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 with RBAC off", w.Code)
	}
}

func TestConnectorLogTailParam(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"", defaultConnectorLogLines},
		{"tail=junk", defaultConnectorLogLines},
		{"tail=0", defaultConnectorLogLines},
		{"tail=-5", defaultConnectorLogLines},
		{"tail=50", 50},
		{"tail=999999", maxConnectorLogLines},
	} {
		r := httptest.NewRequest(http.MethodGet, "/?"+tc.query, nil)
		if got := connectorLogTailParam(r); got != tc.want {
			t.Fatalf("tail for %q = %d, want %d", tc.query, got, tc.want)
		}
	}
}

// The dispatcher correlator mirrors AwaitSourceItem: the registered waiter gets
// its result, an unmatched id is dropped, and a reply after release is a no-op.
func TestDispatcherAwaitConnectorLogsRoundTrip(t *testing.T) {
	d := NewDispatcher()
	ch, release := d.AwaitConnectorLogs("conn", "cmd-logs")
	defer release()

	want := &connectorv1.GetConnectorLogsResult{Lines: []string{"a"}}
	d.ResolveConnectorLogs("conn", "cmd-logs", want)

	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("resolved with wrong result: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("AwaitConnectorLogs channel never received the resolved result")
	}
}

func TestDispatcherResolveConnectorLogsWithoutWaiterIsDropped(t *testing.T) {
	d := NewDispatcher()
	d.ResolveConnectorLogs("conn", "unknown", &connectorv1.GetConnectorLogsResult{})
}

func TestDispatcherResolveConnectorLogsAfterReleaseIsDropped(t *testing.T) {
	d := NewDispatcher()
	_, release := d.AwaitConnectorLogs("conn", "cmd-logs2")
	release()
	d.ResolveConnectorLogs("conn", "cmd-logs2", &connectorv1.GetConnectorLogsResult{})
}

// Only the connector a command went to may answer it, so another connector's
// reply for the same command_id must not reach the waiter.
func TestDispatcherConnectorLogsRejectsAnotherConnectorsReply(t *testing.T) {
	d := NewDispatcher()
	ch, release := d.AwaitConnectorLogs("conn", "cmd-logs3")
	defer release()

	d.ResolveConnectorLogs("impostor", "cmd-logs3", &connectorv1.GetConnectorLogsResult{Lines: []string{"nope"}})

	select {
	case got := <-ch:
		t.Fatalf("waiter accepted a reply from another connector: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
}

// A log read is a blocked request, not a mutation, so it must not be queued for
// replay after a restart.
func TestConnectorLogsCommandIsNotDurable(t *testing.T) {
	cmd := &connectorv1.Command{
		CommandId: "c",
		Payload: &connectorv1.Command_GetConnectorLogs{
			GetConnectorLogs: &connectorv1.GetConnectorLogs{},
		},
	}
	if durableCommand(cmd) {
		t.Fatal("a connector-log read must not be replayed after a restart")
	}
}

// The status stream has to recognise a log reply as a reply, or ReportStatus
// would try to patch a run with it.
func TestConnectorLogsReplyIsRoutedAsAReply(t *testing.T) {
	msg := &connectorv1.StatusUpdate{
		CommandId:           "c",
		ConnectorLogsResult: &connectorv1.GetConnectorLogsResult{},
	}
	if !isReply(msg) {
		t.Fatal("a connector-log result must be recognised as a command reply")
	}
}
