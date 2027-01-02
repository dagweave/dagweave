// The run-status fan-out behind the SSE endpoints. Where the Dispatcher
// (api/dispatcher.go) delivers a connector command to one stream, this hub is a
// broadcast: many browsers may watch one run at once, so each key maps to a set of
// subscriber mailboxes. Two keys mirror the two endpoints: by run id for a single
// run's frames, by workflow and owner for the list-level frames an Executions view
// and its running-count badge need. Subscribers live in this process, so with a
// second replica the publish has to travel: Bus broadcasts the changed run's ids
// to the other replicas and Start receives theirs, behind the same public surface.
package api

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// RunEvents is that hub.
type RunEvents struct {
	// Bus carries a publish to the other replicas; nil keeps the hub single-instance.
	Bus store.RunEventBus
	// InstanceID names this replica, so it can ignore its own broadcast coming back.
	InstanceID string

	mu    sync.Mutex
	byRun map[string]map[*runMailbox]struct{}
	byWF  map[string]map[*runMailbox]struct{}

	p50mu sync.Mutex
	p50   map[string]workflowP50
}

// runMailbox is one subscriber's pending frames: at most one per run, newest wins.
// A frame is a whole snapshot of a run, so a newer frame for that run says
// everything the one it replaces said. The last frame a run ever gets is the one
// that says it finished, and nothing comes after it to repeat the news, so that
// is the frame a drop must never take. Filing a frame never blocks and
// never waits on a reader, so a browser that has stopped reading cannot stall the
// connector's status stream behind it.
type runMailbox struct {
	mu   sync.Mutex
	held map[string]RunEvent
	// A wake-up with room for one, not a queue: the frames themselves are in held.
	ready chan struct{}
}

func newRunMailbox() *runMailbox {
	return &runMailbox{held: map[string]RunEvent{}, ready: make(chan struct{}, 1)}
}

// put files a frame under its run id, replacing one the subscriber has not read.
func (m *runMailbox) put(ev RunEvent) {
	m.mu.Lock()
	m.held[ev.ID] = ev
	m.mu.Unlock()
	select {
	case m.ready <- struct{}{}:
	default:
	}
}

// take empties the mailbox and returns what was in it, one frame per run.
func (m *runMailbox) take() []RunEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.held) == 0 {
		return nil
	}
	out := make([]RunEvent, 0, len(m.held))
	for _, ev := range m.held {
		out = append(out, ev)
	}
	clear(m.held)
	return out
}

// RunEvent is one JSON frame the SSE endpoints emit. It carries the run's live
// status, the decoded node list, the denormalised root cause on a failure, and a
// live ETA (seconds remaining) for a running execution.
type RunEvent struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflowId"`
	Phase      string `json:"phase"`
	Progress   string `json:"progress"`
	// Absent on the list-level stream, which has no reader for it. See publish.
	Nodes            []runNode  `json:"nodes,omitempty"`
	StartedAt        *time.Time `json:"startedAt"`
	FinishedAt       *time.Time `json:"finishedAt"`
	RootCauseNode    string     `json:"rootCauseNode,omitempty"`
	RootCauseMessage string     `json:"rootCauseMessage,omitempty"`
	// Never omitted: a frame that leaves it out would not clear a step that has been approved.
	AwaitingStep string             `json:"awaitingStep"`
	Rejection    *store.RunDecision `json:"rejection,omitempty"`
	// Never omitted, so a resume clears it.
	Suspended  bool           `json:"suspended"`
	Stopped    *store.RunStop `json:"stopped,omitempty"`
	ETASeconds *int64         `json:"etaSeconds,omitempty"`
	// QueueWait ends a dagweave queue wait. The frame that moves a run out of the
	// queue is the only thing that tells a watching browser the wait is over;
	// without it the run view would keep counting up next to a step that has
	// already started. Position and reason are the run detail's job, since neither
	// can be read off the row.
	QueueWait *runQueueWait `json:"queueWait,omitempty"`

	// private is an unshared run on somebody's machine, or an adopted run, whose
	// readers the workflow's list stream cannot tell apart, so it leaves them out.
	private bool
}

// NewRunEvents returns an empty hub ready to publish and subscribe.
func NewRunEvents() *RunEvents {
	return &RunEvents{
		InstanceID: defaultInstanceID(),
		byRun:      map[string]map[*runMailbox]struct{}{},
		byWF:       map[string]map[*runMailbox]struct{}{},
		p50:        map[string]workflowP50{},
	}
}

// Start receives the runs other replicas publish, and returns at once without a bus.
func (h *RunEvents) Start(ctx context.Context, runs store.RunStore) error {
	if h.Bus == nil {
		return nil
	}
	notices, err := h.Bus.ListenRunEvents(ctx)
	if err != nil {
		return err
	}
	go h.forward(ctx, runs, notices)
	return nil
}

