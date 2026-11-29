// The cross-replica broadcast of run-status changes, backing the SSE hub in
// api/run_events.go. A connector reports to one replica while the browsers
// watching that run are spread over all of them, so the change travels sideways.
// Unlike the connector command replies (store/command.go) this is a broadcast:
// every replica with a matching subscriber gets the notice and none consumes it
// away from the others. It is lossy by design: a missed notice lands in the case
// the hub already handles for a slow subscriber, and the poll fallback repairs it.
// A notice carries ids only, so the payload stays far inside NOTIFY's 8000 bytes.
package store

import "context"

// RunEventNotice names a changed run; Origin is the replica that published it.
type RunEventNotice struct {
	RunID      string `json:"runId"`
	WorkflowID string `json:"workflowId"`
	OwnerID    string `json:"ownerId"`
	Origin     string `json:"origin"`
}

// RunEventBus carries run-status changes between API replicas.
type RunEventBus interface {
	// NotifyRunEvent broadcasts one notice to every replica currently listening.
	NotifyRunEvent(n RunEventNotice) error
	// ListenRunEvents receives before it returns, so a later publish is not missed.
	ListenRunEvents(ctx context.Context) (<-chan RunEventNotice, error)
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ RunEventBus = (*Memory)(nil)
	_ RunEventBus = (*Postgres)(nil)
)

// runNoticeBuffer sizes a listener's channel; past it, notices drop.
const runNoticeBuffer = 64

// NotifyRunEvent makes two hubs over one Memory store behave like two replicas.
func (m *Memory) NotifyRunEvent(n RunEventNotice) error {
	m.runEventsMu.Lock()
	targets := make([]chan RunEventNotice, 0, len(m.runEventListeners))
	for ch := range m.runEventListeners {
		targets = append(targets, ch)
	}
	m.runEventsMu.Unlock()

	for _, ch := range targets {
		select {
		case ch <- n:
		default:
		}
	}
	return nil
}

// ListenRunEvents registers before it returns, so a publish that follows is seen.
func (m *Memory) ListenRunEvents(ctx context.Context) (<-chan RunEventNotice, error) {
	ch := make(chan RunEventNotice, runNoticeBuffer)
	m.runEventsMu.Lock()
	m.runEventListeners[ch] = struct{}{}
	m.runEventsMu.Unlock()

	// Deregistered rather than closed: a publisher racing the cancel would panic.
	go func() {
		<-ctx.Done()
		m.runEventsMu.Lock()
		delete(m.runEventListeners, ch)
		m.runEventsMu.Unlock()
	}()
	return ch, nil
}
