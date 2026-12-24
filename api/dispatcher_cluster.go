// What the Dispatcher needs to be correct with more than one API replica running.
// A connector holds one Commands stream, which lands on one replica, but a command
// can be dispatched from any of them, so the store is the queue: the replica
// holding the stream leases a row before it sends, and a lease left behind by a
// replica that died expires and is taken by whoever holds the stream next. Replies
// run the same route backwards, because the connector answers on the stream-holding
// replica while the request blocked on that answer is usually on a different one, so
// a reply nobody here is waiting for is parked for the replica that is.
package api

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"google.golang.org/protobuf/proto"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

// defaultLeaseTTL bounds how long a command claimed by a replica that died stays stuck.
const defaultLeaseTTL = 30 * time.Second

// defaultPollInterval paces how quickly a replica notices work and replies from others.
const defaultPollInterval = 250 * time.Millisecond

// readCommandTTL is how long a read stays deliverable before its waiter is presumed gone.
const readCommandTTL = 2 * time.Minute

// streamLeaseTTL bounds how long a dead replica keeps answering for a connector's stream.
const streamLeaseTTL = 30 * time.Second

// streamLeaseRenew re-stamps the lease well inside its TTL, so an ordinary slow tick does not lapse it.
const streamLeaseRenew = 10 * time.Second

// defaultInstanceID labels this replica's leases; only its uniqueness matters.
func defaultInstanceID() string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	return fmt.Sprintf("%s-%d", host, os.Getpid())
}

// Run sweeps for work and replies produced by other replicas until ctx is done.
func (d *Dispatcher) Run(ctx context.Context) {
	// Alone in the process there is no other replica to hear from, so nothing to sweep.
	if d.Store == nil {
		return
	}
	poll := time.NewTicker(d.PollInterval)
	defer poll.Stop()
	reap := time.NewTicker(readCommandTTL)
	defer reap.Stop()
	renew := time.NewTicker(streamLeaseRenew)
	defer renew.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			// Each woken stream claims its own share, so the sweep itself reads no queue.
			d.wakeAll()
			d.collectReplies()
			d.collectRevocations()
		case <-renew.C:
			d.renewStreamLeases()
		case <-reap.C:
			if err := d.Store.ReapStaleCommands(readCommandTTL); err != nil {
				log.Printf("dispatcher: reap stale commands: %v", err)
			}
		}
	}
}

// CanReachConnector reports whether any replica can push to this connector now:
// this one if it holds the stream, otherwise whichever one holds the lease. The
// three dispatch paths that block on an ack ask this and not HasSubscriber,
// because a connector answering on the other replica is connected, and refusing
// the run for want of a local map entry is a wrong answer.
//
// A stale yes is cheap and a stale no is not: yes means the caller waits and
// falls back on its ack timeout exactly as it does for a connector that went
// quiet, whereas no skips the wait outright. So the local map is consulted
// first, and a store that cannot be read leaves the local answer standing.
func (d *Dispatcher) CanReachConnector(connectorID string) bool {
	if d.HasSubscriber(connectorID) {
		return true
	}
	if d.Store == nil {
		return false
	}
	held, err := d.Store.ConnectorStreamHeld(connectorID)
	if err != nil {
		log.Printf("dispatcher: read stream lease for %s: %v", connectorID, err)
		return false
	}
	return held
}

// NoteOversizedReport records that connect-go refused a report from this
// connector for exceeding connectorReadMaxBytes, which takes the ReportStatus
// stream down with it. The message was discarded before it was parsed, so it
// carries no command id and no waiter can be failed by name; all a waiter that
// then times out can be told is that this happened.
//
// It goes to the store and not into a map here because the refusal lands on
// the replica holding ReportStatus and the blocked request is usually on the
// other one.
func (d *Dispatcher) NoteOversizedReport(connectorID string) {
	if d.Store == nil {
		return
	}
	if err := d.Store.NoteOversizedReport(connectorID); err != nil {
		log.Printf("dispatcher: note oversized report from %s: %v", connectorID, err)
	}
}

// RefusedOversizedReport reports whether a report from this connector was
// refused for size in the last `within`, which a caller sets to how long it just
// waited. A store that cannot be read answers no: the cost is a vaguer sentence,
// never a false one.
func (d *Dispatcher) RefusedOversizedReport(connectorID string, within time.Duration) bool {
	if d.Store == nil {
		return false
	}
	seen, err := d.Store.OversizedReportWithin(connectorID, within)
	if err != nil {
		log.Printf("dispatcher: read oversized report for %s: %v", connectorID, err)
		return false
	}
	return seen
}

