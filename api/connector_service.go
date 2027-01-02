// Enrollment is the one connector RPC that cannot be authenticated, because a
// cluster that has never enrolled has no identity to authenticate with. What it
// has instead is a one-time token: the bind spends it, so a stolen copy resolves
// to no connector at all. A connector that restarts therefore does not re-enroll;
// it keeps the key and connector id it was issued and authenticates with them.
// Unauthenticated also means anyone can call it, so it is throttled per source IP
// with the same budget the login surface uses.
package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/mod/semver"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
	"golang.org/x/time/rate"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// What one connector-channel message may weigh. connect-go buffers a message
// whole before unmarshalling it, so these bound heap and not bandwidth.
const (
	// connectorReadMaxBytes is the biggest message a connector may send up. It has
	// to clear the 20 MiB artifact cap, and the limit counts the message and
	// not the payload: 20 MiB of item_json is a 20,971,549-byte StatusUpdate, so a
	// limit of exactly 20 MiB would refuse a legal artifact by 29 bytes. The
	// extra 4 MiB is close to free: 20 MiB allocates 107 MiB and 24 MiB allocates
	// 114, because both fit the same doubled buffer, and 32 MiB needs the next one
	// and allocates 194.
	connectorReadMaxBytes = 24 << 20

	// connectorSendMaxBytes is the biggest message dagweave will send down. Only a
	// compiled Argo manifest carries bulk, its source is the stored IR, and the one
	// write path caps IR at maxBody. The compiler expands IR to manifest by just over
	// 3x from ten nodes to four thousand, so the upload path tops out near 3.2 MiB; a
	// real dispatched command measures 3,505 bytes.
	connectorSendMaxBytes = 4 << 20

	// enrollMaxBytes bounds the one connector RPC that cannot be authenticated. An
	// EnrollRequest is a token, a 32-byte public key and two short strings.
	enrollMaxBytes = 64 << 10

	// connectorCompressMinBytes is where gzip starts paying here. connect-go's
	// default of zero gzips a 13-byte heartbeat reply into 38 bytes and a 2-byte ack
	// into 26, while a manifest of several KiB compresses to a third. Nothing this
	// channel sends down lands between 50 bytes and 3 KiB, so the threshold has room.
	connectorCompressMinBytes = 1 << 10
)

// ConnectorService is the server side of the connector contract (proto package
// dagweave.connector.v1). The in-cluster connector dials dagweave outbound over
// ConnectRPC; this type hosts both halves of that contract: EnrollmentService
// (one-time bootstrap) and ConnectorService (the persistent command/status/
// heartbeat channel). D1a implements Enroll and the bearer auth; the channel RPCs
// (Commands/ReportStatus/Heartbeat) are D1b.
type ConnectorService struct {
	connectors store.ConnectorStore
	runs       store.RunStore
	dispatcher *Dispatcher
	// events fans a successful status patch out to live SSE subscribers (njv.4). It
	// may be nil (streaming off), in which case ReportStatus writes the run exactly
	// as before and publishes nothing.
	events *RunEvents
	// Notifier fires a run-failure alert (email/Slack) the first time a run reaches a
	// terminal FAILED/ERROR phase, and the retraction when a later report takes that
	// verdict back. Optional and settable after construction (main.go wires it); nil
	// disables the feature. Best-effort: a send never blocks or fails the status
	// update.
	Notifier RunFailureNotifier
	// TargetVersion pins the self-update target (CONNECTOR_TARGET_VERSION); unset follows the latest published release,
	// which only moves connectors forward. Rolling them back needs this pin.
	TargetVersion string
	// releaseTarget caches the polled release tag used when TargetVersion is unpinned.
	releaseTarget atomic.Pointer[string]
	// Audit records enrolment attempts against the owning team; nil turns recording off.
	Audit store.AuditStore
	// Namespaces takes a per-run namespace away when its run ends. Nil is every
	// install that has not asked for one, and leaves ReportStatus as it was.
	Namespaces RunNamespaceReleaser
	// Checks reports a finished run back to the commit that started it. Nil is every
	// install with no GitHub App configured, and reports nothing.
	Checks RunCheckReporter
	// enrollThrottle bounds Enroll attempts per source IP; nil disables the throttle.
	enrollThrottle *keyedLimiter
	// TrustedProxies mirrors the Server's list; OuterHandler sets it. Nil trusts nothing.
	TrustedProxies []*net.IPNet
	// keepaliveEvery is how long a Commands stream that asked for keepalives may sit idle; zero is commandKeepaliveEvery.
	keepaliveEvery time.Duration
	// localGate is bearerInterceptor's, run again while a stream stays open; nil lets everyone in.
	localGate func(context.Context, store.Connector) error
	// localGateEvery is how often an open stream is checked again; zero is localGateInterval.
	localGateEvery time.Duration
	// Health counts what each connector does from the server's side. Never nil from NewConnectorService.
	Health *ConnectorHealth
}

// commandKeepaliveEvery sits well inside the 50s HTTP idle timeout the load
// balancer in front of this service had, which ended every idle Commands stream.
const commandKeepaliveEvery = 25 * time.Second

// localGateInterval is how long an open stream may run past the point its machine would be refused a new call.
const localGateInterval = time.Minute

// localGateTimeout keeps a read that hangs from stalling the stream it is checking.
const localGateTimeout = 5 * time.Second

func (s *ConnectorService) gateEvery() time.Duration {
	if s.localGateEvery > 0 {
		return s.localGateEvery
	}
	return localGateInterval
}

// stillAllowed runs the gate again for a stream that is already open. A read
// that fails lets the stream carry on, as it lets a call in.
func (s *ConnectorService) stillAllowed(ctx context.Context, id string) error {
	if s.localGate == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, localGateTimeout)
	defer cancel()
	c, err := s.connectors.GetConnectorByID(id)
	if err != nil {
		log.Printf("local connect: reading machine %s: %v", id, err)
		return nil
	}
	if err := s.localGate(ctx, c); err != nil {
		return connect.NewError(connect.CodePermissionDenied, err)
	}
	return nil
}