// forward turns each notice from another replica into a frame for this one.
func (h *RunEvents) forward(ctx context.Context, runs store.RunStore, notices <-chan store.RunEventNotice) {
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-notices:
			h.deliver(runs, n)
		}
	}
}

// deliver re-reads the changed run and publishes the frame this replica builds.
func (h *RunEvents) deliver(runs store.RunStore, n store.RunEventNotice) {
	// Our own publish already fanned out, and a run nobody here watches costs no read.
	if n.Origin == h.InstanceID || !h.watching(n.RunID, n.WorkflowID, n.OwnerID) {
		return
	}
	run, err := runs.GetRun(n.RunID, n.OwnerID)
	if err != nil {
		log.Printf("run events: re-read run %s: %v", n.RunID, err)
		return
	}
	h.fanOut(run.OwnerID, h.newRunEvent(runs, run))
}

// watching reports whether any subscriber here would receive this run's frame.
func (h *RunEvents) watching(runID, workflowID, ownerID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.byRun[runID]) > 0 || len(h.byWF[wfKey(workflowID, ownerID)]) > 0
}

// wfKey pairs a workflow with the owner whose runs the subscriber asked for. A
// workflow id does not name a team: the bundled examples are seeded under
// store.GlobalOwner and every team may read them, so two teams watching one
// example would otherwise share a key and each other's frames. The run index
// needs no pair, since a run id is minted per row and belongs to one owner.
func wfKey(workflowID, ownerID string) string {
	return workflowID + "\x00" + ownerID
}

// subscribe registers a mailbox under a key in one of the two indexes and returns
// it with an idempotent unsubscribe. The unsubscribe re-reads the index by key so
// it never clobbers a concurrently rebuilt subscriber set.
func (h *RunEvents) subscribe(index map[string]map[*runMailbox]struct{}, key string) (*runMailbox, func()) {
	m := newRunMailbox()
	h.mu.Lock()
	subs := index[key]
	if subs == nil {
		subs = map[*runMailbox]struct{}{}
		index[key] = subs
	}
	subs[m] = struct{}{}
	h.mu.Unlock()

	return m, func() {
		h.mu.Lock()
		if subs, ok := index[key]; ok {
			delete(subs, m)
			if len(subs) == 0 {
				delete(index, key)
			}
		}
		h.mu.Unlock()
	}
}

// SubscribeRun registers a subscriber for one run's frames. Every frame it receives
// is that one run's, so its mailbox holds one frame however far behind it falls.
func (h *RunEvents) SubscribeRun(runID string) (*runMailbox, func()) {
	return h.subscribe(h.byRun, runID)
}

// SubscribeWorkflow registers a subscriber for the list-level frames of the runs
// ownerID owns under this workflow. Nobody else's arrive, whoever else may read the
// workflow itself. The frames carry no node list, so a mailbox holding one per live
// run is a couple of hundred bytes each.
func (h *RunEvents) SubscribeWorkflow(workflowID, ownerID string) (*runMailbox, func()) {
	return h.subscribe(h.byWF, wfKey(workflowID, ownerID))
}

// PublishRun builds a frame from an updated run and fans it out to the run's and
// its workflow's subscribers. runs is used only to compute the live ETA for a
// running run; a nil hub call site is guarded by the caller.
func (h *RunEvents) PublishRun(runs store.RunStore, run store.Run) {
	h.fanOut(run.OwnerID, h.newRunEvent(runs, run))
	if h.Bus == nil {
		return
	}
	// Ids only: every other replica re-reads and builds its own frame.
	if err := h.Bus.NotifyRunEvent(store.RunEventNotice{
		RunID:      run.ID,
		WorkflowID: run.WorkflowID,
		OwnerID:    run.OwnerID,
		Origin:     h.InstanceID,
	}); err != nil {
		log.Printf("run events: broadcast run %s: %v", run.ID, err)
	}
}

// fanOut delivers a frame to every subscriber keyed on its run id, and on its
// workflow paired with ownerID, the owner of the run being reported. The two
// indexes get two shapes of the same report: the run detail draws the node list,
// the Executions list reads a run's phase, its times and its root cause and never
// opens the nodes, so the list-level frame goes without them. That is the
// difference between a couple of hundred bytes a frame and 213 kB at ten thousand
// nodes, per watcher.
//
// Not publish, which is Server.publish, the workflow handler: the mount guard in
// mounted_context_test.go reads callees by name and cannot tell two apart.
func (h *RunEvents) fanOut(ownerID string, ev RunEvent) {
	h.mu.Lock()
	runTargets := make([]*runMailbox, 0, len(h.byRun[ev.ID]))
	for m := range h.byRun[ev.ID] {
		runTargets = append(runTargets, m)
	}
	wfSubs := h.byWF[wfKey(ev.WorkflowID, ownerID)]
	if ev.private {
		wfSubs = nil
	}
	wfTargets := make([]*runMailbox, 0, len(wfSubs))
	for m := range wfSubs {
		wfTargets = append(wfTargets, m)
	}
	h.mu.Unlock()

	sendFrames(runTargets, ev)
	listEv := ev
	listEv.Nodes = nil
	sendFrames(wfTargets, listEv)
}

