// What a large Argo fan-out costs on the server side of the run view: the SSE
// frame that carries every node, and the per-node log read that reloads the run
// to answer. Numbers come off a real socket against a real mux, not from
// proto.Size or a hand-count, and the node fixture is synthetic.
// Re-run: go test ./api -run TestFanOut -v
package api

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// The sizes the report quotes. 2000 is where the issue starts.
var fanOutSizes = []int{500, 2000, 5000, 10000}

// Every timing below is the median of this many runs; one sample is not a measurement.
const fanOutReps = 5

// fanOutNodes builds N node statuses shaped like an Argo withItems expansion:
// one parent DAG task plus N-1 children named parent(i:item-i). Phases mix
// finished and running the way a fan-out mid-flight does, and two thirds carry
// the container-start timestamp the timeline splits queue from work on.
func fanOutNodes(n int) []runNode {
	base := time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)
	out := make([]runNode, 0, n)
	out = append(out, runNode{
		ID:        "big-fanout-3160451575",
		Name:      "fan-out",
		Phase:     "RUNNING",
		StartedAt: &base,
	})
	for i := 1; i < n; i++ {
		started := base.Add(time.Duration(i%97) * time.Second)
		containerStarted := started.Add(4 * time.Second)
		finished := started.Add(time.Duration(30+i%180) * time.Second)
		node := runNode{
			// Argo node ids are the workflow name and a hash of the node's path.
			ID:        fmt.Sprintf("big-fanout-%010d", 1000000000+i*7919),
			Name:      fmt.Sprintf("fan-out(%d:item-%d)", i-1, i-1),
			Phase:     "SUCCEEDED",
			StartedAt: &started,
		}
		switch i % 10 {
		case 7, 8:
			node.Phase = "RUNNING"
			node.ContainerStartedAt = &containerStarted
		case 9:
			node.Phase = "PENDING"
			node.StartedAt = nil
		default:
			node.ContainerStartedAt = &containerStarted
			node.FinishedAt = &finished
		}
		if i%250 == 0 {
			node.Phase = "FAILED"
			node.FinishedAt = &finished
			node.Message = "Error (exit code 1)"
		}
		out = append(out, node)
	}
	return out
}

// fanOutLogRefs is the log-pointer list the artifact source scans, one per node.
func fanOutLogRefs(nodes []runNode) []runLog {
	out := make([]runLog, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, runLog{
			NodeID:   n.ID,
			Location: "s3://argo-artifacts/big-fanout/" + n.ID + "/main.log",
		})
	}
	return out
}