// clientAddr is Server.sourceIP for a ConnectRPC call. Without it an enrolment
// behind Caddy audits the proxy and shares one throttle bucket with every cluster.
func (s *ConnectorService) clientAddr(req connect.AnyRequest) string {
	return clientIP(peerIP(req.Peer().Addr), req.Header().Get("X-Forwarded-For"),
		func(ip string) bool { return trustedProxyIn(s.TrustedProxies, ip) })
}

// enrollKey is the bucket Enroll charges. addr is the key while it names a caller.
// It stops naming one whenever the forwarded chain runs out and clientIP falls
// back to the peer, because behind a proxy that peer is the proxy: one bucket for
// every install, so any stranger's flood is every user's failed helm install. The
// enrolment token is what is left that a caller must hold and cannot mint, and
// hashing it reads nothing, so the charge still lands before the lookup.
func (s *ConnectorService) enrollKey(addr, token string) string {
	if !trustedProxyIn(s.TrustedProxies, addr) {
		return rateLimitIPKey(addr)
	}
	return "token:" + store.HashToken(token)
}

// Enroll's per-IP budget: a short burst, then ~1 every 3s, exactly as login is throttled.
const (
	enrollRatePerSec = rate.Limit(1.0 / 3.0)
	enrollBurst      = 8
	enrollLimiterMax = 8192
)

// peerIP is the connecting address without its port, the key the throttle counts.
func peerIP(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// Compile-time proof the service satisfies both generated handler interfaces.
var (
	_ connectorv1connect.ConnectorServiceHandler  = (*ConnectorService)(nil)
	_ connectorv1connect.EnrollmentServiceHandler = (*ConnectorService)(nil)
)

// NewConnectorService builds the connector-contract handler over the connector
// and run stores plus the command dispatcher. The run store and dispatcher back
// the D1b channel RPCs: Commands drains the dispatcher, ReportStatus writes runs.
func NewConnectorService(connectors store.ConnectorStore, runs store.RunStore, dispatcher *Dispatcher, events *RunEvents) *ConnectorService {
	// A store that keeps connector health makes it the same on every replica; any other counts in this process.
	health := newConnectorHealth()
	if hs, ok := connectors.(store.ConnectorHealthStore); ok {
		holder := defaultInstanceID()
		if dispatcher != nil {
			holder = dispatcher.InstanceID
		}
		health = newSharedConnectorHealth(hs, holder)
	}
	return &ConnectorService{
		connectors:     connectors,
		runs:           runs,
		dispatcher:     dispatcher,
		events:         events,
		enrollThrottle: newKeyedLimiter(enrollRatePerSec, enrollBurst, enrollLimiterMax),
		Health:         health,
	}
}

// Enroll (EnrollmentService) trades a one-time token for a connector identity: blank/unknown/spent token -> Unauthenticated, an expired token or a key already bound elsewhere -> PermissionDenied, a bind -> connector_id, a token that outlived its bind -> PermissionDenied unless the key matches.
func (s *ConnectorService) Enroll(ctx context.Context, req *connect.Request[connectorv1.EnrollRequest]) (*connect.Response[connectorv1.EnrollResponse], error) {
	msg := req.Msg
	// Charged before the token is read, so a flood costs no store work.
	if s.enrollThrottle != nil && !s.enrollThrottle.allow(s.enrollKey(s.clientAddr(req), msg.GetEnrollmentToken())) {
		return nil, connect.NewError(connect.CodeResourceExhausted, errTooManyAttempts)
	}
	if msg.GetEnrollmentToken() == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("enrollment token required"))
	}
	c, err := s.connectors.GetConnectorByTokenHash(store.HashToken(msg.GetEnrollmentToken()))
	if err != nil {
		// Unknown token (or any lookup failure) is Unauthenticated, so a caller can't
		// distinguish a bad token from a missing one.
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("invalid enrollment token"))
	}

	peer := s.clientAddr(req)

	pub := msg.GetConnectorPublicKey()
	if len(pub) != ed25519.PublicKeySize {
		s.auditEnroll(c, peer, store.AuditOutcomeFailure, map[string]string{"reason": "invalid_public_key"})
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("connector_public_key must be a 32-byte ed25519 key"))
	}

	if !c.Enrolled {
		// Single-use closes the window after the first redemption; this closes the one before it, so a token that leaked into a log or a ticket stops being a way in.
		if c.EnrollmentTokenExpired(time.Now()) {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("enrollment token has expired; issue a new one"))
		}
		// Binding the same key twice would hand two connector rows one credential; the reachable route is a reinstall that kept its keypair Secret and arrived with a rotated token.
		if bound, lookupErr := s.connectors.GetConnectorByPublicKey(pub); lookupErr == nil && bound.ID != c.ID {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("connector_public_key is already bound to another connector"))
		}
		if err := s.connectors.BindEnrollment(c.ID, pub, msg.GetClusterId(), msg.GetConnectorVersion()); err != nil {
			// No bindable row means a racing enroll spent the token first.
			if errors.Is(err, store.ErrNotFound) {
				s.auditEnroll(c, peer, store.AuditOutcomeDenied, map[string]string{"reason": "enrollment_token_spent"})
				return nil, connect.NewError(connect.CodePermissionDenied, errors.New("enrollment token has already been used"))
			}
			s.auditEnroll(c, peer, store.AuditOutcomeFailure, map[string]string{"reason": "bind_failed", "error": err.Error()})
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		s.auditEnroll(c, peer, store.AuditOutcomeSuccess, map[string]string{
			"clusterId": msg.GetClusterId(), "connectorVersion": msg.GetConnectorVersion(),
		})
		return connect.NewResponse(&connectorv1.EnrollResponse{
			ConnectorId: c.ID,
			Accepted:    true,
			Message:     "enrolled",
		}), nil
	}

	// Belt and braces: reachable only if a token outlived its bind, and first key still wins.
	if !bytes.Equal(c.PublicKey, pub) {
		s.auditEnroll(c, peer, store.AuditOutcomeDenied, map[string]string{"reason": "public_key_mismatch"})
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("public key does not match the enrolled connector"))
	}
	s.auditEnroll(c, peer, store.AuditOutcomeSuccess, map[string]string{"reason": "already_enrolled"})
	return connect.NewResponse(&connectorv1.EnrollResponse{
		ConnectorId: c.ID,
		Accepted:    true,
		Message:     "already enrolled",
	}), nil
}