// sendFrames files one frame with each subscriber. It neither blocks nor discards:
// a slow subscriber has its unread frame for this run replaced by this one, which
// for a snapshot protocol says the same and more.
func sendFrames(targets []*runMailbox, ev RunEvent) {
	for _, m := range targets {
		m.put(ev)
	}
}

// newRunEvent maps a stored run to a wire frame, decoding its node list and
// attaching a live ETA when the run is running.
func (h *RunEvents) newRunEvent(runs store.RunStore, run store.Run) RunEvent {
	ev := RunEvent{
		ID:               run.ID,
		WorkflowID:       run.WorkflowID,
		Phase:            run.Phase,
		Progress:         run.Progress,
		StartedAt:        run.StartedAt,
		FinishedAt:       run.FinishedAt,
		RootCauseNode:    run.RootCauseNode,
		RootCauseMessage: run.RootCauseMessage,
		AwaitingStep:     run.Waiting(),
		Rejection:        run.Rejection(),
		Suspended:        run.IsSuspended(),
		Stopped:          run.Stop(),
		QueueWait:        pastQueueWait(run),
		private:          (run.LocalOwnerUserID != "" && run.SharedAt == nil) || run.Adopted,
	}
	if len(run.Nodes) > 0 {
		_ = json.Unmarshal(run.Nodes, &ev.Nodes)
	}
	ev.ETASeconds = h.etaSeconds(runs, run)
	return ev
}

// workflowP50 is one workflow's cached p50 runtime and when it was read.
type workflowP50 struct {
	sec  float64
	read time.Time
}

// etaCacheTTL is how long a p50 is reused. The aggregate behind it spans thirty
// days, so a minute of staleness cannot move it by a second.
const etaCacheTTL = time.Minute

// etaSeconds is the live ETA helper: for a running run it returns the seconds
// remaining, estimated as the p50 of the workflow's recent successes minus the
// elapsed time (design section 7.1), floored at 0. It returns nil for a run that
// is not running, has no start time, or has no successful history to estimate
// from. Only the running case queries metrics, so terminal updates stay cheap.
func (h *RunEvents) etaSeconds(runs store.RunStore, run store.Run) *int64 {
	// An adopted run has no workflow, so there is no history to estimate from and no reason to pay for the aggregate on every report.
	if run.Adopted || !strings.EqualFold(run.Phase, "RUNNING") || run.StartedAt == nil {
		return nil
	}
	p50 := h.runtimeP50(runs, run)
	if p50 <= 0 {
		return nil
	}
	remaining := p50 - time.Since(*run.StartedAt).Seconds()
	if remaining < 0 {
		remaining = 0
	}
	v := int64(remaining)
	return &v
}

// runtimeP50 reads the workflow's p50 runtime through a TTL cache. Uncached it is
// a thirty-day aggregate per published frame per running run, which on Postgres is
// a query at whatever rate the connector reports. The elapsed time is still
// subtracted per frame, so the ETA the browser
// sees keeps counting down. One entry per workflow with a live run, never evicted.
func (h *RunEvents) runtimeP50(runs store.RunStore, run store.Run) float64 {
	key := run.OwnerID + "\x00" + run.WorkflowID
	h.p50mu.Lock()
	cached, ok := h.p50[key]
	h.p50mu.Unlock()
	if ok && time.Since(cached.read) < etaCacheTTL {
		return cached.sec
	}
	met, err := runs.WorkflowMetrics(run.OwnerID, run.WorkflowID, time.Now().Add(-30*24*time.Hour))
	if err != nil {
		// Not cached: a failed read should be retried, not remembered for a minute.
		return 0
	}
	h.p50mu.Lock()
	h.p50[key] = workflowP50{sec: met.RuntimeP50Sec, read: time.Now()}
	h.p50mu.Unlock()
	return met.RuntimeP50Sec
}

