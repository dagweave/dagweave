// Durable queue of connector commands dagweave has accepted but not yet handed to
// a connector's Commands stream, and the hand-off point between API replicas. A
// command may be enqueued by any replica but only the one holding the connector's
// stream can deliver it, so it leases the row first and exactly one replica sends.
// Seq is the enqueue order and delivery must preserve it, because a run's backing
// WorkflowTemplate apply is enqueued before its SubmitWorkflow and has to land
// first. Replies travel the other way for the same reason: the answer arrives on
// the stream-holding replica and the blocked request is usually on another one.
package store

import (
	"sort"
	"time"
)

// PendingCommand is one undelivered command. Payload is the opaque wire encoding.
type PendingCommand struct {
	Seq         int64
	CommandID   string
	ConnectorID string
	Payload     []byte
	// Ephemeral marks a read, whose waiter is a blocked request rather than a run.
	Ephemeral bool
	CreatedAt time.Time

	leaseHolder string
	leaseExpiry time.Time
}

// CommandReply is one connector's answer to a command, with the connector that sent it.
type CommandReply struct {
	ConnectorID string
	Payload     []byte
}

// commandReply is one parked reply, held until a waiter collects it or it is reaped.
type commandReply struct {
	connectorID string
	payload     []byte
	createdAt   time.Time
}

// CommandStore persists undelivered connector commands and the replies to them.
type CommandStore interface {
	// EnqueueCommand records a command as awaiting delivery, assigning Seq/CreatedAt.
	EnqueueCommand(c PendingCommand) error
	// PendingCommands returns every undelivered command, oldest first.
	PendingCommands() ([]PendingCommand, error)
	// DeleteCommand drops a delivered command; an absent one is not an error.
	DeleteCommand(commandID string) error
	// AckCommand drops a command the connector said it received, and only for the connector it was queued for, because the sender is authenticated and the command id is not.
	AckCommand(commandID, connectorID string) error

	// ClaimCommands leases these connectors' unleased commands, oldest first, stopping at each connector's first live lease so nothing overtakes a command still out with another replica.
	ClaimCommands(connectorIDs []string, holder string, leaseFor time.Duration) ([]PendingCommand, error)
	// ReleaseCommand drops a claim without deleting the command it was taken on.
	ReleaseCommand(commandID string) error

	// PutCommandReply parks a connector reply for whichever replica is waiting on it, carrying the connector that sent it so the collecting replica can check it against its waiter.
	PutCommandReply(commandID, connectorID string, payload []byte) error
	// TakeCommandReplies removes and returns any parked replies for these command ids.
	TakeCommandReplies(commandIDs []string) (map[string]CommandReply, error)

	// HoldConnectorStream records that holder is serving this connector's Commands stream for the next leaseFor, taking the lease over from whoever had it.
	HoldConnectorStream(connectorID, holder string, leaseFor time.Duration) error
	// DropConnectorStream gives up holder's claim on a connector's stream, and does nothing if the lease has already moved to another replica.
	DropConnectorStream(connectorID, holder string) error
	// ConnectorStreamHeld reports whether some replica's lease on this connector's stream is still live.
	ConnectorStreamHeld(connectorID string) (bool, error)

	// NoteOversizedReport records that a report from this connector was refused for exceeding the channel's read limit, for whichever replica is blocked on an answer it may have carried.
	NoteOversizedReport(connectorID string) error
	// OversizedReportWithin reports whether this connector had a report refused in the last `within`. The window is measured on the store's clock, because the replica that refused it and the replica asking are rarely the same one.
	OversizedReportWithin(connectorID string, within time.Duration) (bool, error)

	// PutConnectorRevocation records that a connector is gone, for whichever replica holds its stream.
	PutConnectorRevocation(connectorID string) error
	// TakeConnectorRevocations removes and returns the revocations pending for these connectors.
	TakeConnectorRevocations(connectorIDs []string) ([]string, error)

	// ReapStaleCommands drops ephemeral commands, uncollected replies and uncollected revocations past their use.
	ReapStaleCommands(olderThan time.Duration) error
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ CommandStore = (*Memory)(nil)
	_ CommandStore = (*Postgres)(nil)
)

// --- Memory implementation: process-local, so it outlives no restart. ---

func (m *Memory) EnqueueCommand(c PendingCommand) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commandSeq++
	c.Seq = m.commandSeq
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now()
	}
	m.commands[c.CommandID] = c
	return nil
}

func (m *Memory) PendingCommands() ([]PendingCommand, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PendingCommand, 0, len(m.commands))
	for _, c := range m.commands {
		out = append(out, c)
	}
	sortBySeq(out)
	return out, nil
}

func (m *Memory) DeleteCommand(commandID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.commands, commandID)
	return nil
}