// auditEnroll records an enrolment attempt in the owning team's trail; the actor is a cluster, so there is no user to name.
func (s *ConnectorService) auditEnroll(c store.Connector, peer, outcome string, details map[string]string) {
	if s.Audit == nil {
		return
	}
	e := store.AuditEvent{
		OwnerID:    c.OwnerID,
		ActorIP:    peer,
		Action:     auditActionConnectorEnroll,
		ObjectType: "connector",
		ObjectID:   c.ID,
		Outcome:    outcome,
	}
	if b, err := json.Marshal(details); err == nil {
		e.Details = b
	}
	if _, err := s.Audit.AppendAudit(e); err != nil {
		log.Printf("audit: record %s %s: %v", auditActionConnectorEnroll, outcome, err)
	}
}

// Commands (ConnectorService) is the outbound work server-stream. The connector
// opens it and holds it open; dagweave streams Command messages down as runs are
// dispatched. It subscribes to the dispatcher under the connector's authenticated
// id, drains any commands buffered before it connected, then blocks delivering
// newly-enqueued commands until the connector's context is cancelled or a newer
// stream supersedes this one.
//
// A stream that promises receipts keeps each command leased until one arrives on
// ReportStatus, because a Send that returned nil only says the kernel took the
// bytes. One that promises nothing deletes each command on send.
func (s *ConnectorService) Commands(ctx context.Context, req *connect.Request[connectorv1.CommandStreamRequest], stream *connect.ServerStream[connectorv1.Command]) error {
	id, _ := ConnectorIDFromContext(ctx)
	end := s.Health.streamOpened(id)
	err := s.commandStream(ctx, req, stream)
	end(ctx, err)
	return err
}

func (s *ConnectorService) commandStream(ctx context.Context, req *connect.Request[connectorv1.CommandStreamRequest], stream *connect.ServerStream[connectorv1.Command]) error {
	id, ok := ConnectorIDFromContext(ctx)
	if !ok || id == "" {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("no connector identity"))
	}
	acks := req.Msg.GetAcksCommands()

	sub := s.dispatcher.Subscribe(id)
	defer s.dispatcher.Unsubscribe(id, sub)
	s.dispatcher.MarkServesArtifactBytes(id, sub, req.Msg.GetServesArtifactBytes())
	s.dispatcher.MarkRenewsArtifactLinks(id, sub, req.Msg.GetRenewsArtifactLinks())
	s.dispatcher.MarkControlsRuns(id, sub, req.Msg.GetControlsRuns())

	// Sent, no receipt yet; handed back on exit so the next stream re-claims them.
	var awaiting []*connectorv1.Command
	defer func() { s.dispatcher.Release(awaiting) }()

	// Only a stream that asked: an older connector reports an unknown command as a dispatch error.
	var idle <-chan time.Time
	every := s.keepaliveEvery
	if every <= 0 {
		every = commandKeepaliveEvery
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	if req.Msg.GetWantsKeepalive() {
		idle = tick.C
	}
	// Runs whether or not the stream asked for keepalives.
	gate := time.NewTicker(s.gateEvery())
	defer gate.Stop()
	gateDue := false // the interceptor has just checked this machine

	for {
		// Drain first so commands buffered before this stream connected are
		// delivered ahead of blocking on the wakeup signal.
		cmds := s.dispatcher.drain(id)
		// Only with work to send or on the gate's tick: the dispatcher's sweep wakes every stream several times a second.
		if len(cmds) > 0 || gateDue {
			if err := s.stillAllowed(ctx, id); err != nil {
				s.dispatcher.Release(cmds)
				return err
			}
			gateDue = false
		}
		// A new batch means the last one was receipted or lapsed, so it is not ours.
		if len(cmds) > 0 {
			awaiting = awaiting[:0]
			tick.Reset(every)
		}
		for i, cmd := range cmds {
			if err := stream.Send(cmd); err != nil {
				// Hand back what this stream never sent so the next one gets it at once.
				s.dispatcher.Release(cmds[i:])
				return err
			}
			if acks {
				awaiting = append(awaiting, cmd)
				continue
			}
			// A crash before this redelivers the command instead of losing it.
			s.dispatcher.Delivered(cmd.GetCommandId())
		}
		select {
		case <-ctx.Done():
			return nil
		case <-sub.done: // a newer stream for this connector superseded us
			return nil
		case <-sub.notify: // work may be available; loop back and drain
		case <-gate.C: // loop back to check the machine again
			gateDue = true
		case <-idle:
			if err := stream.Send(&connectorv1.Command{Payload: &connectorv1.Command_Keepalive{Keepalive: &connectorv1.Keepalive{}}}); err != nil {
				return err
			}
		}
	}
}

