package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// TestRunEventsPublishSubscribe covers the hub's core fan-out: a published run
// reaches both a run-keyed and a workflow-keyed subscriber, and an unsubscribed
// channel receives nothing further.
func TestRunEventsPublishSubscribe(t *testing.T) {
	h := NewRunEvents()
	st := store.NewMemory()

	runBox, cancelRun := h.SubscribeRun("run-1")
	defer cancelRun()
	wfBox, cancelWF := h.SubscribeWorkflow("wf-1", "alice")
	defer cancelWF()

	run := store.Run{ID: "run-1", WorkflowID: "wf-1", OwnerID: "alice", Phase: "SUCCEEDED"}
	h.PublishRun(st, run)

	for _, c := range []struct {
		name string
		box  *runMailbox
	}{{"run", runBox}, {"workflow", wfBox}} {
		ev, ok := nextFrame(c.box, time.Second)
		if !ok {
			t.Fatalf("%s subscriber received no frame", c.name)
		}
		if ev.ID != "run-1" || ev.WorkflowID != "wf-1" || ev.Phase != "SUCCEEDED" {
			t.Fatalf("%s frame = %+v", c.name, ev)
		}
	}

	// A frame for a different run/workflow reaches neither subscriber.
	h.PublishRun(st, store.Run{ID: "other", WorkflowID: "wf-other", Phase: "RUNNING"})
	if evs := runBox.take(); len(evs) > 0 {
		t.Fatalf("run subscriber got a foreign frame: %+v", evs[0])
	}
	if evs := wfBox.take(); len(evs) > 0 {
		t.Fatalf("workflow subscriber got a foreign frame: %+v", evs[0])
	}

	// After unsubscribe, the run subscriber stops receiving.
	cancelRun()
	h.PublishRun(st, run)
	if evs := runBox.take(); len(evs) > 0 {
		t.Fatalf("received after unsubscribe: %+v", evs[0])
	}
}

// nextFrame takes one frame out of a subscriber's mailbox, waiting for one to be
// filed. The take comes first because a wake-up may already have been consumed.
func nextFrame(box *runMailbox, wait time.Duration) (RunEvent, bool) {
	deadline := time.After(wait)
	for {
		if held := box.take(); len(held) > 0 {
			return held[0], true
		}
		select {
		case <-box.ready:
		case <-deadline:
			return RunEvent{}, false
		}
	}
}

// TestRunEventETA checks a running run carries a live ETA computed from the
// workflow's recent-success p50, and that a non-running run carries none.
func TestRunEventETA(t *testing.T) {
	st := store.NewMemory()
	// Seed one 100s success so p50 = 100.
	fin := time.Now()
	prevStart := fin.Add(-100 * time.Second)
	st.CreateRun(store.Run{
		OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED",
		StartedAt: &prevStart, FinishedAt: &fin, CreatedAt: prevStart,
	})

	started := time.Now().Add(-30 * time.Second)
	running := store.Run{
		ID: "run-x", WorkflowID: "wf-1", OwnerID: "alice", Phase: "RUNNING",
		StartedAt: &started, Nodes: json.RawMessage(`[{"id":"n1","name":"build","phase":"RUNNING"}]`),
	}
	h := NewRunEvents()
	ev := h.newRunEvent(st, running)
	if ev.ETASeconds == nil {
		t.Fatalf("running run should carry an ETA")
	}
	// ~100 - 30 = 70s remaining; allow a little slack for test timing.
	if *ev.ETASeconds < 60 || *ev.ETASeconds > 75 {
		t.Fatalf("etaSeconds = %d, want ~70", *ev.ETASeconds)
	}
	if len(ev.Nodes) != 1 || ev.Nodes[0].Name != "build" {
		t.Fatalf("nodes not decoded onto frame: %+v", ev.Nodes)
	}

	// A terminal run carries no ETA.
	done := store.Run{ID: "run-y", WorkflowID: "wf-1", OwnerID: "alice", Phase: "SUCCEEDED"}
	if h.newRunEvent(st, done).ETASeconds != nil {
		t.Fatalf("terminal run should not carry an ETA")
	}
}

// countingMetrics counts the thirty-day aggregate behind the ETA, which on
// Postgres is the query a running run was paying for on every published frame.
type countingMetrics struct {
	*store.Memory
	calls atomic.Int64
}