// fanOutRun stores one RUNNING run of n nodes and returns it with its node list.
// The store is the interface so the Postgres half of the measurement seeds the
// same fixture (fanout_postgres_integration_test.go).
func fanOutRun(t *testing.T, st store.RunStore, n int) (store.Run, []runNode) {
	t.Helper()
	nodes := fanOutNodes(n)
	nodesJSON, err := json.Marshal(nodes)
	if err != nil {
		t.Fatalf("marshal nodes: %v", err)
	}
	logsJSON, err := json.Marshal(fanOutLogRefs(nodes))
	if err != nil {
		t.Fatalf("marshal logs: %v", err)
	}
	started := time.Now().Add(-10 * time.Minute)
	id, err := st.CreateRun(store.Run{
		WorkflowID: "wf-fanout",
		Phase:      "RUNNING",
		Progress:   fmt.Sprintf("%d/%d", n/2, n),
		Nodes:      nodesJSON,
		Logs:       logsJSON,
		StartedAt:  &started,
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run, err := st.GetRun(id, "")
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	return run, nodes
}

// median of the samples, which is what every table below reports.
func median(ds []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), ds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

// repeat times f fanOutReps times and returns the median, min and max.
func repeat(f func()) (med, lo, hi time.Duration) {
	ds := make([]time.Duration, fanOutReps)
	for i := range ds {
		start := time.Now()
		f()
		ds[i] = time.Since(start)
	}
	sorted := append([]time.Duration(nil), ds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return median(ds), sorted[0], sorted[len(sorted)-1]
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1fms", float64(d.Microseconds())/1000) }

// spread prints the median with the range behind it, so a quoted number carries its own noise.
func spread(med, lo, hi time.Duration) string {
	return fmt.Sprintf("%s (%s-%s)", ms(med), ms(lo), ms(hi))
}

// TestFanOutFrameCost measures what one SSE frame costs the server: decoding the
// stored node blob onto the frame, then marshalling the frame for the wire. Both
// happen per published frame, and the marshal happens again per extra replica.
func TestFanOutFrameCost(t *testing.T) {
	t.Log("nodes | stored JSON | frame bytes | newRunEvent | marshal | build+marshal")
	for _, n := range fanOutSizes {
		st := store.NewMemory()
		run, _ := fanOutRun(t, st, n)
		hub := NewRunEvents()

		var frame []byte
		buildMed, _, _ := repeat(func() { _ = hub.newRunEvent(st, run) })
		med, lo, hi := repeat(func() {
			ev := hub.newRunEvent(st, run)
			b, err := json.Marshal(ev)
			if err != nil {
				t.Fatalf("marshal frame: %v", err)
			}
			frame = b
		})
		if len(frame) == 0 {
			t.Fatalf("n=%d: empty frame", n)
		}
		t.Logf("%5d | %9d B | %9d B | %11s | %7s | %s",
			n, len(run.Nodes), len(frame), ms(buildMed), ms(med-buildMed), spread(med, lo, hi))
	}
}

// TestFanOutSSEOverASocket measures the endpoint the browser actually opens: what
// the initial frame costs a subscriber on connect, uncompressed and gzipped, and
// then what ten published updates in a burst cost, since a stream sends at most
// one frame per run per runFrameInterval. Byte counts are taken under the
// compressor, off the socket, so the gzip column is what a real client is sent.
func TestFanOutSSEOverASocket(t *testing.T) {
	const burst = 10
	t.Log("nodes | first frame | uncompressed | gzipped | ratio | 10 updates cost | in frames")
	for _, n := range fanOutSizes {
		st := store.NewMemory()
		run, _ := fanOutRun(t, st, n)
		hub := NewRunEvents()
		srv := httptest.NewServer((&Server{Store: store.NewMemory(), Runs: st, Dispatcher: NewDispatcher(), Events: hub}).Handler())

		var plainBytes, gzBytes, burstBytes, burstFrames int64
		var firstMed time.Duration
		func() {
			defer srv.Close()
			url := srv.URL + "/api/runs/" + run.ID + "/events"

			// Identity is both the old measurement and the client that asks for no encoding.
			firstMed, _, _ = repeat(func() {
				resp, br, _ := openSSE(t, url, "identity")
				defer resp.Body.Close()
				if enc := resp.Header.Get("Content-Encoding"); enc != "" {
					t.Fatalf("Content-Encoding %q for a client that did not ask for one", enc)
				}
				n, err := readSSEFrame(br)
				if err != nil {
					t.Fatalf("read frame: %v", err)
				}
				plainBytes = int64(n)
			})

			resp, br, wire := openSSE(t, url, "gzip")
			defer resp.Body.Close()
			if enc := resp.Header.Get("Content-Encoding"); enc != "gzip" {
				t.Fatalf("Content-Encoding %q, want gzip", enc)
			}
			if _, err := readSSEFrame(br); err != nil {
				t.Fatalf("read gzipped frame: %v", err)
			}
			gzBytes = wire.Load()

			// Prebuilt, so this is what the stream does with ten updates and not what reporting them costs.
			ev := hub.newRunEvent(st, run)
			frames := countSSEFrames(br)
			for i := 0; i < burst; i++ {
				hub.fanOut(run.OwnerID, ev)
			}
			time.Sleep(4 * runFrameInterval)
			burstFrames, burstBytes = frames.Load(), wire.Load()-gzBytes
		}()

		t.Logf("%5d | %11s | %10d B | %7d B | %4.1fx | %11d B | %d for %d updates",
			n, ms(firstMed), plainBytes, gzBytes, float64(plainBytes)/float64(gzBytes), burstBytes, burstFrames, burst)
	}
}

// TestFanOutWorkflowStreamCost measures the other socket a fan-out's status report
// goes down: the list-level stream the Executions view opens. That view reads a run's
// phase and its times and nothing else, so the cost this table has to show is a frame
// that does not grow with the fan-out.
func TestFanOutWorkflowStreamCost(t *testing.T) {
	t.Log("nodes | workflow frame | gzipped")
	var smallest, largest int64
	for _, n := range fanOutSizes {
		st := store.NewMemory()
		run, _ := fanOutRun(t, st, n)
		plain, _ := wfStreamFrameBytes(t, st, run, "identity")
		_, gz := wfStreamFrameBytes(t, st, run, "gzip")

		if smallest == 0 || plain < smallest {
			smallest = plain
		}
		if plain > largest {
			largest = plain
		}
		t.Logf("%5d | %12d B | %5d B", n, plain, gz)
	}
	if largest > 2*smallest {
		t.Errorf("the list-level frame ran from %d B to %d B across %v nodes, so it is carrying the fan-out again", smallest, largest, fanOutSizes)
	}
}

// wfStreamFrameBytes serves one run on a fresh hub, opens the list-level stream with
// the encoding named and publishes a frame once the handler has subscribed. The
// wait is not optional: that stream sends nothing on connect, so a reader opening it
// blocks on the response headers until something is published, and a publish that
// beats the subscribe goes into an empty room. Returns the frame's own length and
// what it cost on the socket, which for a compressed stream is the only place the
// second number can be read.
func wfStreamFrameBytes(t *testing.T, runs *store.Memory, run store.Run, encoding string) (frame int64, wire int64) {
	t.Helper()
	wfs := store.NewMemory()
	wfID, err := wfs.Create(json.RawMessage(`{"name":"fan-out"}`), "fan-out", "", "")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	hub := NewRunEvents()
	srv := httptest.NewServer((&Server{Store: wfs, Runs: runs, Dispatcher: NewDispatcher(), Events: hub}).Handler())
	defer srv.Close()

	ev := hub.newRunEvent(runs, run)
	ev.WorkflowID = wfID
	go func() {
		for !wfSubscribed(hub, wfID, run.OwnerID) {
			time.Sleep(time.Millisecond)
		}
		hub.fanOut(run.OwnerID, ev)
	}()

	resp, br, counter := openSSE(t, srv.URL+"/api/workflows/"+wfID+"/runs/events", encoding)
	defer resp.Body.Close()
	n, err := readSSEFrame(br)
	if err != nil {
		t.Fatalf("read %s frame: %v", encoding, err)
	}
	return int64(n), counter.Load()
}

// openSSE opens the stream with the encoding named, which the caller has to do by
// hand: Go's transport asks for gzip on its own and then decompresses behind the
// caller's back, and a byte count taken there is not the one on the wire. The
// counter it returns sits under the decompressor and holds what the socket carried.
func openSSE(t *testing.T, url, encoding string) (*http.Response, *bufio.Reader, *atomic.Int64) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Accept-Encoding", encoding)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET events: %v", err)
	}
	// Closed before failing: httptest.Server.Close waits on a live stream forever, and a hang reads as a broken test rather than a broken server.
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		resp.Body.Close()
		t.Fatalf("content type %q, want text/event-stream", ct)
	}
	wire := &countingReader{r: resp.Body}
	// Decoded by what the reply says, not by what was asked for, so the caller's own assertion is what reports a server that ignored the request.
	if resp.Header.Get("Content-Encoding") != "gzip" {
		return resp, bufio.NewReaderSize(wire, 1<<16), &wire.n
	}
	zr, err := gzip.NewReader(wire)
	if err != nil {
		resp.Body.Close()
		t.Fatalf("gzip reader: %v", err)
	}
	return resp, bufio.NewReaderSize(zr, 1<<16), &wire.n
}