// ReportStatus (ConnectorService) is the inbound status client-stream. For each
// StatusUpdate the connector sends, dagweave maps it onto a run-status patch and
// applies it to the matching run (keyed by command_id, or by argo_uid once bound).
// It replies with a single ack carrying the number of updates accepted.
func (s *ConnectorService) ReportStatus(ctx context.Context, stream *connect.ClientStream[connectorv1.StatusUpdate]) (*connect.Response[connectorv1.ReportStatusAck], error) {
	id, ok := ConnectorIDFromContext(ctx)
	if !ok || id == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no connector identity"))
	}
	s.Health.call(id, true)
	// Resolve the authenticated connector's owner so every status write is scoped
	// to the reporting connector's team and to its own connector_id. The
	// connector was just authenticated by the bearer interceptor, so it must exist.
	c, err := s.connectors.GetConnectorByID(id)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	var accepted uint32
	// The interceptor has just checked this machine.
	checked := time.Now()
	for stream.Receive() {
		if time.Since(checked) >= s.gateEvery() {
			if err := s.stillAllowed(ctx, id); err != nil {
				return nil, err
			}
			checked = time.Now()
		}
		msg := stream.Msg()
		// Keeps an idle stream alive and nothing else. Not counted, since the connector does not count it as sent.
		if msg.GetKeepalive() != nil {
			continue
		}
		// Ahead of RouteReply, which would park a receipt in the slot the command's real answer needs.
		if msg.GetCommandReceipt() != nil {
			s.dispatcher.Acked(id, msg.GetCommandId())
			accepted++
			continue
		}
		// A reply answers a blocked request on some replica, so it never patches a run.
		if s.dispatcher.RouteReply(id, msg) {
			accepted++
			continue
		}
		u := statusUpdateToPatch(msg)
		u.OwnerID = c.OwnerID
		u.ConnectorID = id
		// The watcher is cluster-wide, so a report with no command id is the user's own traffic; adopt it and do not drop it.
		u.Adopt = true
		claimOwnRun(s.runs, &u)
		run, err := s.runs.UpdateRunStatus(u)
		// A connector files a workflow's reports under the id of the stop applied to it; that apply's own PENDING echo stays out.
		if errors.Is(err, store.ErrNotFound) && u.CommandID != "" && u.ArgoUID != "" && u.Phase != "PENDING" {
			u.CommandID, u.Adopt = "", false
			run, err = s.runs.UpdateRunStatus(u)
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		if err == nil {
			run = linkParentRun(s.runs, run, u)
		}
		// A successful patch fans the updated run out to any live SSE subscribers
		// (single-run and per-workflow). ErrNotFound only reaches here for an
		// update that correlates to nothing at all: an unknown command id, or an
		// apply/list reply with no workflow behind it. Still accepted, still silent.
		if err == nil && s.events != nil {
			s.events.PublishRun(s.runs, run)
		}
		// Fire a run-failure alert exactly once, on the first transition into a
		// terminal failure (store.Run.JustFailed). Best-effort: the notifier swallows
		// its own send errors, so this never affects the accepted count or the stream.
		if err == nil && run.JustFailed && s.Notifier != nil {
			s.Notifier.NotifyRunFailed(ctx, run)
		}
		// Nothing else in dagweave goes back to whoever the failure alert reached.
		if err == nil && run.JustUnfailed && s.Notifier != nil {
			s.Notifier.NotifyRunCorrected(ctx, run)
		}
		if err == nil && len(run.JustAwaiting) > 0 && s.Notifier != nil {
			s.Notifier.NotifyRunAwaiting(ctx, run)
		}
		// However the run ended: an ownerReference cannot parent a namespace, so nothing else will.
		// A run ends once, so this stays on JustTerminal alone: an overturn is not a second ending.
		if err == nil && run.JustTerminal && s.Namespaces != nil {
			s.Namespaces.ReleaseRunNamespace(run.OwnerID, run.ID)
		}
		// The commit is owed the answer when the run ends, and owed it again when the answer changes.
		if err == nil && (run.JustTerminal || run.JustOverturned) && s.Checks != nil {
			s.Checks.ReportRunCheck(ctx, run)
		}
		accepted++
	}
	if err := stream.Err(); err != nil {
		// Nothing was unmarshalled, so this is all anybody will ever know about the answer that just went into io.Discard. Whoever is blocked on it reads it back through explainSilence when their wait runs out.
		if connect.CodeOf(err) == connect.CodeResourceExhausted {
			s.dispatcher.NoteOversizedReport(id)
		}
		// An over-limit read is resource_exhausted, and relabelling it internal tells the connector to retry a message that will never fit.
		if connect.CodeOf(err) != connect.CodeUnknown {
			return nil, err
		}
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&connectorv1.ReportStatusAck{Accepted: accepted}), nil
}

// Heartbeat (ConnectorService) is the periodic liveness + topology ping. It marks
// the authenticated connector online, or disconnected on a beat that says it is
// stopping, refreshing its version and served-instance topology, and replies
// with the current server time plus, when a target version is
// known and this connector should move to it, a self-update directive (see
// selfUpdateDirective).
func (s *ConnectorService) Heartbeat(ctx context.Context, req *connect.Request[connectorv1.HeartbeatRequest]) (*connect.Response[connectorv1.HeartbeatResponse], error) {
	id, ok := ConnectorIDFromContext(ctx)
	if !ok || id == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no connector identity"))
	}
	s.Health.call(id, false)

	served := make([]store.ServedInstance, 0, len(req.Msg.GetServedInstances()))
	for _, si := range req.Msg.GetServedInstances() {
		inst := store.ServedInstance{
			ArgoInstanceID: si.GetArgoInstanceId(),
			Namespace:      si.GetNamespace(),
			Healthy:        si.GetHealthy(),
			// Empty is unknown, and a per-run namespace is refused on unknown.
			ArgoInstallScope:         si.GetArgoInstallScope(),
			TraceURLTemplate:         traceTemplateURL(si.GetTraceUrlTemplate()),
			WorkflowTraceURLTemplate: traceTemplateURL(si.GetWorkflowTraceUrlTemplate()),
			TracingState:             tracingStateName(si.GetTracingState()),
			TraceBackendURL:          si.GetTraceBackendUrl(),
			TraceBackend:             traceBackendName(si.GetTraceBackend()),
			TraceBackendDatasource:   si.GetTraceBackendDatasource(),

			// Empty is no verdict, never an old cluster.
			ArgoVersion:       si.GetArgoVersion(),
			KubernetesVersion: si.GetKubernetesVersion(),
			ArgoVersionSource: si.GetArgoVersionSource(),
			Features:          featureStates(si),

			// Empty is nobody looked, never the resource.k8s.io group being off.
			DRAAPIState:   draAPIStateName(si.GetDraApiState()),
			DRAAPIVersion: si.GetDraApiVersion(),
		}
		// A hand-written template wins; the named backend fills the rest.
		node, run := traceQueryTemplates(inst)
		if inst.TraceURLTemplate == "" {
			inst.TraceURLTemplate = node
		}
		if inst.WorkflowTraceURLTemplate == "" {
			inst.WorkflowTraceURLTemplate = run
		}
		served = append(served, inst)
	}
	s.keepArgoVersion(id, served)
	status := store.ConnectorStatusOnline
	// It said it was going, so the silence after this beat is not an outage to mail anyone about.
	if req.Msg.GetDisconnecting() {
		status = store.ConnectorStatusDisconnected
	}
	if err := s.connectors.TouchHeartbeatInSession(id, req.Msg.GetSessionId(), req.Msg.GetConnectorVersion(), served, runIdentityMenu(req.Msg), status); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	resp := &connectorv1.HeartbeatResponse{ServerTime: timestamppb.Now()}
	if d := s.selfUpdateDirective(id, req.Msg.GetConnectorVersion()); d != nil {
		resp.Directives = d
	}
	return connect.NewResponse(resp), nil
}