func (c *countingMetrics) WorkflowMetrics(ownerID, workflowID string, since time.Time) (store.RunMetrics, error) {
	c.calls.Add(1)
	return c.Memory.WorkflowMetrics(ownerID, workflowID, since)
}

// TestRunEventETAIsCachedRatherThanQueriedPerFrame: many frames, one query, and an
// ETA that still counts down between them because only the p50 is cached.
func TestRunEventETAIsCachedRatherThanQueriedPerFrame(t *testing.T) {
	st := store.NewMemory()
	fin := time.Now()
	prevStart := fin.Add(-100 * time.Second)
	st.CreateRun(store.Run{
		OwnerID: "alice", WorkflowID: "wf-1", Phase: "SUCCEEDED",
		StartedAt: &prevStart, FinishedAt: &fin, CreatedAt: prevStart,
	})
	metrics := &countingMetrics{Memory: st}
	h := NewRunEvents()

	started := time.Now().Add(-30 * time.Second)
	running := store.Run{ID: "run-x", WorkflowID: "wf-1", OwnerID: "alice", Phase: "RUNNING", StartedAt: &started}
	const frames = 10
	for i := 0; i < frames; i++ {
		if h.newRunEvent(metrics, running).ETASeconds == nil {
			t.Fatalf("frame %d carries no ETA, so the cache lost the estimate", i)
		}
	}
	if got := metrics.calls.Load(); got != 1 {
		t.Fatalf("%d frames ran the thirty-day aggregate %d times, want 1; on Postgres every one of those is a query per frame per running run", frames, got)
	}

	// The countdown is arithmetic on the cached p50, so a run that started longer ago reports less remaining without a new read.
	older := time.Now().Add(-40 * time.Second)
	running.StartedAt = &older
	eta := h.newRunEvent(metrics, running).ETASeconds
	if eta == nil || *eta < 55 || *eta > 65 {
		t.Fatalf("etaSeconds = %v, want ~60 (a 100s p50 less 40s elapsed); a cached ETA rather than a cached p50 would still say 70", eta)
	}
	if got := metrics.calls.Load(); got != 1 {
		t.Fatalf("the aggregate ran %d times, want 1", got)
	}

	// An entry past its TTL is read again, so the estimate cannot stay stale forever.
	h.p50mu.Lock()
	h.p50["alice\x00wf-1"] = workflowP50{sec: 100, read: time.Now().Add(-2 * etaCacheTTL)}
	h.p50mu.Unlock()
	h.newRunEvent(metrics, running)
	if got := metrics.calls.Load(); got != 2 {
		t.Fatalf("an expired p50 was reused: the aggregate ran %d times, want 2", got)
	}
}

// runStreamServer stores one RUNNING run of n fan-out nodes and serves it, and
// returns the hub the test publishes through and the run's stream URL.
func runStreamServer(t *testing.T, n int) (*RunEvents, *store.Memory, store.Run, string) {
	t.Helper()
	st := store.NewMemory()
	run, _ := fanOutRun(t, st, n)
	hub := NewRunEvents()
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Runs: st, Dispatcher: NewDispatcher(), Events: hub}).Handler())
	t.Cleanup(srv.Close)
	return hub, st, run, srv.URL + "/api/runs/" + run.ID + "/events"
}

// readRunFrameData returns the next frame's data line, which is the JSON the
// browser is handed.
func readRunFrameData(br *bufio.Reader) ([]byte, error) {
	var data []byte
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if payload, ok := strings.CutPrefix(line, "data: "); ok {
			data = []byte(strings.TrimSuffix(payload, "\n"))
		}
		if line == "\n" {
			return data, nil
		}
	}
}

// wfSubscribed reports whether the list-level handler has registered its channel.
// That stream sends nothing on connect, so a publish that beats the subscribe goes
// into an empty room and the reader then waits for a frame nobody will send.
func wfSubscribed(h *RunEvents, wfID, ownerID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.byWF[wfKey(wfID, ownerID)]) > 0
}

