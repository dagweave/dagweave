// The write side and the read side against one Loki, because each alone only
// proves what it sent. A connector's cluster stamps its own pod labels, so the
// batch that arrives at ingest can claim any workflow and any owner it likes;
// what it cannot claim is the tenant, which comes from the connector row the
// assertion authenticated. Bytes pushed by team-b's connector are readable by
// team-b and invisible to team-a, however the batch is labelled. Naming the tenant
// from a pod label would fail here.

package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// partitionedLoki is a Loki that keeps tenants apart the way auth_enabled does:
// every write is filed under the X-Scope-OrgID it arrived with, and a read only
// ever sees its own tenant's lines. Every matcher in the selector has to hold,
// and one naming an empty value matches an absent label, as in LogQL.
type partitionedLoki struct {
	mu    sync.Mutex
	lines map[string][]lokiLine
}

type lokiLine struct {
	labels map[string]string
	text   string
}

// lokiMatcher is one label="value" pair of a stream selector.
var lokiMatcher = regexp.MustCompile(`(\w+)="((?:[^"\\]|\\.)*)"`)

// matches reports whether every matcher in selector holds for labels.
func (l lokiLine) matches(selector string) bool {
	for _, m := range lokiMatcher.FindAllStringSubmatch(selector, -1) {
		if l.labels[m[1]] != strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(m[2]) {
			return false
		}
	}
	return true
}

func newPartitionedLoki(t *testing.T) (*partitionedLoki, string) {
	t.Helper()
	f := &partitionedLoki{lines: map[string][]lokiLine{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /loki/api/v1/push", f.push)
	mux.HandleFunc("GET /loki/api/v1/query_range", f.query)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *partitionedLoki) push(w http.ResponseWriter, r *http.Request) {
	var batch struct {
		Streams []struct {
			Stream map[string]string `json:"stream"`
			Values [][2]string       `json:"values"`
		} `json:"streams"`
	}
	if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	org := r.Header.Get("X-Scope-OrgID")
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, st := range batch.Streams {
		for _, v := range st.Values {
			f.lines[org] = append(f.lines[org], lokiLine{labels: st.Stream, text: v[1]})
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *partitionedLoki) query(w http.ResponseWriter, r *http.Request) {
	selector := r.URL.Query().Get("query")
	var values [][2]string
	f.mu.Lock()
	for i, l := range f.lines[r.Header.Get("X-Scope-OrgID")] {
		if l.matches(selector) {
			values = append(values, [2]string{fmt.Sprintf("17000000000000000%02d", i), l.text})
		}
	}
	f.mu.Unlock()

	result := []any{}
	if len(values) > 0 {
		result = append(result, map[string]any{"stream": map[string]string{}, "values": values})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "success",
		"data":   map[string]any{"resultType": "streams", "result": result},
	})
}

// stored is how many lines a tenant holds.
func (f *partitionedLoki) stored(tenant string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.lines[tenant])
}

// TestForgedPodLabelsCannotReachAnotherTeamsLogs is the end-to-end form of the
// tenant question. A pod in team-b's cluster stamps dagweave.io/owner-id with
// team-a and dagweave.io/workflow-id with a workflow id team-a also has a run
// for; Vector ships it, so the batch reaches ingest naming team-a in its header
// and in its stream labels. It must land in team-b, be readable by team-b, and be
// invisible in team-a's log view.
func TestForgedPodLabelsCannotReachAnotherTeamsLogs(t *testing.T) {
	loki, lokiURL := newPartitionedLoki(t)

	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(),
		LogIngest: NewLokiIngest(lokiURL, st), LogSource: NewLokiLogSource(lokiURL)}
	app := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, s.Dispatcher, nil)))
	defer app.Close()

	// The same workflow id on both sides, which is what a forged label gives the attacker.
	runA := seedRun(t, st, "team-a", "wf-1", "n1", "SUCCEEDED", "", nil)
	runB := seedRun(t, st, "team-b", "wf-1", "n1", "SUCCEEDED", "", nil)

	id, key := connectorFor(t, st, "team-b")
	const forged = "line from a pod that stamped team-a on itself"
	batch := fmt.Sprintf(`{"streams":[{"stream":{"workflow":"wf-1","node":"n1","container":"main","owner":"team-a"},`+
		`"values":[["1700000000000000001",%q]]}]}`, forged)
	resp := push(t, app.URL+"/api/logs/push",
		"Bearer "+signAssertion(t, key, id, logIngestAudience, time.Now().Add(time.Minute)),
		"team-a", batch)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("the push was answered %d, want 204", resp.StatusCode)
	}

	if n := loki.stored("team-a"); n != 0 {
		t.Fatalf("loki holds %d lines for team-a; a batch that named team-a in its header and its labels was filed under it, "+
			"so the pushing cluster still chooses the tenant", n)
	}
	if n := loki.stored("team-b"); n != 1 {
		t.Fatalf("loki holds %d lines for team-b, want 1: the tenant is the pushing connector's own team", n)
	}

	// team-a's own run, same workflow id, same node: the forged line must not surface here.
	wA := httptest.NewRecorder()
	s.getNodeLogs(wA, logReqAs("team-a", runA, "n1", ""))
	if wA.Code != http.StatusOK {
		t.Fatalf("team-a reading its own run: status %d, want 200; body=%s", wA.Code, wA.Body.String())
	}
	var resA LogResult
	if err := json.Unmarshal(wA.Body.Bytes(), &resA); err != nil {
		t.Fatalf("decode team-a result: %v", err)
	}
	if resA.Kind == LogResultContent || strings.Contains(resA.Content, forged) {
		t.Fatalf("team-a's log view returned %q (kind %s); another team's cluster wrote into it", resA.Content, resA.Kind)
	}

	// And the bytes are not lost: they are team-b's, so team-b reads them back.
	wB := httptest.NewRecorder()
	s.getNodeLogs(wB, logReqAs("team-b", runB, "n1", ""))
	if wB.Code != http.StatusOK {
		t.Fatalf("team-b reading its own run: status %d, want 200; body=%s", wB.Code, wB.Body.String())
	}
	var resB LogResult
	if err := json.Unmarshal(wB.Body.Bytes(), &resB); err != nil {
		t.Fatalf("decode team-b result: %v", err)
	}
	if resB.Kind != LogResultContent || resB.Content != forged {
		t.Fatalf("team-b's log view returned %+v, want the line its own connector pushed; "+
			"without this the team-a check above passes on a read path that returns nothing to anyone", resB)
	}
}