// keepArgoVersion refills the Argo version on any instance this beat said nothing
// about, from what that instance last reported. The number comes off a live scrape
// of the controller's metrics port, so a beat that could not reach it, with no
// argoexec pod left to read either, carries no verdict. Such a beat has not learned
// that the version changed, and writing its silence through would tell a user
// running 4.1 that their cluster reported no Argo version. Any verdict replaces
// what is on record; only silence is refused.
// Instances match on the id and namespace placement matches a run target on.
func (s *ConnectorService) keepArgoVersion(id string, served []store.ServedInstance) {
	silent := false
	for _, si := range served {
		if si.ArgoVersion == "" && si.ArgoVersionSource == "" {
			silent = true
			break
		}
	}
	// A beat with a verdict for every instance costs no read.
	if !silent {
		return
	}
	prev, err := s.connectors.GetConnectorByID(id)
	if err != nil {
		return
	}
	for i := range served {
		if served[i].ArgoVersion != "" || served[i].ArgoVersionSource != "" {
			continue
		}
		for _, was := range prev.ServedInstances {
			if was.ArgoInstanceID != served[i].ArgoInstanceID || was.Namespace != served[i].Namespace {
				continue
			}
			served[i].ArgoVersion = was.ArgoVersion
			served[i].ArgoVersionSource = was.ArgoVersionSource
			break
		}
	}
}

// tracingStateName flattens the heartbeat's tracing verdict to the string the
// store keeps. Anything the connector reports that this build does not know
// becomes no verdict, because guessing "off" would tell a user whose
// tracing works that it does not.
func tracingStateName(s connectorv1.TracingState) string {
	switch s {
	case connectorv1.TracingState_TRACING_STATE_ENABLED:
		return store.TracingEnabled
	case connectorv1.TracingState_TRACING_STATE_DISABLED:
		return store.TracingDisabled
	default:
		return ""
	}
}

// draAPIStateName flattens the heartbeat's resource.k8s.io verdict to the string
// the store keeps. A value this build does not recognise becomes no verdict,
// because reading it as absent would refuse a cluster whose claims work today.
func draAPIStateName(s connectorv1.DraApiState) string {
	switch s {
	case connectorv1.DraApiState_DRA_API_STATE_SERVED:
		return store.DRAServed
	case connectorv1.DraApiState_DRA_API_STATE_ABSENT:
		return store.DRAAbsent
	default:
		return ""
	}
}

// traceBackendName flattens the heartbeat's named trace UI to the string the
// store keeps. A value this build does not recognise becomes none, because the
// query shape is per-UI and guessing at one would only produce dead links.
func traceBackendName(b connectorv1.TraceBackend) string {
	switch b {
	case connectorv1.TraceBackend_TRACE_BACKEND_JAEGER:
		return store.TraceBackendJaeger
	case connectorv1.TraceBackend_TRACE_BACKEND_TEMPO:
		return store.TraceBackendTempo
	default:
		return ""
	}
}

// featureStates copies an instance's toggles off the heartbeat. A connector too
// old to report any leaves this nil, and nil has to survive all the way to the
// browser: the UI treats a feature it heard nothing about as unreported, and
// inventing "off" here would warn about every older cluster.
func featureStates(si *connectorv1.ServedInstance) []store.FeatureState {
	reported := si.GetFeatures()
	if len(reported) == 0 {
		return nil
	}
	out := make([]store.FeatureState, 0, len(reported))
	for _, f := range reported {
		out = append(out, store.FeatureState{Name: f.GetName(), Enabled: f.GetEnabled()})
	}
	return out
}

// runIdentityMenu copies the operator's permission menu off the heartbeat. It is
// the ceiling on what the builder can ever offer, and an empty one (the default
// install) leaves the builder with nothing to pick.
func runIdentityMenu(msg *connectorv1.HeartbeatRequest) []store.RunIdentityTemplate {
	out := make([]store.RunIdentityTemplate, 0, len(msg.GetRunIdentityTemplates()))
	for _, t := range msg.GetRunIdentityTemplates() {
		tpl := store.RunIdentityTemplate{ID: t.GetId(), Label: t.GetLabel()}
		for _, p := range t.GetParams() {
			tpl.Params = append(tpl.Params, store.RunIdentityTemplateParam{
				Name: p.GetName(), Label: p.GetLabel(), Required: p.GetRequired(),
			})
		}
		out = append(out, tpl)
	}
	return out
}

// selfUpdateDirective returns a self-update instruction telling the connector to
// move to the target version, or nil when no update is due. It fires only for an
// enrolled connector whose reported version differs from the target. With the
// operator's TargetVersion pin any difference counts, so a pin rolls connectors
// back. Without it the latest release is sent only when it is newer than the
// reported version, as a release page can lag the build a connector already runs:
// rolling back needs a pin. Once the connector reports the target the directive
// stops (idempotent, no thrash). A mid-rollout heartbeat that still reports the
// old version re-sends the same tag, which the connector applies as a no-op.
func (s *ConnectorService) selfUpdateDirective(id, reported string) *connectorv1.Directives {
	target := s.targetVersion()
	if target == "" || reported == target || (s.TargetVersion == "" && notOlder(reported, target)) {
		return nil
	}
	c, err := s.connectors.GetConnectorByID(id)
	if err != nil || !c.Enrolled {
		return nil
	}
	return &connectorv1.Directives{RequestedUpdateVersion: target}
}