// TestOneReportIsWholeForTheRunAndStrippedForTheList reads one publish off both
// sockets. The run detail draws the nodes, so its stream keeps carrying them; the
// Executions list reads a run's phase, times and root cause and never opens the
// node list, so its stream drops the fan-out. Both halves are in one test because
// either alone passes on the wrong code: stripping both streams blanks the run
// detail, stripping neither is the bug.
func TestOneReportIsWholeForTheRunAndStrippedForTheList(t *testing.T) {
	const nodeCount = 40
	runs := store.NewMemory()
	stored, _ := fanOutRun(t, runs, nodeCount)
	wfs := store.NewMemory()
	wfID, err := wfs.Create(json.RawMessage(`{"name":"fan-out"}`), "fan-out", "", "")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	hub := NewRunEvents()
	srv := httptest.NewServer((&Server{Store: wfs, Runs: runs, Dispatcher: NewDispatcher(), Events: hub}).Handler())
	defer srv.Close()

	runResp, runReader, _ := openSSE(t, srv.URL+"/api/runs/"+stored.ID+"/events", "identity")
	defer runResp.Body.Close()
	connect, err := readRunFrameData(runReader)
	if err != nil {
		t.Fatalf("read the frame the run stream sends on connect: %v", err)
	}
	var onConnect RunEvent
	if err := json.Unmarshal(connect, &onConnect); err != nil {
		t.Fatalf("decode the connect frame: %v", err)
	}
	if len(onConnect.Nodes) != nodeCount {
		t.Fatalf("the run stream's connect frame carries %d nodes, want %d: a run opened while it is live would draw no steps at all", len(onConnect.Nodes), nodeCount)
	}

	// A failed run, because the root cause is the field the list cannot recompute.
	finished := time.Now()
	failed := stored
	failed.WorkflowID = wfID
	failed.Phase = "FAILED"
	failed.FinishedAt = &finished
	failed.RootCauseNode = "fan-out(7:item-7)"
	failed.RootCauseMessage = "Error (exit code 1)"
	published := hub.newRunEvent(runs, failed)
	go func() {
		for !wfSubscribed(hub, wfID, failed.OwnerID) {
			time.Sleep(time.Millisecond)
		}
		hub.fanOut(failed.OwnerID, published)
	}()

	wfResp, wfReader, _ := openSSE(t, srv.URL+"/api/workflows/"+wfID+"/runs/events", "identity")
	defer wfResp.Body.Close()
	listData, err := readRunFrameData(wfReader)
	if err != nil {
		t.Fatalf("read the list-level frame: %v", err)
	}
	runData, err := readRunFrameData(runReader)
	if err != nil {
		t.Fatalf("read the published frame off the run stream: %v", err)
	}

	// The key has to be gone, not empty: an [] still costs a frame per watcher.
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(listData, &wire); err != nil {
		t.Fatalf("decode the list-level frame: %v", err)
	}
	if nodes, ok := wire["nodes"]; ok {
		t.Fatalf("the list-level frame still carries %d bytes of nodes, which is most of what this endpoint sends the Executions list and none of what it reads", len(nodes))
	}

	// Everything ExecutionsModal reads off a frame, field for field.
	var list RunEvent
	if err := json.Unmarshal(listData, &list); err != nil {
		t.Fatalf("decode the list-level frame onto a RunEvent: %v", err)
	}
	for _, f := range []struct{ name, got, want string }{
		{"id", list.ID, stored.ID},
		{"workflowId", list.WorkflowID, wfID},
		{"phase", list.Phase, "FAILED"},
		{"rootCauseNode", list.RootCauseNode, failed.RootCauseNode},
		{"rootCauseMessage", list.RootCauseMessage, failed.RootCauseMessage},
	} {
		if f.got != f.want {
			t.Errorf("the list-level frame's %s is %q, want %q: the Executions list reads it off every frame", f.name, f.got, f.want)
		}
	}
	if list.StartedAt == nil || list.FinishedAt == nil {
		t.Errorf("the list-level frame carries startedAt=%v finishedAt=%v: the list shows a run's duration off those two", list.StartedAt, list.FinishedAt)
	}

	var detail RunEvent
	if err := json.Unmarshal(runData, &detail); err != nil {
		t.Fatalf("decode the published frame off the run stream: %v", err)
	}
	if len(detail.Nodes) != nodeCount {
		t.Fatalf("the run stream's published frame carries %d nodes, want %d: the step list is fed by these frames, so a run being watched live would empty as it finished", len(detail.Nodes), nodeCount)
	}
	if detail.Nodes[0].ID != onConnect.Nodes[0].ID {
		t.Fatalf("the published frame's first node is %q and the connect frame's is %q", detail.Nodes[0].ID, onConnect.Nodes[0].ID)
	}
}

