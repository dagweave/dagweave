package api

import (
	"log"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// Dispatcher fans commands out to the Commands stream serving each connector; see dispatcher_cluster.go.
type Dispatcher struct {
	// Durable queue and cross-replica hand-off; nil keeps the buffer memory-only.
	Store store.CommandStore
	// InstanceID names this replica in the lease it takes on a command.
	InstanceID string
	// LeaseTTL is how long this replica's claim holds a command off other replicas.
	LeaseTTL time.Duration
	// PollInterval paces the sweep for work and replies produced by other replicas.
	PollInterval time.Duration

	mu             sync.Mutex
	subs           map[string]*subscriber                                   // connectorID -> active stream, if connected
	buffer         map[string][]*connectorv1.Command                        // connectorID -> commands awaiting delivery
	pending        map[string]chan *connectorv1.ListResourcesResult         // command_id -> reply waiter (ListResources reads)
	pendingApply   map[string]chan *connectorv1.ApplyResourceResult         // command_id -> ack waiter (apply/delete mutations)
	pendingIdent   map[string]chan *connectorv1.RunIdentityResult           // command_id -> ack waiter (run identity)
	pendingNS      map[string]chan *connectorv1.NamespaceResult             // command_id -> ack waiter (ephemeral namespaces)
	pendingItems   map[string]chan *connectorv1.ListSourceItemsResult       // command_id -> reply waiter (ListSourceItems reads)
	pendingItem    map[string]chan *connectorv1.GetSourceItemResult         // command_id -> reply waiter (GetSourceItem reads)
	pendingLogs    map[string]chan *connectorv1.GetConnectorLogsResult      // command_id -> reply waiter (GetConnectorLogs reads)
	pendingUp      map[string]chan *connectorv1.UploadRunArtifactResult     // command_id -> ack waiter (attached-file uploads)
	pendingFetch   map[string]chan *connectorv1.FetchArtifactResult         // command_id -> reply waiter (FetchArtifact reads)
	pendingRenew   map[string]chan *connectorv1.RenewArtifactLinkResult     // command_id -> reply waiter (RenewArtifactLink)
	pendingEvents  map[string]chan *connectorv1.PodEventsResult             // command_id -> reply waiter (GetPodEvents reads)
	pendingPodLogs map[string]chan *connectorv1.PodLogsResult               // command_id -> reply waiter (GetPodLogs reads)
	pendingArchive map[string]chan *connectorv1.ListArchivedWorkflowsResult // command_id -> reply waiter (ListArchivedWorkflows reads)
	waiters        map[string]string                                        // command_id -> the connector it was sent to, which is the only one that may answer it
}

// subscriber is one live Commands stream's wakeup channel. notify is a coalescing
// size-1 signal ("there may be work"); done is closed when a newer stream for the
// same connector supersedes this one.
type subscriber struct {
	notify chan struct{}
	done   chan struct{}
	// Guarded by Dispatcher.mu, like every other field the dispatcher reads.
	servesArtifacts bool
	renewsLinks     bool
	controlsRuns    bool
}

// NewDispatcher returns an empty dispatcher ready to enqueue and subscribe.
func NewDispatcher() *Dispatcher {
	return &Dispatcher{
		InstanceID:     defaultInstanceID(),
		LeaseTTL:       defaultLeaseTTL,
		PollInterval:   defaultPollInterval,
		subs:           map[string]*subscriber{},
		buffer:         map[string][]*connectorv1.Command{},
		pending:        map[string]chan *connectorv1.ListResourcesResult{},
		pendingApply:   map[string]chan *connectorv1.ApplyResourceResult{},
		pendingIdent:   map[string]chan *connectorv1.RunIdentityResult{},
		pendingNS:      map[string]chan *connectorv1.NamespaceResult{},
		pendingItems:   map[string]chan *connectorv1.ListSourceItemsResult{},
		pendingItem:    map[string]chan *connectorv1.GetSourceItemResult{},
		pendingLogs:    map[string]chan *connectorv1.GetConnectorLogsResult{},
		pendingUp:      map[string]chan *connectorv1.UploadRunArtifactResult{},
		pendingFetch:   map[string]chan *connectorv1.FetchArtifactResult{},
		pendingRenew:   map[string]chan *connectorv1.RenewArtifactLinkResult{},
		pendingEvents:  map[string]chan *connectorv1.PodEventsResult{},
		pendingPodLogs: map[string]chan *connectorv1.PodLogsResult{},
		pendingArchive: map[string]chan *connectorv1.ListArchivedWorkflowsResult{},
		waiters:        map[string]string{},
	}
}

// waiterFor reports which connector a registered waiter is expecting an answer from.
func (d *Dispatcher) waiterFor(commandID string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id, ok := d.waiters[commandID]
	return id, ok
}

// AwaitList registers a waiter for the reply to a ListResources command and
// returns a receive-only channel that yields the result once, plus a release func
// the caller must defer to drop the registration. The channel is buffered (size 1)
// so ResolveList never blocks even if the caller has already timed out.
func (d *Dispatcher) AwaitList(connectorID, commandID string) (<-chan *connectorv1.ListResourcesResult, func()) {
	ch := make(chan *connectorv1.ListResourcesResult, 1)
	d.mu.Lock()
	d.pending[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pending, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveList delivers a ListResources reply to its waiter, if one is still
// registered. Non-blocking and idempotent: an unmatched or already-served
// command_id is dropped (e.g. a reply that arrived after the caller timed
// out and released).
func (d *Dispatcher) ResolveList(connectorID, commandID string, res *connectorv1.ListResourcesResult) {
	d.mu.Lock()
	ch := d.pending[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitApply registers a waiter for the ack to an apply/delete command
// (ApplyWorkflowTemplate / ApplyCronWorkflow / DeleteResource) and returns a
// receive-only channel that yields the result once, plus a release func the caller
// must defer to drop the registration. The channel is buffered (size 1) so
// ResolveApply never blocks even if the caller has already timed out. It mirrors
// AwaitList for the read path.
func (d *Dispatcher) AwaitApply(connectorID, commandID string) (<-chan *connectorv1.ApplyResourceResult, func()) {
	ch := make(chan *connectorv1.ApplyResourceResult, 1)
	d.mu.Lock()
	d.pendingApply[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingApply, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveApply delivers an apply/delete ack to its waiter, if one is still
// registered. Non-blocking and idempotent: an unmatched or already-served
// command_id is dropped (e.g. an ack that arrived after the caller timed
// out and released, or for a fire-and-forget apply nobody is waiting on).
func (d *Dispatcher) ResolveApply(connectorID, commandID string, res *connectorv1.ApplyResourceResult) {
	d.mu.Lock()
	ch := d.pendingApply[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitRunIdentity registers a waiter for the ack to an EnsureRunIdentity or
// ReleaseRunIdentity command, mirroring AwaitApply. The dispatch path blocks on
// it: a Workflow naming a ServiceAccount that does not exist yet is rejected at
// admission, so this one cannot be fire-and-forget.
func (d *Dispatcher) AwaitRunIdentity(connectorID, commandID string) (<-chan *connectorv1.RunIdentityResult, func()) {
	ch := make(chan *connectorv1.RunIdentityResult, 1)
	d.mu.Lock()
	d.pendingIdent[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingIdent, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveRunIdentity delivers a run-identity ack to its waiter, if one is still registered.
func (d *Dispatcher) ResolveRunIdentity(connectorID, commandID string, res *connectorv1.RunIdentityResult) {
	d.mu.Lock()
	ch := d.pendingIdent[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitNamespace registers a waiter for the ack to an EnsureNamespace or
// ReleaseNamespace command, mirroring AwaitRunIdentity. A per-run dispatch blocks
// on the create for the same reason it blocks on the identity: the Workflow cannot
// be submitted into a namespace that is not there yet.
func (d *Dispatcher) AwaitNamespace(connectorID, commandID string) (<-chan *connectorv1.NamespaceResult, func()) {
	ch := make(chan *connectorv1.NamespaceResult, 1)
	d.mu.Lock()
	d.pendingNS[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingNS, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveNamespace delivers a namespace ack to its waiter, if one is still
// registered. The reconcile sweep fires deletes nobody is waiting on, so an
// unmatched command_id being dropped is the ordinary case here, not the odd one.
func (d *Dispatcher) ResolveNamespace(connectorID, commandID string, res *connectorv1.NamespaceResult) {
	d.mu.Lock()
	ch := d.pendingNS[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitArtifactUpload registers a waiter for the ack to an UploadRunArtifact
// command, mirroring AwaitNamespace. The dispatch blocks on it because the key
// it carries is the location the workflow's artifact argument is missing, and
// Argo refuses a Workflow whose artifact has none at admission.
func (d *Dispatcher) AwaitArtifactUpload(connectorID, commandID string) (<-chan *connectorv1.UploadRunArtifactResult, func()) {
	ch := make(chan *connectorv1.UploadRunArtifactResult, 1)
	d.mu.Lock()
	d.pendingUp[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingUp, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveArtifactUpload delivers an upload ack to its waiter, if one is still registered.
func (d *Dispatcher) ResolveArtifactUpload(connectorID, commandID string, res *connectorv1.UploadRunArtifactResult) {
	d.mu.Lock()
	ch := d.pendingUp[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitSourceItems registers a waiter for the reply to a ListSourceItems command
// and returns a receive-only channel that yields the result once, plus a release
// func the caller must defer to drop the registration. The channel is buffered
// (size 1) so ResolveSourceItems never blocks even if the caller has already timed
// out. It mirrors AwaitList/AwaitApply for the source-read path.
func (d *Dispatcher) AwaitSourceItems(connectorID, commandID string) (<-chan *connectorv1.ListSourceItemsResult, func()) {
	ch := make(chan *connectorv1.ListSourceItemsResult, 1)
	d.mu.Lock()
	d.pendingItems[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingItems, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveSourceItems delivers a ListSourceItems reply to its waiter, if one is
// still registered. Non-blocking and idempotent: an unmatched or already-served
// command_id is dropped (e.g. a reply that arrived after the caller timed
// out and released).
func (d *Dispatcher) ResolveSourceItems(connectorID, commandID string, res *connectorv1.ListSourceItemsResult) {
	d.mu.Lock()
	ch := d.pendingItems[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitSourceItem registers a waiter for the reply to a GetSourceItem command and
// returns a receive-only channel that yields the result once, plus a release func
// the caller must defer to drop the registration. The channel is buffered (size 1)
// so ResolveSourceItem never blocks even if the caller has already timed out. It
// mirrors AwaitList/AwaitApply for the source-read path.
func (d *Dispatcher) AwaitSourceItem(connectorID, commandID string) (<-chan *connectorv1.GetSourceItemResult, func()) {
	ch := make(chan *connectorv1.GetSourceItemResult, 1)
	d.mu.Lock()
	d.pendingItem[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingItem, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveSourceItem delivers a GetSourceItem reply to its waiter, if one is still
// registered. Non-blocking and idempotent: an unmatched or already-served
// command_id is dropped (e.g. a reply that arrived after the caller timed
// out and released).
func (d *Dispatcher) ResolveSourceItem(connectorID, commandID string, res *connectorv1.GetSourceItemResult) {
	d.mu.Lock()
	ch := d.pendingItem[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitPodEvents registers a waiter for the reply to a GetPodEvents command, as
// AwaitConnectorLogs does for the connector-log read.
func (d *Dispatcher) AwaitPodEvents(connectorID, commandID string) (<-chan *connectorv1.PodEventsResult, func()) {
	ch := make(chan *connectorv1.PodEventsResult, 1)
	d.mu.Lock()
	d.pendingEvents[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingEvents, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// AwaitPodLogs registers a waiter for the reply to a GetPodLogs command.
func (d *Dispatcher) AwaitPodLogs(connectorID, commandID string) (<-chan *connectorv1.PodLogsResult, func()) {
	ch := make(chan *connectorv1.PodLogsResult, 1)
	d.mu.Lock()
	d.pendingPodLogs[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingPodLogs, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// AwaitArchive registers a waiter for the reply to a ListArchivedWorkflows command.
func (d *Dispatcher) AwaitArchive(connectorID, commandID string) (<-chan *connectorv1.ListArchivedWorkflowsResult, func()) {
	ch := make(chan *connectorv1.ListArchivedWorkflowsResult, 1)
	d.mu.Lock()
	d.pendingArchive[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingArchive, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// AwaitConnectorLogs registers a waiter for the reply to a GetConnectorLogs
// command and returns a receive-only channel that yields the result once, plus a
// release func the caller must defer to drop the registration. The channel is
// buffered (size 1) so ResolveConnectorLogs never blocks even if the caller has
// already timed out. It mirrors AwaitSourceItem for the connector-log read.
func (d *Dispatcher) AwaitConnectorLogs(connectorID, commandID string) (<-chan *connectorv1.GetConnectorLogsResult, func()) {
	ch := make(chan *connectorv1.GetConnectorLogsResult, 1)
	d.mu.Lock()
	d.pendingLogs[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingLogs, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveConnectorLogs delivers a GetConnectorLogs reply to its waiter, if one is
// still registered. Non-blocking and idempotent: an unmatched or already-served
// command_id is dropped (e.g. a reply that arrived after the caller timed
// out and released).
func (d *Dispatcher) ResolveConnectorLogs(connectorID, commandID string, res *connectorv1.GetConnectorLogsResult) {
	d.mu.Lock()
	ch := d.pendingLogs[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitFetchArtifact registers a waiter for the reply to a FetchArtifact command
// and returns a receive-only channel that yields the result once, plus a release
// func the caller must defer to drop the registration. The channel is buffered
// (size 1) so ResolveFetchArtifact never blocks even if the caller has already
// timed out. It mirrors AwaitConnectorLogs for the artifact read.
func (d *Dispatcher) AwaitFetchArtifact(connectorID, commandID string) (<-chan *connectorv1.FetchArtifactResult, func()) {
	ch := make(chan *connectorv1.FetchArtifactResult, 1)
	d.mu.Lock()
	d.pendingFetch[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingFetch, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// ResolveFetchArtifact delivers a FetchArtifact reply to its waiter, if one is
// still registered. Non-blocking and idempotent: an unmatched or already-served
// command_id is dropped (e.g. a reply that arrived after the caller timed
// out and released).
func (d *Dispatcher) ResolveFetchArtifact(connectorID, commandID string, res *connectorv1.FetchArtifactResult) {
	d.mu.Lock()
	ch := d.pendingFetch[commandID]
	// Only the connector the command was sent to may answer it.
	if d.waiters[commandID] != connectorID {
		ch = nil
	}
	d.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// AwaitRenewArtifactLink registers a waiter for the reply to a RenewArtifactLink
// command. It mirrors AwaitFetchArtifact: a size-1 channel and a release func the
// caller must defer.
func (d *Dispatcher) AwaitRenewArtifactLink(connectorID, commandID string) (<-chan *connectorv1.RenewArtifactLinkResult, func()) {
	ch := make(chan *connectorv1.RenewArtifactLinkResult, 1)
	d.mu.Lock()
	d.pendingRenew[commandID] = ch
	d.waiters[commandID] = connectorID
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.pendingRenew, commandID)
		delete(d.waiters, commandID)
		d.mu.Unlock()
	}
}

// MarkRenewsArtifactLinks records whether this connector's live stream promised
// to answer RenewArtifactLink, for the reason MarkServesArtifactBytes does.
func (d *Dispatcher) MarkRenewsArtifactLinks(connectorID string, sub *subscriber, renews bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.subs[connectorID] == sub {
		sub.renewsLinks = renews
	}
}

// RenewsArtifactLinks reports what the connector's live stream promised, and
// whether this replica holds that stream at all. Unknown is not a refusal.
func (d *Dispatcher) RenewsArtifactLinks(connectorID string) (renews, known bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sub := d.subs[connectorID]
	if sub == nil {
		return false, false
	}
	return sub.renewsLinks, true
}

// MarkControlsRuns records whether this connector's live stream promised to
// understand RetryWorkflow and ResumeWorkflow, for the reason MarkRenewsArtifactLinks does.
func (d *Dispatcher) MarkControlsRuns(connectorID string, sub *subscriber, controls bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.subs[connectorID] == sub {
		sub.controlsRuns = controls
	}
}

// ControlsRuns reports what the connector's live stream promised, and whether
// this replica holds that stream at all. Unknown is not a refusal.
func (d *Dispatcher) ControlsRuns(connectorID string) (controls, known bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sub := d.subs[connectorID]
	if sub == nil {
		return false, false
	}
	return sub.controlsRuns, true
}

// MarkServesArtifactBytes records what this connector's live stream promised. The
// flag rides the stream request and not the connector's stored record because
// it describes this session, which is what connector.proto says at the field.
func (d *Dispatcher) MarkServesArtifactBytes(connectorID string, sub *subscriber, serves bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.subs[connectorID] == sub {
		sub.servesArtifacts = serves
	}
}

// ServesArtifactBytes reports what the connector's live stream promised, and
// whether this replica holds that stream at all. The second return matters in a
// multi-replica deploy: a stream held by another replica is unknown here, and
// unknown is not a refusal.
func (d *Dispatcher) ServesArtifactBytes(connectorID string) (serves, known bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sub := d.subs[connectorID]
	if sub == nil {
		return false, false
	}
	return sub.servesArtifacts, true
}

// HasSubscriber reports whether THIS replica holds the connector's Commands
// stream. A stream held by another replica reads as absent here; ask
// CanReachConnector instead if what you mean is "can the connector be reached".
func (d *Dispatcher) HasSubscriber(connectorID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.subs[connectorID] != nil
}

// Enqueue records a command in Store, then wakes the stream if it is attached here.
func (d *Dispatcher) Enqueue(connectorID string, cmd *connectorv1.Command) error {
	// With no store the in-memory buffer is the whole queue, as it was before.
	if d.Store == nil {
		d.enqueueBuffered(connectorID, cmd)
		return nil
	}
	payload, err := proto.Marshal(cmd)
	if err != nil {
		return err
	}
	// Store only, never also buffered: the local copy would be delivered twice.
	if err := d.Store.EnqueueCommand(store.PendingCommand{
		CommandID:   cmd.GetCommandId(),
		ConnectorID: connectorID,
		Payload:     payload,
		Ephemeral:   !durableCommand(cmd),
	}); err != nil {
		return err
	}
	d.wake(connectorID)
	return nil
}

// enqueueBuffered buffers a command and wakes the connector's stream if attached.
func (d *Dispatcher) enqueueBuffered(connectorID string, cmd *connectorv1.Command) {
	d.mu.Lock()
	d.buffer[connectorID] = append(d.buffer[connectorID], cmd)
	d.mu.Unlock()
	d.wake(connectorID)
}

// wake nudges a connector's stream on this replica to go looking for work.
func (d *Dispatcher) wake(connectorID string) {
	d.mu.Lock()
	sub := d.subs[connectorID]
	d.mu.Unlock()
	if sub == nil {
		return
	}
	select {
	case sub.notify <- struct{}{}:
	default: // a wakeup is already pending; the drain will see the new command
	}
}

// durableCommand reports whether a command is a mutation, and so worth replaying.
func durableCommand(cmd *connectorv1.Command) bool {
	// A read's caller is a blocked request, so replaying one after a restart is pointless.
	switch cmd.GetPayload().(type) {
	case *connectorv1.Command_ListResources:
		return false
	case *connectorv1.Command_ListSourceItems:
		return false
	case *connectorv1.Command_GetSourceItem:
		return false
	case *connectorv1.Command_GetConnectorLogs:
		return false
	case *connectorv1.Command_GetPodEvents:
		return false
	case *connectorv1.Command_GetPodLogs:
		return false
	case *connectorv1.Command_ListArchivedWorkflows:
		return false
	}
	return true
}

// Restore clears reads and replies left by a process that died; call it once, at boot.
func (d *Dispatcher) Restore() error {
	// Mutations need no replay into memory: a stream claims them from the store.
	if d.Store == nil {
		return nil
	}
	return d.Store.ReapStaleCommands(readCommandTTL)
}

// Delivered drops a command from Store once it has been written to a live stream,
// which is all the proof a connector too old to send receipts ever offers.
func (d *Dispatcher) Delivered(commandID string) {
	// Best-effort: a failed delete only redelivers once the lease expires.
	if d.Store == nil || commandID == "" {
		return
	}
	if err := d.Store.DeleteCommand(commandID); err != nil {
		log.Printf("dispatcher: delete delivered command %s: %v", commandID, err)
	}
}

// Acked drops a command the connector said it received. That receipt is the only
// evidence dagweave has that the bytes were read and not just buffered.
func (d *Dispatcher) Acked(connectorID, commandID string) {
	// Best-effort, like Delivered: a failed delete only redelivers once the lease expires.
	if d.Store == nil || commandID == "" {
		return
	}
	if err := d.Store.AckCommand(commandID, connectorID); err != nil {
		log.Printf("dispatcher: ack command %s: %v", commandID, err)
	}
}

// Subscribe registers a live Commands stream for a connector and returns its
// subscriber handle. Any previously registered stream for the same connector is
// superseded: its done channel is closed so it exits promptly, leaving this
// stream the sole delivery target.
func (d *Dispatcher) Subscribe(connectorID string) *subscriber {
	d.mu.Lock()
	if old, ok := d.subs[connectorID]; ok {
		close(old.done)
	}
	sub := &subscriber{
		notify: make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	d.subs[connectorID] = sub
	d.mu.Unlock()
	d.holdStream(connectorID)
	return sub
}

// Unsubscribe removes a stream's registration, but only if it is still the active
// one: a stream superseded by a reconnect must not clobber the newer subscriber.
// Buffered-but-undelivered commands are left in place so they reach the next
// stream that attaches.
func (d *Dispatcher) Unsubscribe(connectorID string, sub *subscriber) {
	d.mu.Lock()
	mine := d.subs[connectorID] == sub
	if mine {
		delete(d.subs, connectorID)
	}
	d.mu.Unlock()
	if mine {
		d.dropStream(connectorID)
	}
}

// Disconnect ends the Commands stream this replica holds for a connector, if it holds one. The stream's own Unsubscribe then finds nothing left to remove.
func (d *Dispatcher) Disconnect(connectorID string) {
	d.mu.Lock()
	sub := d.subs[connectorID]
	delete(d.subs, connectorID)
	d.mu.Unlock()
	if sub != nil {
		close(sub.done)
		d.dropStream(connectorID)
	}
}

// drain takes the commands this replica may deliver for a connector, by claim or from memory.
func (d *Dispatcher) drain(connectorID string) []*connectorv1.Command {
	if d.Store != nil {
		return d.claim(connectorID)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	cmds := d.buffer[connectorID]
	if len(cmds) == 0 {
		return nil
	}
	delete(d.buffer, connectorID)
	return cmds
}