// gitDescribeSuffix is what `git describe --dirty` adds to a tag for a build made after it.
var gitDescribeSuffix = regexp.MustCompile(`(-[0-9]+-g[0-9a-f]+(-dirty)?|-dirty)$`)

// notOlder reports whether a connector on reported is at or past the release target. A
// version semver can't read on either side is never "not older", so the target is still sent.
func notOlder(reported, target string) bool {
	// Plain semver would read the describe suffix as a prerelease of the tag.
	built := gitDescribeSuffix.ReplaceAllString(reported, "")
	// An unreadable built already sorts below any valid target.
	return semver.IsValid(target) && semver.Compare(built, target) >= 0
}

// The two ways an Argo controller refuses a Workflow that references a template,
// verbatim from argo-workflows v4.1.0: workflow/util/merge.go
// ValidateUserOverrides when templateReferencing is Strict or Secure and the spec
// sets a field outside the allow-list, and workflow/validate/validate.go
// WorkflowTemplateRefFields when the spec carries templates of its own, which
// holds in every configuration.
const (
	argoStrictOverrideRefusal = "are not permitted when using workflowTemplateRef with templateReferencing restriction"
	argoRefTemplatesRefusal   = "Templates is invalid field in spec if workflow referred WorkflowTemplate reference"
)

// explainArgoRefusal adds dagweave's side of the story to a refusal that would
// otherwise arrive as a bare Kubernetes field list with no route back to what we
// emitted. Every other message is returned as it came.
func explainArgoRefusal(msg string) string {
	switch {
	case strings.Contains(msg, argoStrictOverrideRefusal):
		return msg + ". Your Argo controller uses templateReferencing Strict or Secure, so a workflow that references a template can only set a few spec fields. Dagweave sets podMetadata on every run for log correlation, and serviceAccountName when a run identity is approved. Move the other fields onto the referenced WorkflowTemplate, or add them to the controller's WORKFLOW_USER_OVERRIDE_ALLOWLIST."
	case strings.Contains(msg, argoRefTemplatesRefusal):
		return msg + ". A workflow that references a WorkflowTemplate can't have templates of its own. Remove this workflow's templates, or remove the reference."
	}
	return msg
}

// The apiserver's words for "this ServiceAccount may not touch cluster-scoped
// Argo templates", which is what an unset features.clusterWorkflowTemplates looks
// like from here.
const (
	clusterWFTResource    = "clusterworkflowtemplates"
	kubernetesRBACRefusal = "is forbidden"
)

// explainApplyRefusal is explainArgoRefusal for the other direction: the errors on
// an apply ack, which come from the connector's own RBAC and not from Argo
// admission. The two vocabularies are kept apart because a refusal only means
// anything against the operation that provoked it.
func explainApplyRefusal(msg string) string {
	if strings.Contains(msg, clusterWFTResource) && strings.Contains(msg, kubernetesRBACRefusal) {
		return msg + ". By default the connector can't manage ClusterWorkflowTemplates. Set features.clusterWorkflowTemplates=true and features.submit=true in the connector's Helm values, then upgrade the release."
	}
	return msg
}

