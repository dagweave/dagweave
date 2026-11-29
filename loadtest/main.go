// Command loadtest is a dependency-free (stdlib-only) load generator for the
// dagweave API's hot read/compute paths. It is a fixed baseline to re-run as the
// corpus and feature set grow, not a micro-benchmark of any one path.
//
// It drives, round-robin across N concurrent workers for a fixed duration:
//   - GET  /api/workflows            (list; full)
//   - GET  /api/workflows?limit=50   (list; first page, exercises pagination)
//   - GET  /api/runs                 (owner run list)
//   - POST /api/compile              (compile a small IR to Argo YAML)
//   - POST /api/decompile            (decompile a small WorkflowTemplate to IR)
//   - POST /api/workflows/{id}/run   (run dispatch, only when -workflow-id and
//     -connector-id are set; otherwise skipped)
//
// It requires no external services to *compile*: it is a plain HTTP client, so
// `go build ./...` and `go vet ./...` cover it with the rest of the tree. To
// *run* it, point -base at a running dagweave API (the auth-off default server
// needs no credentials; pass -cookie "session=..." for an authed one).
//
// Usage:
//
//	go run ./loadtest -base http://localhost:8080 -duration 15s -concurrency 8
//	go run ./loadtest -base http://localhost:8080 \
//	    -workflow-id abc123 -connector-id def456 -namespace argo   # + run dispatch
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"
)

// sampleIR is a minimal valid graph IR (one run-script node) posted to
// /api/compile. run-script is a core node type, so this compiles on any build.
const sampleIR = `{
  "name": "loadtest",
  "nodes": [
    {"id": "n1", "typeId": "run-script",
     "config": {"language": "bash", "source": "echo hello from loadtest"},
     "position": {"x": 0, "y": 0}}
  ],
  "edges": []
}`

// sampleWFT is a minimal Argo WorkflowTemplate posted to /api/decompile.
const sampleWFT = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: loadtest-echo
spec:
  entrypoint: main
  templates:
  - name: main
    container:
      image: alpine:3.20
      command: [echo]
      args: ["hello from loadtest"]