// runEventsStream is GET /api/runs/{id}/events: one run's live status as SSE. It
// owner-scopes by loading the run, emits an immediate frame from current state so
// a late subscriber is not blank, then streams each published frame until the
// client disconnects.
func (s *Server) runEventsStream(w http.ResponseWriter, r *http.Request) {
	run, obj, err := store.OwnedRun(s.Runs, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionRunRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		writeSentinelErr(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}

	box, cancel := s.Events.SubscribeRun(run.ID)
	defer cancel()

	out := startSSE(w, r, flusher)
	defer out.close()
	if out.send("run", s.Events.newRunEvent(s.Runs, run)) != nil {
		return
	}
	streamRunFrames(r.Context(), out, box)
}

// workflowRunEventsStream is GET /api/workflows/{id}/runs/events: list-level
// frames for a workflow (a run started, a run changed phase) so the Executions
// list and running-count badge update live. Owner-scoped twice, because "may I
// watch this workflow" and "whose runs do I get" are different questions on a
// workflow every team may read: the Store.Get answers the first, the owner on
// the subscription answers the second, and nothing here could answer it for a run
// that does not exist yet. No initial frame: the client already loaded the list.
// No node list on these frames either, which is publish's doing and not this
// handler's.
func (s *Server) workflowRunEventsStream(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	wfID := r.PathValue("id")
	if _, err := s.Store.Get(wfID, s.ownerID(r)); err != nil {
		writeSentinelErr(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}

	box, cancel := s.Events.SubscribeWorkflow(wfID, s.ownerID(r))
	defer cancel()

	out := startSSE(w, r, flusher)
	defer out.close()
	streamRunFrames(r.Context(), out, box)
}

// runFrameInterval is the shortest gap between two frames on one subscriber's
// stream. Updates arriving inside it are held and go out as one, so a burst of
// connector reports costs a fan-out's browsers one snapshot each time, not one per report.
// The run detail redraws on its own one-second
// tick anyway, so a quarter second is under what the page can show.
const runFrameInterval = 250 * time.Millisecond

// streamRunFrames writes frames to one subscriber until the client goes away, at
// most one per run per runFrameInterval. Anything arriving inside that window waits
// in the subscriber's mailbox, which keeps the newest frame per run, so what goes
// out is the last state of every node. The first frame after a quiet stretch goes
// out at once, so a run that finishes while nothing else is happening is reported
// immediately, and the ticker keeps going while a write is slow, so a frame filed
// during one is picked up on the next pass without waiting for another publish
// to wake the loop.
func streamRunFrames(ctx context.Context, out *sseStream, box *runMailbox) {
	tick := time.NewTicker(runFrameInterval)
	defer tick.Stop()

	var last time.Time
	flush := func() bool {
		pending := box.take()
		if len(pending) == 0 {
			return true
		}
		for _, ev := range pending {
			if out.send("run", ev) != nil {
				return false
			}
		}
		last = time.Now()
		return true
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-box.ready:
			if time.Since(last) < runFrameInterval {
				continue
			}
			if !flush() {
				return
			}
		case <-tick.C:
			if !flush() {
				return
			}
		}
	}
}

// sseStream is one SSE response and the flushing that gets a frame out of the
// process. A client that advertises gzip gets the stream compressed, which is
// where a fan-out's bytes are: a run frame is a repetitive list of nodes and it
// compresses about nine to one. The frames themselves are unchanged.
type sseStream struct {
	w       io.Writer
	gz      *gzip.Writer
	flusher http.Flusher
}

// startSSE writes the text/event-stream response headers and returns the stream
// frames go to. X-Accel-Buffering disables proxy buffering so frames are not held
// back behind a reverse proxy. The compressor is BestSpeed because it runs once
// per watcher per frame: it costs 1.1ms on a 2,000-node frame where the default
// level costs 3.4ms, and takes only a tenth more off the wire for it.
func startSSE(w http.ResponseWriter, r *http.Request, flusher http.Flusher) *sseStream {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	h.Set("Vary", "Accept-Encoding")
	out := &sseStream{w: w, flusher: flusher}
	if acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		out.gz, out.w = gz, gz
	}
	w.WriteHeader(http.StatusOK)
	return out
}

// acceptsGzip reports whether the client asked for a compressed stream.
func acceptsGzip(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip")
}

// send writes one named SSE frame and flushes it all the way to the socket, which
// with a compressor in the way is two flushes: skip the first and the frame sits
// in the deflate window until the next one pushes it out. A write error (client
// gone) is returned so the caller can exit the stream loop.
func (o *sseStream) send(event string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(o.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	if o.gz != nil {
		if err := o.gz.Flush(); err != nil {
			return err
		}
	}
	o.flusher.Flush()
	return nil
}

// close ends the gzip stream so a client reading to the end sees a complete one.
// Every frame has been flushed already, so this is the trailer and nothing else.
func (o *sseStream) close() {
	if o.gz != nil {
		_ = o.gz.Close()
	}
}