// statusUpdateToPatch maps a wire StatusUpdate onto a store.RunStatusUpdate. The
// run is matched by command_id; the first report also binds the argo identity
// (uid/name/namespace/instance) from the workflow_ref, and the uid doubles as the
// match key for later reports the connector keys on argo_uid. Empty scalar fields
// and empty node/artifact/log lists are left nil so the store's patch semantics
// leave the stored value unchanged.
func statusUpdateToPatch(msg *connectorv1.StatusUpdate) store.RunStatusUpdate {
	u := store.RunStatusUpdate{
		CommandID: msg.GetCommandId(),
		Phase:     phaseString(msg.GetPhase()),
		Message:   explainArgoRefusal(msg.GetMessage()),
		Progress:  msg.GetProgress(),
	}
	if ref := msg.GetWorkflowRef(); ref != nil {
		u.ArgoUID = ref.GetUid()
		u.SetArgoUID = ref.GetUid()
		u.SetArgoName = ref.GetName()
		u.SetArgoNamespace = ref.GetNamespace()
		u.SetArgoInstance = ref.GetArgoInstanceId()
	}
	u.TraceID = traceID(msg.GetTraceId())
	u.ParentArgoUID = msg.GetParentWorkflowUid()
	if nodes := msg.GetNodes(); len(nodes) > 0 {
		out := make([]runNode, 0, len(nodes))
		for _, n := range nodes {
			rn := runNode{
				ID:      n.GetId(),
				Name:    n.GetName(),
				Phase:   settledNodePhase(phaseString(n.GetPhase()), u.Phase),
				Message: n.GetMessage(),
			}
			if ts := n.GetStartedAt(); ts != nil {
				t := ts.AsTime()
				rn.StartedAt = &t
			}
			if ts := n.GetFinishedAt(); ts != nil {
				t := ts.AsTime()
				rn.FinishedAt = &t
			}
			if ts := n.GetContainerStartedAt(); ts != nil {
				t := ts.AsTime()
				rn.ContainerStartedAt = &t
			}
			if ts := n.GetPodCreatedAt(); ts != nil {
				t := ts.AsTime()
				rn.PodCreatedAt = &t
			}
			if ts := n.GetPodScheduledAt(); ts != nil {
				t := ts.AsTime()
				rn.PodScheduledAt = &t
			}
			if n.HasPod != nil {
				has := n.GetHasPod()
				rn.HasPod = &has
			}
			if res := n.GetResources(); res != nil {
				nr := &runNodeResources{
					Requests: qty(res.GetRequests()),
					Limits:   qty(res.GetLimits()),
					Usage:    qty(res.GetUsage()),
					Peak:     qty(res.GetPeak()),
				}
				if ts := res.GetUsageObservedAt(); ts != nil {
					t := ts.AsTime()
					nr.UsageObservedAt = &t
				}
				rn.Resources = nr
			}
			rn.Wait = nodeWaitToJSON(n.GetWait())
			rn.Segments = nodeSegmentsToJSON(n.GetSegments())
			// GetExitCode answers 0 for a connector that never sent the field, and 0 is a code.
			if n.ExitCode != nil {
				code := n.GetExitCode()
				rn.ExitCode = &code
			}
			rn.Children = n.GetChildren()
			rn.ParentID = n.GetParentId()
			rn.Type = n.GetNodeType()
			rn.SuspendDuration = n.GetSuspendDuration()
			rn.TemplateName = n.GetTemplateName()
			if ref := n.GetTemplateRef(); ref != nil {
				rn.TemplateRef = &runNodeTemplateRef{Name: ref.GetName(), Template: ref.GetTemplate(), ClusterScope: ref.GetClusterScope()}
			}
			out = append(out, rn)
		}
		if raw, err := json.Marshal(out); err == nil {
			u.Nodes = raw
		}
	}
	if arts := msg.GetArtifacts(); len(arts) > 0 {
		out := make([]runArtifact, 0, len(arts))
		for _, a := range arts {
			ra := runArtifact{
				Name:        a.GetName(),
				Bucket:      a.GetS3Bucket(),
				Key:         a.GetS3Key(),
				URL:         a.GetPresignedUrl(),
				ContentType: a.GetContentType(),
			}
			// GetSizeBytes answers 0 for a connector that never sent the field, and 0 is a size an object can have.
			if a.SizeBytes != nil {
				size := a.GetSizeBytes()
				ra.SizeBytes = &size
			}
			out = append(out, ra)
		}
		if raw, err := json.Marshal(out); err == nil {
			u.Artifacts = raw
		}
	}
	if logs := msg.GetLogs(); len(logs) > 0 {
		out := make([]runLog, 0, len(logs))
		for _, l := range logs {
			out = append(out, runLog{NodeID: l.GetNodeId(), Location: l.GetLocation()})
		}
		if raw, err := json.Marshal(out); err == nil {
			u.Logs = raw
		}
	}
	if ts := msg.GetStartedAt(); ts != nil {
		t := ts.AsTime()
		u.StartedAt = &t
	}
	if ts := msg.GetFinishedAt(); ts != nil {
		t := ts.AsTime()
		u.FinishedAt = &t
	}
	u.Outputs = outputsFromStatus(msg)
	return u
}

// nodeSegmentsToJSON maps the wire durations onto the stored shape. A segment
// the connector did not measure stays absent, and a message carrying no segment
// at all drops entirely: an empty object would read as "measured, all zero".
func nodeSegmentsToJSON(s *connectorv1.NodeSegments) *runNodeSegments {
	if s == nil {
		return nil
	}
	out := &runNodeSegments{
		PodCreationMs:  millis(s.GetPodCreation()),
		ArtifactLoadMs: millis(s.GetArtifactLoad()),
		ArtifactSaveMs: millis(s.GetArtifactSave()),
		LogSaveMs:      millis(s.GetLogSave()),
	}
	if out.PodCreationMs == nil && out.ArtifactLoadMs == nil &&
		out.ArtifactSaveMs == nil && out.LogSaveMs == nil {
		return nil
	}
	return out
}

// millis rounds a wire duration to whole milliseconds, keeping unset unset. A
// sub-millisecond segment rounds to 0 and does not vanish, because it was
// measured and a zero here means measured-and-tiny.
func millis(d *durationpb.Duration) *int64 {
	if d == nil {
		return nil
	}
	ms := d.AsDuration().Milliseconds()
	return &ms
}

// qty maps a wire ResourceQuantities onto the stored runResourceQty, returning
// nil when the message is absent or carries neither cpu nor memory so the stored
// node stays sparse.
func qty(q *connectorv1.ResourceQuantities) *runResourceQty {
	if q == nil {
		return nil
	}
	cpu, mem := q.GetCpu(), q.GetMemory()
	if cpu == "" && mem == "" {
		return nil
	}
	return &runResourceQty{CPU: cpu, Memory: mem}
}

// nodeWaitToJSON maps the wire reason a node is pending onto the stored shape.
// A kind this build does not know drops the wait entirely, because showing a
// reason we cannot name is worse than showing none.
func nodeWaitToJSON(w *connectorv1.NodeWait) *runNodeWait {
	if w == nil {
		return nil
	}
	kind := ""
	switch w.GetKind() {
	case connectorv1.NodeWaitKind_NODE_WAIT_KIND_MUTEX:
		kind = "mutex"
	case connectorv1.NodeWaitKind_NODE_WAIT_KIND_SEMAPHORE:
		kind = "semaphore"
	case connectorv1.NodeWaitKind_NODE_WAIT_KIND_UNSCHEDULABLE:
		// Shared, because the store counts these and a second spelling reads as none.
		kind = store.NodeWaitUnschedulable
	default:
		return nil
	}
	return &runNodeWait{Kind: kind, Lock: w.GetLock(), Holder: w.GetHolder()}
}

// settledNodePhase is a node's phase once the run's is known. Argo can leave a
// node, a Suspend above all, RUNNING or PENDING when a run is terminated, and a
// failed run has nothing live left in it, so such a node reads FAILED.
func settledNodePhase(node, run string) string {
	if (run == "FAILED" || run == "ERROR") && (node == "RUNNING" || node == "PENDING") {
		return "FAILED"
	}
	return node
}