// holdStream records this replica as the one serving a connector's stream.
func (d *Dispatcher) holdStream(connectorID string) {
	if d.Store == nil {
		return
	}
	// Losing this only costs the other replica an ack wait, so it is not worth failing the stream over.
	if err := d.Store.HoldConnectorStream(connectorID, d.InstanceID, streamLeaseTTL); err != nil {
		log.Printf("dispatcher: hold stream lease for %s: %v", connectorID, err)
	}
}

// dropStream gives the lease back the moment a stream ends, so the other replica
// does not wait out the TTL on a connector that has plainly gone.
func (d *Dispatcher) dropStream(connectorID string) {
	if d.Store == nil {
		return
	}
	if err := d.Store.DropConnectorStream(connectorID, d.InstanceID); err != nil {
		log.Printf("dispatcher: drop stream lease for %s: %v", connectorID, err)
	}
}

// renewStreamLeases re-stamps every stream held here, which makes the lease
// evidence of a live process.
func (d *Dispatcher) renewStreamLeases() {
	d.mu.Lock()
	ids := make([]string, 0, len(d.subs))
	for id := range d.subs {
		ids = append(ids, id)
	}
	d.mu.Unlock()
	for _, id := range ids {
		d.holdStream(id)
	}
}

// wakeAll nudges every stream here, which is how work enqueued elsewhere is found.
func (d *Dispatcher) wakeAll() {
	d.mu.Lock()
	subs := make([]*subscriber, 0, len(d.subs))
	for _, sub := range d.subs {
		subs = append(subs, sub)
	}
	d.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub.notify <- struct{}{}:
		default:
		}
	}
}

// claim leases a connector's queued commands to this replica and decodes them.
func (d *Dispatcher) claim(connectorID string) []*connectorv1.Command {
	claimed, err := d.Store.ClaimCommands([]string{connectorID}, d.InstanceID, d.LeaseTTL)
	if err != nil {
		log.Printf("dispatcher: claim commands for %s: %v", connectorID, err)
		return nil
	}
	out := make([]*connectorv1.Command, 0, len(claimed))
	for _, p := range claimed {
		cmd := &connectorv1.Command{}
		if err := proto.Unmarshal(p.Payload, cmd); err != nil {
			// Undecodable is unusable: drop it and do not reclaim it forever.
			log.Printf("dispatcher: drop undecodable command %s: %v", p.CommandID, err)
			if derr := d.Store.DeleteCommand(p.CommandID); derr != nil {
				log.Printf("dispatcher: delete %s: %v", p.CommandID, derr)
			}
			continue
		}
		out = append(out, cmd)
	}
	return out
}

// Release gives up the claim on commands a broken stream never sent, so the next stream gets them at once.
func (d *Dispatcher) Release(cmds []*connectorv1.Command) {
	if d.Store == nil {
		return
	}
	for _, cmd := range cmds {
		if err := d.Store.ReleaseCommand(cmd.GetCommandId()); err != nil {
			log.Printf("dispatcher: release command %s: %v", cmd.GetCommandId(), err)
		}
	}
}

// RouteReply answers a waiter wherever it lives, reporting whether this was a reply at all. connectorID is the authenticated sender, and only the connector a command was sent to may answer it.
func (d *Dispatcher) RouteReply(connectorID string, msg *connectorv1.StatusUpdate) bool {
	if !isReply(msg) {
		return false
	}
	// A waiter here for someone else's command means the reply is bogus, not that it belongs elsewhere.
	if waiter, ok := d.waiterFor(msg.GetCommandId()); ok {
		if waiter == connectorID {
			d.resolveLocal(msg)
		}
		return true
	}
	// No waiter here, so park it for the replica that has one.
	if d.Store == nil {
		return true
	}
	payload, err := proto.Marshal(msg)
	if err != nil {
		log.Printf("dispatcher: encode reply %s: %v", msg.GetCommandId(), err)
		return true
	}
	if err := d.Store.PutCommandReply(msg.GetCommandId(), connectorID, payload); err != nil {
		log.Printf("dispatcher: park reply %s: %v", msg.GetCommandId(), err)
	}
	return true
}

// Revoke ends the connector's stream here and tells whichever replica holds it to do the same.
func (d *Dispatcher) Revoke(connectorID string) {
	d.Disconnect(connectorID)
	if d.Store == nil {
		return
	}
	if err := d.Store.PutConnectorRevocation(connectorID); err != nil {
		log.Printf("dispatcher: revoke connector %s: %v", connectorID, err)
	}
}