// TestRunStreamIsGzippedForAClientThatAsksForIt covers both halves of the wire
// saving: the stream compresses when the client advertises it, it stays plain when
// the client does not, and the frame the client decodes is the same JSON either
// way, byte for byte.
func TestRunStreamIsGzippedForAClientThatAsksForIt(t *testing.T) {
	_, _, _, url := runStreamServer(t, 500)

	plainResp, plainReader, plainWire := openSSE(t, url, "identity")
	defer plainResp.Body.Close()
	if enc := plainResp.Header.Get("Content-Encoding"); enc != "" {
		t.Fatalf("Content-Encoding %q for a client that asked for identity", enc)
	}
	plain, err := readRunFrameData(plainReader)
	if err != nil {
		t.Fatalf("read identity frame: %v", err)
	}

	gzResp, gzReader, gzWire := openSSE(t, url, "gzip")
	defer gzResp.Body.Close()
	if enc := gzResp.Header.Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("Content-Encoding %q for a client that advertised gzip, so the fan-out's bytes are still going out uncompressed", enc)
	}
	compressed, err := readRunFrameData(gzReader)
	if err != nil {
		t.Fatalf("read gzipped frame: %v", err)
	}

	if !bytes.Equal(plain, compressed) {
		t.Fatalf("the compressed stream delivered a different frame: %d bytes against %d", len(compressed), len(plain))
	}
	if gzWire.Load()*2 > plainWire.Load() {
		t.Fatalf("a %d-byte frame cost %d bytes on the wire gzipped and %d plain, which is not worth the compressor",
			len(plain), gzWire.Load(), plainWire.Load())
	}
}

// TestRunStreamCoalescesWithoutLosingAnyNodesLastState: a burst of updates comes out
// as fewer frames than went in, and the last state of every node survives. A
// throttle that drops a node's final update is a correctness bug.
func TestRunStreamCoalescesWithoutLosingAnyNodesLastState(t *testing.T) {
	const nodes, updates = 6, 12
	hub, _, run, url := runStreamServer(t, nodes)

	resp, br, _ := openSSE(t, url, "gzip")
	defer resp.Body.Close()
	if _, err := readRunFrameData(br); err != nil {
		t.Fatalf("read the frame sent on connect: %v", err)
	}

	var mu sync.Mutex
	var got []RunEvent
	go func() {
		for {
			data, err := readRunFrameData(br)
			if err != nil {
				return
			}
			var ev RunEvent
			if json.Unmarshal(data, &ev) != nil {
				return
			}
			mu.Lock()
			got = append(got, ev)
			mu.Unlock()
		}
	}()

	// Each update moves one node on and republishes the whole set, the way a status report does.
	state := make([]runNode, nodes)
	for i := range state {
		state[i] = runNode{ID: fmt.Sprintf("n%d", i), Name: fmt.Sprintf("step %d", i), Phase: "RUNNING"}
	}
	var final RunEvent
	for k := 0; k < updates; k++ {
		i := k % nodes
		state[i].Phase = "SUCCEEDED"
		state[i].Message = fmt.Sprintf("update %d", k)
		final = RunEvent{ID: run.ID, WorkflowID: run.WorkflowID, Phase: "RUNNING", Nodes: append([]runNode(nil), state...)}
		if k == updates-1 {
			final.Phase = "SUCCEEDED"
		}
		hub.fanOut(run.OwnerID, final)
	}
	time.Sleep(4 * runFrameInterval)

	mu.Lock()
	defer mu.Unlock()
	if len(got) == 0 {
		t.Fatalf("%d updates delivered no frames at all", updates)
	}
	if len(got) >= updates {
		t.Fatalf("%d updates cost %d frames, so nothing was coalesced and every watching browser paid for all of them", updates, len(got))
	}
	last := got[len(got)-1]
	if last.Phase != "SUCCEEDED" {
		t.Fatalf("the last frame says %s: the terminal update was dropped rather than coalesced, which leaves the viewer stuck", last.Phase)
	}
	if len(last.Nodes) != nodes {
		t.Fatalf("the last frame carries %d nodes, want %d", len(last.Nodes), nodes)
	}
	for i, want := range final.Nodes {
		if got := last.Nodes[i]; got.ID != want.ID || got.Phase != want.Phase || got.Message != want.Message {
			t.Fatalf("node %s arrived as %s/%q, want %s/%q: coalescing lost that node's last state",
				want.ID, got.Phase, got.Message, want.Phase, want.Message)
		}
	}
}