// phaseString maps the wire WorkflowPhase enum onto the short status string the
// run store and REST surface use. An unspecified phase maps to "".
func phaseString(p connectorv1.WorkflowPhase) string {
	switch p {
	case connectorv1.WorkflowPhase_WORKFLOW_PHASE_PENDING:
		return "PENDING"
	case connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING:
		return "RUNNING"
	case connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED:
		return "SUCCEEDED"
	case connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED:
		return "FAILED"
	case connectorv1.WorkflowPhase_WORKFLOW_PHASE_ERROR:
		return "ERROR"
	default:
		return ""
	}
}

// OuterHandler wraps the JSON /api app handler with the connector's ConnectRPC
// endpoints and enables plaintext HTTP/2.
//
// Routing: the two Connect service path-prefixes are served by the Connect
// handlers; everything else falls through to the existing cors/csrf-wrapped app
// handler from Handler(). The Connect handlers are mounted outside the csrf
// middleware: connector RPC authenticates with a bearer token and not the browser
// CSRF header, so passing it through csrf would wrongly reject it.
//
// h2c: connect-go gates only bidi streams on HTTP/2 and this service has none,
// so the Commands server-stream survives an HTTP/1.1 hop such as the nginx
// proxy. Wrapping the outer mux in h2c lets the connector negotiate HTTP/2 over
// plaintext anyway (no TLS termination in-process).
func (s *Server) OuterHandler(cs *ConnectorService) http.Handler {
	var h http.Handler = securityHeaders(s.outerMux(cs))

	// The one route outside securityHeaders, because its frame-ancestors 'none' would refuse the iframe the artifact is shown in.
	if s.artifactRouteMountable() {
		artifactMux := http.NewServeMux()
		artifactMux.HandleFunc("GET "+artifactCapabilityPath+"{token}", s.serveArtifact)
		artifactMux.Handle("/", h)
		h = artifactMux
	}

	return h2c.NewHandler(s.accessLog(s.countRequests(h)), &http2.Server{})
}

// outerMux is every route mounted ahead of the browser surface. It is separate
// from the wrappers above so a test can read back what was registered and drive
// each one holding nothing.
func (s *Server) outerMux(cs *ConnectorService) *http.ServeMux {
	// The only mount point, so the two surfaces cannot end up trusting different things.
	cs.TrustedProxies = s.TrustedProxies
	mux := http.NewServeMux()

	// The persistent channel (Commands/ReportStatus/Heartbeat) is bearer-auth'd:
	// every call must carry a valid EdDSA assertion signed by the connector's
	// enrolled key. EnrollmentService is left open because it bootstraps a
	// connector that has no assertion yet.
	//
	// Left at their defaults both handlers read and send without limit, and gzip every reply however small.
	bearer := newBearerInterceptor(cs.connectors)
	if s.Connectors != nil {
		bearer.localGate = s.localConnectGrace
		cs.localGate = s.localConnectGrace
	}
	connectorPath, connectorHandler := connectorv1connect.NewConnectorServiceHandler(cs,
		connect.WithInterceptors(bearer),
		connect.WithReadMaxBytes(connectorReadMaxBytes),
		connect.WithSendMaxBytes(connectorSendMaxBytes),
		connect.WithCompressMinBytes(connectorCompressMinBytes))
	enrollPath, enrollHandler := connectorv1connect.NewEnrollmentServiceHandler(cs,
		connect.WithReadMaxBytes(enrollMaxBytes),
		connect.WithSendMaxBytes(enrollMaxBytes),
		connect.WithCompressMinBytes(connectorCompressMinBytes))
	mux.Handle(connectorPath, connectorHandler)
	mux.Handle(enrollPath, enrollHandler)

	// The webhook receiver is mounted here, alongside the ConnectRPC endpoints and
	// before the "/" fallback, so it bypasses the browser CSRF + session gates in
	// Handler(): it authenticates with a per-trigger secret, not a session. It needs
	// the trigger store plus the run store + dispatcher to fire.
	if s.Triggers != nil && s.Runs != nil && s.Dispatcher != nil {
		mux.HandleFunc("POST /api/triggers/{id}/webhook", s.webhookHandler())
		// The SNS receiver is mounted the same way (unauthenticated, before "/"): it
		// authenticates each delivery with the AWS SNS message signature, not a
		// session. It reuses the same trigger + run + dispatcher wiring as the webhook.
		mux.HandleFunc("POST /api/triggers/{id}/sns", s.snsHandler())
	}

	// The GitHub App webhook receiver is mounted the same way (unauthenticated,
	// before the "/" fallback). It authenticates every delivery with the shared
	// App webhook secret, so it only mounts when GITHUB_WEBHOOK_SECRET is set;
	// otherwise there is nothing to verify against, so the path answers 501.
	if s.Triggers != nil && s.Runs != nil && s.Dispatcher != nil && s.GitHubWebhookSecret != "" {
		mux.HandleFunc("POST /api/webhooks/github", s.githubWebhookHandler())
	} else {
		mux.HandleFunc("POST /api/webhooks/github", webhookNotConfigured)
	}

	// Mounted here, not in Handler(): the pusher holds a signed assertion, not a session.
	if s.LogIngest != nil {
		if s.Connectors != nil {
			s.LogIngest.localGate = s.localConnectGrace
		}
		mux.Handle("POST /api/logs/push", s.LogIngest)
	}

	// dagweave login's CLI half, which holds only the device code it was handed. Nothing to sign into with auth off.
	if s.Auth != nil {
		mux.HandleFunc("POST /api/device/code", s.startDeviceLogin)
		mux.HandleFunc("POST /api/device/token", s.pollDeviceLogin)
	}

	// Unconditional, unlike every route above: a probe that can vanish reads as the outage it catches.
	mux.HandleFunc("GET "+healthzPath, healthz)

	// Everything else (the whole /api surface) keeps its cors/csrf behaviour.
	mux.Handle("/", s.Handler())

	return mux
}

// webhookNotConfigured holds a receiver's path when there is no secret to check
// deliveries against. Unmounted, the path fell through to csrf, so every delivery
// came back as a CSRF refusal.
func webhookNotConfigured(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotImplemented, errors.New("this install is not configured to receive this webhook"))
}
