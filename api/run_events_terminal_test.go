// The frame that says a run finished, against a watcher whose socket has stalled.
// A run's last frame is the one nothing supersedes, so a hub that discards what a
// burst will not fit leaves the browser on RUNNING with no error to start its poll
// fallback. The stall is a gate on the server's socket writes, as with a reader
// that has stopped reading; the handler, hub, burst and SSE socket are real.
package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// gatedListener hands out connections whose writes the test holds.
type gatedListener struct {
	net.Listener
	release <-chan struct{}
	blocked chan struct{}
	once    *sync.Once
}

func (l gatedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &gatedConn{Conn: c, release: l.release, blocked: l.blocked, once: l.once}, nil
}

// gatedConn is one such connection.
type gatedConn struct {
	net.Conn
	release <-chan struct{}
	blocked chan struct{}
	once    *sync.Once
}

// Write reports that the stream has reached the socket and then waits, which is
// where a slow reader leaves the goroutine that serves it.
func (c *gatedConn) Write(p []byte) (int, error) {
	c.once.Do(func() { close(c.blocked) })
	<-c.release
	return c.Conn.Write(p)
}

// stalledRunWatcher serves one RUNNING fan-out run over a held socket and opens the
// run's SSE stream against it. It returns once the handler is inside a socket
// write, after it has subscribed and before it has read one frame, so everything
// published until release piles up behind that one watcher. The frames channel
// carries what the client parses off the wire once released. Teardown cancels the
// request before releasing the gate, because a handler parked in Write only learns
// the client is gone when a write reaches a closed socket.
func stalledRunWatcher(t *testing.T, nodes int) (*RunEvents, *store.Memory, store.Run, func(), <-chan RunEvent) {
	t.Helper()
	runs := store.NewMemory()
	run, _ := fanOutRun(t, runs, nodes)
	hub := NewRunEvents()

	rel, blocked := make(chan struct{}), make(chan struct{})
	srv := httptest.NewUnstartedServer((&Server{Store: store.NewMemory(), Runs: runs, Dispatcher: NewDispatcher(), Events: hub}).Handler())
	srv.Listener = gatedListener{Listener: srv.Listener, release: rel, blocked: blocked, once: &sync.Once{}}
	srv.Start()
	t.Cleanup(srv.Close)

	var once sync.Once
	release := func() { once.Do(func() { close(rel) }) }
	t.Cleanup(release)

	ctx, cancelReq := context.WithCancel(context.Background())
	t.Cleanup(cancelReq)

	frames := make(chan RunEvent, 512)
	go func() {
		defer close(frames)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/runs/"+run.ID+"/events", nil)
		if err != nil {
			return
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := (&http.Client{}).Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		br := bufio.NewReaderSize(resp.Body, 1<<16)
		for {
			data, err := readRunFrameData(br)
			if err != nil {
				return
			}
			var ev RunEvent
			if json.Unmarshal(data, &ev) != nil {
				return
			}
			frames <- ev
		}
	}()

	select {
	case <-blocked:
	case <-time.After(10 * time.Second):
		t.Fatal("the stream never reached a socket write, so nothing is stalled and the burst would not queue behind anything")
	}
	return hub, runs, run, release, frames
}

// terminalWait is how long the client is given to see the run finish. A stream that
// is working answers inside one runFrameInterval.
const terminalWait = 5 * time.Second

// TestATerminalFrameSurvivesABurstThatOutrunsOneWatcher: one browser's socket
// stalls, the connector reports a burst ending in the update that says the run
// succeeded, and the browser then reads everything the server has for it. No later
// frame repeats the last one, so a hub that sheds load by discarding frames would
// discard the one that ends the run.
func TestATerminalFrameSurvivesABurstThatOutrunsOneWatcher(t *testing.T) {
	hub, runs, run, release, frames := stalledRunWatcher(t, 40)

	const burst = 40
	for i := 0; i < burst; i++ {
		run.Progress = fmt.Sprintf("%d/%d", i, burst)
		hub.PublishRun(runs, run)
	}
	finished := time.Now()
	run.Phase, run.Progress, run.FinishedAt = "SUCCEEDED", fmt.Sprintf("%d/%d", burst, burst), &finished
	hub.PublishRun(runs, run)

	release()

	var seen []string
	deadline := time.After(terminalWait)
	for {
		select {
		case ev, ok := <-frames:
			if !ok {
				t.Fatalf("the stream ended having reported %v: the run succeeded and the viewer was never told", seen)
			}
			seen = append(seen, ev.Phase)
			if ev.Phase == "SUCCEEDED" {
				if ev.FinishedAt == nil {
					t.Fatalf("the terminal frame carries no finish time: %+v", ev)
				}
				return
			}
		case <-deadline:
			t.Fatalf("%d updates ending in SUCCEEDED reached the watcher as %v and then stopped: no terminal frame, no stream error, so the page sits on RUNNING and its poll fallback never starts", burst+1, seen)
		}
	}
}

// TestAWatcherThatNeverReadsCannotWedgeThePublisher: the publisher runs inside the
// connector's status stream, so a send that waits on one browser stops every run
// that connector is reporting. The watcher here never reads a byte.
func TestAWatcherThatNeverReadsCannotWedgeThePublisher(t *testing.T) {
	hub, runs, run, release, _ := stalledRunWatcher(t, 40)
	defer release()

	const burst = 500
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < burst; i++ {
			run.Progress = fmt.Sprintf("%d/%d", i, burst)
			hub.PublishRun(runs, run)
		}
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%d publishes to a watcher that has read nothing did not finish: one stalled browser is holding up the connector's status stream, and every run on it", burst)
	}

	hub.mu.Lock()
	boxes := make([]*runMailbox, 0, len(hub.byRun[run.ID]))
	for m := range hub.byRun[run.ID] {
		boxes = append(boxes, m)
	}
	hub.mu.Unlock()
	pending := 0
	for _, m := range boxes {
		m.mu.Lock()
		pending += len(m.held)
		m.mu.Unlock()
	}
	// What a stalled watcher costs: one snapshot, not a bufferful of them.
	if len(boxes) != 1 || pending != 1 {
		t.Fatalf("%d watchers holding %d frames after %d publishes of one run, want one watcher holding one", len(boxes), pending, burst)
	}
}