// countingReader counts what came off the socket, which for a compressed stream is
// the only place the byte cost can be read.
type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// countSSEFrames reads the stream in the background and counts frames. A coalescing
// stream answers ten updates with fewer than ten frames, so waiting for a fixed
// count would hang; the caller waits a known time and reads the counter.
func countSSEFrames(br *bufio.Reader) *atomic.Int64 {
	frames := &atomic.Int64{}
	go func() {
		for {
			if _, err := readSSEFrame(br); err != nil {
				return
			}
			frames.Add(1)
		}
	}()
	return frames
}

// readSSEFrame consumes one "event: run" frame and returns its byte length.
func readSSEFrame(br *bufio.Reader) (int, error) {
	total := 0
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return total, err
		}
		total += len(line)
		if line == "\n" {
			return total, nil
		}
		if strings.HasPrefix(line, "data: ") && len(line) < 8 {
			return total, errors.New("empty data line")
		}
	}
}

// TestFanOutRunDetailAndLogs measures the two plain GETs the run detail makes:
// the run itself, which the browser parses in full, and one node's logs, which
// reloads the whole run to answer. The log read is timed against the LAST node
// so the scan it does is the full one.
func TestFanOutRunDetailAndLogs(t *testing.T) {
	t.Log("nodes | GET run | run bytes | GET one node's logs")
	for _, n := range fanOutSizes {
		st := store.NewMemory()
		run, nodes := fanOutRun(t, st, n)
		srv := httptest.NewServer((&Server{Store: store.NewMemory(), Runs: st, Dispatcher: NewDispatcher()}).Handler())

		var detailBytes int
		detailMed, detailLo, detailHi := repeat(func() {
			detailBytes = getBytes(t, srv.URL+"/api/runs/"+run.ID)
		})
		last := nodes[len(nodes)-1].ID
		logMed, logLo, logHi := repeat(func() {
			getBytes(t, srv.URL+"/api/runs/"+run.ID+"/nodes/"+last+"/logs")
		})
		srv.Close()

		t.Logf("%5d | %22s | %7d B | %s",
			n, spread(detailMed, detailLo, detailHi), detailBytes, spread(logMed, logLo, logHi))
	}
}