func (m *Memory) AckCommand(commandID, connectorID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.commands[commandID]; ok && c.ConnectorID == connectorID {
		delete(m.commands, commandID)
	}
	return nil
}

// ClaimCommands skips a command whose lease is still live, so one replica wins it,
// and stops at the first of them: reaching past one could submit a run to Argo
// before the WorkflowTemplate it references.
func (m *Memory) ClaimCommands(connectorIDs []string, holder string, leaseFor time.Duration) ([]PendingCommand, error) {
	wanted := map[string]bool{}
	for _, id := range connectorIDs {
		wanted[id] = true
	}
	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()
	// The lowest seq each connector is still blocked on; nothing behind it may go.
	blockedAt := map[string]int64{}
	for _, c := range m.commands {
		if !wanted[c.ConnectorID] || !c.leaseExpiry.After(now) {
			continue
		}
		if at, ok := blockedAt[c.ConnectorID]; !ok || c.Seq < at {
			blockedAt[c.ConnectorID] = c.Seq
		}
	}
	out := []PendingCommand{}
	for id, c := range m.commands {
		if !wanted[c.ConnectorID] || c.leaseExpiry.After(now) {
			continue
		}
		if at, ok := blockedAt[c.ConnectorID]; ok && c.Seq > at {
			continue
		}
		c.leaseHolder = holder
		c.leaseExpiry = now.Add(leaseFor)
		m.commands[id] = c
		out = append(out, c)
	}
	sortBySeq(out)
	return out, nil
}

func (m *Memory) ReleaseCommand(commandID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.commands[commandID]
	if !ok {
		return nil
	}
	c.leaseHolder = ""
	c.leaseExpiry = time.Time{}
	m.commands[commandID] = c
	return nil
}

func (m *Memory) PutCommandReply(commandID, connectorID string, payload []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commandReplies[commandID] = commandReply{connectorID: connectorID, payload: payload, createdAt: time.Now()}
	return nil
}

func (m *Memory) TakeCommandReplies(commandIDs []string) (map[string]CommandReply, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]CommandReply{}
	for _, id := range commandIDs {
		if r, ok := m.commandReplies[id]; ok {
			out[id] = CommandReply{ConnectorID: r.connectorID, Payload: r.payload}
			delete(m.commandReplies, id)
		}
	}
	return out, nil
}

// Matches the Postgres UPDATE, which touches no rows rather than erroring: a
// connector that is not there has no lease to take.
func (m *Memory) HoldConnectorStream(connectorID, holder string, leaseFor time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[connectorID]
	if !ok {
		return nil
	}
	c.streamHolder = holder
	c.streamExpiry = time.Now().Add(leaseFor)
	m.connectors[connectorID] = c
	return nil
}

func (m *Memory) DropConnectorStream(connectorID, holder string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[connectorID]
	// Another replica already took it, so this one has nothing left to give up.
	if !ok || c.streamHolder != holder {
		return nil
	}
	c.streamHolder = ""
	c.streamExpiry = time.Time{}
	m.connectors[connectorID] = c
	return nil
}

func (m *Memory) ConnectorStreamHeld(connectorID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.connectors[connectorID]
	return ok && c.streamHolder != "" && c.streamExpiry.After(time.Now()), nil
}

// Overwrites rather than accumulates: one connector, one last refusal.
func (m *Memory) NoteOversizedReport(connectorID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[connectorID]
	if !ok {
		return nil
	}
	c.oversizedReportAt = time.Now()
	m.connectors[connectorID] = c
	return nil
}

func (m *Memory) OversizedReportWithin(connectorID string, within time.Duration) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.connectors[connectorID]
	return ok && c.oversizedReportAt.After(time.Now().Add(-within)), nil
}

func (m *Memory) PutConnectorRevocation(connectorID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connectorRevocations[connectorID] = time.Now()
	return nil
}

func (m *Memory) TakeConnectorRevocations(connectorIDs []string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for _, id := range connectorIDs {
		if _, ok := m.connectorRevocations[id]; ok {
			out = append(out, id)
			delete(m.connectorRevocations, id)
		}
	}
	return out, nil
}

func (m *Memory) ReapStaleCommands(olderThan time.Duration) error {
	cutoff := time.Now().Add(-olderThan)
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, c := range m.commands {
		if c.Ephemeral && c.CreatedAt.Before(cutoff) {
			delete(m.commands, id)
		}
	}
	for id, r := range m.commandReplies {
		if r.createdAt.Before(cutoff) {
			delete(m.commandReplies, id)
		}
	}
	// A revocation nobody collected means no replica held that stream.
	for id, at := range m.connectorRevocations {
		if at.Before(cutoff) {
			delete(m.connectorRevocations, id)
		}
	}
	return nil
}

// sortBySeq puts commands back in enqueue order, which delivery has to respect.
func sortBySeq(cmds []PendingCommand) {
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].Seq < cmds[j].Seq })
}