`

// call is one endpoint the harness hits: a label for reporting plus how to build
// the request. body is nil for GETs.
type call struct {
	name   string
	method string
	path   string
	body   string
}

// result accumulates one endpoint's outcomes across all workers.
type result struct {
	latencies []time.Duration
	errors    int // transport failures + non-2xx responses
}

func main() {
	base := flag.String("base", "http://localhost:8080", "base URL of the dagweave API")
	duration := flag.Duration("duration", 15*time.Second, "total run duration")
	concurrency := flag.Int("concurrency", 8, "number of concurrent workers")
	cookie := flag.String("cookie", "", "optional Cookie header value (for an auth-enabled server)")
	workflowID := flag.String("workflow-id", "", "if set (with -connector-id), also load POST /api/workflows/{id}/run")
	connectorID := flag.String("connector-id", "", "connector id for run dispatch")
	namespace := flag.String("namespace", "argo", "namespace for run dispatch")
	flag.Parse()

	calls := []call{
		{"GET /api/workflows", http.MethodGet, "/api/workflows", ""},
		{"GET /api/workflows?limit=50", http.MethodGet, "/api/workflows?limit=50", ""},
		{"GET /api/runs", http.MethodGet, "/api/runs", ""},
		{"POST /api/compile", http.MethodPost, "/api/compile", sampleIR},
		{"POST /api/decompile", http.MethodPost, "/api/decompile", sampleWFT},
	}
	if *workflowID != "" && *connectorID != "" {
		calls = append(calls, call{
			"POST /api/workflows/{id}/run", http.MethodPost,
			"/api/workflows/" + *workflowID + "/run",
			fmt.Sprintf(`{"connectorId":%q,"namespace":%q}`, *connectorID, *namespace),
		})
	}

	fmt.Printf("dagweave loadtest: base=%s duration=%s concurrency=%d endpoints=%d\n\n",
		*base, *duration, *concurrency, len(calls))

	ctx, cancel := context.WithTimeout(context.Background(), *duration)
	defer cancel()

	client := &http.Client{Timeout: 30 * time.Second}
	var wg sync.WaitGroup
	partials := make([]map[string]*result, *concurrency)

	start := time.Now()
	for w := 0; w < *concurrency; w++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			partials[idx] = worker(ctx, client, *base, *cookie, calls)
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)

	report(mergeResults(partials, calls), elapsed)
}

// worker loops over the call set round-robin until ctx expires, timing each
// request. It returns this worker's per-endpoint results.
func worker(ctx context.Context, client *http.Client, base, cookie string, calls []call) map[string]*result {
	out := make(map[string]*result, len(calls))
	for _, c := range calls {
		out[c.name] = &result{}
	}
	for i := 0; ; i++ {
		if ctx.Err() != nil {
			return out
		}
		c := calls[i%len(calls)]
		res := out[c.name]

		var bodyReader io.Reader
		if c.body != "" {
			bodyReader = bytes.NewBufferString(c.body)
		}
		req, err := http.NewRequestWithContext(ctx, c.method, base+c.path, bodyReader)
		if err != nil {
			res.errors++
			continue
		}
		if c.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}

		t0 := time.Now()
		resp, err := client.Do(req)
		lat := time.Since(t0)
		if err != nil {
			// A cancelled context at deadline is a clean stop, not a failure.
			if ctx.Err() != nil {
				return out
			}
			res.errors++
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		res.latencies = append(res.latencies, lat)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			res.errors++
		}
	}
}

// mergeResults folds every worker's partial map into one per-endpoint result,
// preserving the call order for stable reporting.
func mergeResults(partials []map[string]*result, calls []call) map[string]*result {
	merged := make(map[string]*result, len(calls))
	for _, c := range calls {
		merged[c.name] = &result{}
	}
	for _, p := range partials {
		for name, r := range p {
			m := merged[name]
			m.latencies = append(m.latencies, r.latencies...)
			m.errors += r.errors
		}
	}
	return merged
}

// report prints a per-endpoint table: request count, error count, throughput,
// and latency min/avg/p50/p95/max.
func report(merged map[string]*result, elapsed time.Duration) {
	fmt.Printf("ran for %s\n\n", elapsed.Round(time.Millisecond))
	fmt.Printf("%-32s %8s %7s %9s %8s %8s %8s %8s %8s\n",
		"endpoint", "reqs", "errors", "req/s", "min", "avg", "p50", "p95", "max")
	fmt.Println(dashes(113))

	// Stable order: sort endpoint names so successive runs line up.
	names := make([]string, 0, len(merged))
	for name := range merged {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		r := merged[name]
		n := len(r.latencies)
		rps := 0.0
		if elapsed > 0 {
			rps = float64(n) / elapsed.Seconds()
		}
		mn, avg, p50, p95, mx := stats(r.latencies)
		fmt.Printf("%-32s %8d %7d %9.1f %8s %8s %8s %8s %8s\n",
			name, n, r.errors, rps,
			ms(mn), ms(avg), ms(p50), ms(p95), ms(mx))
	}
}

// stats returns min, mean, p50, p95 and max of a latency sample. An empty sample
// yields all zeros.
func stats(lats []time.Duration) (mn, avg, p50, p95, mx time.Duration) {
	if len(lats) == 0 {
		return 0, 0, 0, 0, 0
	}
	sorted := make([]time.Duration, len(lats))
	copy(sorted, lats)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var total time.Duration
	for _, d := range sorted {
		total += d
	}
	return sorted[0],
		total / time.Duration(len(sorted)),
		percentile(sorted, 0.50),
		percentile(sorted, 0.95),
		sorted[len(sorted)-1]
}

// percentile returns the p-quantile (nearest-rank) of an already-sorted sample.
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(p * float64(len(sorted)))
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond)) }

func dashes(n int) string { return string(bytes.Repeat([]byte("-"), n)) }