// isReply reports whether a status update carries an answer to a command.
func isReply(msg *connectorv1.StatusUpdate) bool {
	return msg.GetListResult() != nil || msg.GetApplyResult() != nil ||
		msg.GetListSourceItemsResult() != nil || msg.GetGetSourceItemResult() != nil ||
		msg.GetConnectorLogsResult() != nil || msg.GetRunIdentityResult() != nil ||
		msg.GetNamespaceResult() != nil || msg.GetUploadRunArtifactResult() != nil ||
		msg.GetFetchArtifactResult() != nil || msg.GetRenewArtifactLinkResult() != nil ||
		msg.GetPodEventsResult() != nil || msg.GetListArchivedWorkflowsResult() != nil ||
		msg.GetPodLogsResult() != nil
}

// resolveLocal hands a reply to a waiter in this process, if one is registered here.
func (d *Dispatcher) resolveLocal(msg *connectorv1.StatusUpdate) bool {
	id := msg.GetCommandId()
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case msg.GetListResult() != nil:
		return offer(d.pending[id], msg.GetListResult())
	case msg.GetApplyResult() != nil:
		return offer(d.pendingApply[id], msg.GetApplyResult())
	case msg.GetListSourceItemsResult() != nil:
		return offer(d.pendingItems[id], msg.GetListSourceItemsResult())
	case msg.GetGetSourceItemResult() != nil:
		return offer(d.pendingItem[id], msg.GetGetSourceItemResult())
	case msg.GetConnectorLogsResult() != nil:
		return offer(d.pendingLogs[id], msg.GetConnectorLogsResult())
	case msg.GetRunIdentityResult() != nil:
		return offer(d.pendingIdent[id], msg.GetRunIdentityResult())
	case msg.GetNamespaceResult() != nil:
		return offer(d.pendingNS[id], msg.GetNamespaceResult())
	case msg.GetUploadRunArtifactResult() != nil:
		return offer(d.pendingUp[id], msg.GetUploadRunArtifactResult())
	case msg.GetFetchArtifactResult() != nil:
		return offer(d.pendingFetch[id], msg.GetFetchArtifactResult())
	case msg.GetRenewArtifactLinkResult() != nil:
		return offer(d.pendingRenew[id], msg.GetRenewArtifactLinkResult())
	case msg.GetPodEventsResult() != nil:
		return offer(d.pendingEvents[id], msg.GetPodEventsResult())
	case msg.GetListArchivedWorkflowsResult() != nil:
		return offer(d.pendingArchive[id], msg.GetListArchivedWorkflowsResult())
	case msg.GetPodLogsResult() != nil:
		return offer(d.pendingPodLogs[id], msg.GetPodLogsResult())
	}
	return false
}

// offer hands a result to a waiter without blocking, reporting whether it landed.
func offer[T any](ch chan T, res T) bool {
	if ch == nil {
		return false
	}
	select {
	case ch <- res:
		return true
	default:
		return false
	}
}

// collectReplies takes the replies another replica parked for a waiter in this one.
func (d *Dispatcher) collectReplies() {
	ids := d.waitingCommandIDs()
	if len(ids) == 0 {
		return
	}
	replies, err := d.Store.TakeCommandReplies(ids)
	if err != nil {
		log.Printf("dispatcher: collect replies: %v", err)
		return
	}
	for id, reply := range replies {
		// The waiter is here, so the check the reporting replica could not make is made here.
		if waiter, ok := d.waiterFor(id); !ok || waiter != reply.ConnectorID {
			continue
		}
		msg := &connectorv1.StatusUpdate{}
		if err := proto.Unmarshal(reply.Payload, msg); err != nil {
			log.Printf("dispatcher: drop undecodable reply %s: %v", id, err)
			continue
		}
		d.resolveLocal(msg)
	}
}

// collectRevocations ends the streams held here for connectors deleted on another replica.
func (d *Dispatcher) collectRevocations() {
	d.mu.Lock()
	ids := make([]string, 0, len(d.subs))
	for id := range d.subs {
		ids = append(ids, id)
	}
	d.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	revoked, err := d.Store.TakeConnectorRevocations(ids)
	if err != nil {
		log.Printf("dispatcher: collect revocations: %v", err)
		return
	}
	for _, id := range revoked {
		d.Disconnect(id)
	}
}

// waitingCommandIDs lists the commands this process has a blocked request for.
// It reads waiters and not the seven pending maps: every Await registers
// there and every release clears it, so waiters is this set, and enumerating the
// maps by hand risks omitting some of them.
func (d *Dispatcher) waitingCommandIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	ids := make([]string, 0, len(d.waiters))
	for id := range d.waiters {
		ids = append(ids, id)
	}
	return ids
}