// TestFanOutCanvasIRCeiling measures the other half of the canvas question: an
// authored graph is POSTed to /api/compile on every edit, and maxBody caps that
// request, so somewhere above four thousand nodes the compile stops working.
// What it says when it stops is api/body_limit_test.go's, not this test's.
func TestFanOutCanvasIRCeiling(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	t.Logf("maxBody is %d B", maxBody)
	t.Log("nodes | IR bytes | POST /api/compile | latency")
	// The last two bracket the cliff, where the answer is a status and not a time.
	for _, c := range []struct {
		n     int
		timed bool
	}{{500, true}, {2000, true}, {4300, false}, {4400, false}} {
		ir := canvasIR(c.n)
		var status int
		var body string
		post := func() {
			resp, err := http.Post(srv.URL+"/api/compile", "application/json", strings.NewReader(ir))
			if err != nil {
				t.Fatalf("POST compile: %v", err)
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			status, body = resp.StatusCode, strings.TrimSpace(string(b))
		}
		latency := "not timed"
		if c.timed {
			med, _, _ := repeat(post)
			latency = ms(med)
		} else {
			post()
		}
		note := "ok"
		if status != http.StatusOK {
			note = fmt.Sprintf("%d %s", status, firstLine(body))
		}
		t.Logf("%5d | %8d B | %-44s | %s", c.n, len(ir), note, latency)
		if len(ir) > maxBody && status == http.StatusOK {
			t.Errorf("a %d-byte IR compiled, and maxBody is %d; the canvas ceiling moved", len(ir), maxBody)
		}
		if len(ir) < maxBody && status != http.StatusOK {
			t.Errorf("a %d-byte IR under maxBody was refused: %s", len(ir), firstLine(body))
		}
	}
}

// canvasIR is the IR a canvas of n run-script nodes sends, one fan-out edge each.
func canvasIR(n int) string {
	var b strings.Builder
	b.WriteString(`{"name":"fan-out","nodes":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"n%d","typeId":"run-script","name":"step %d",`+
			`"config":{"language":"bash","source":"echo %d"},"position":{"x":%d,"y":%d}}`,
			i, i, i, (i%40)*320, (i/40)*180)
	}
	b.WriteString(`],"edges":[`)
	for i := 1; i < n; i++ {
		if i > 1 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"e%d","kind":"data","from":{"nodeId":"n0","port":"repo"},`+
			`"to":{"nodeId":"n%d","port":"repo"}}`, i, i)
	}
	b.WriteString(`]}`)
	return b.String()
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

// getBytes does one GET, insists on 200, and returns the body length.
func getBytes(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", url, resp.StatusCode, body)
	}
	return len(body)
}
