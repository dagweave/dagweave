// The log read takes two identifiers and the owner-scoped load checks only one of
// them. Every run of a workflow shares the `workflow` label the selector matches
// on, so the second identifier picks the run: naming a sibling run's node under a
// run id you may read must not return its lines. Both tests go through a Loki that
// answers per node, so a refusal here means the lines were reachable and are
// withheld, not that the fake had nothing to give.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// nodeLabelledLoki answers a query with the lines whose node the selector names,
// and keeps every selector it was sent so a test can say a read never got here.
type nodeLabelledLoki struct {
	url    string
	mu     sync.Mutex
	byNode map[string]string
	asked  []string
}

func newNodeLabelledLoki(t *testing.T, byNode map[string]string) *nodeLabelledLoki {
	t.Helper()
	f := &nodeLabelledLoki{byNode: byNode}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		selector := r.URL.Query().Get("query")
		f.mu.Lock()
		f.asked = append(f.asked, selector)
		var values [][2]string
		for node, text := range f.byNode {
			if strings.Contains(selector, `node="`+node+`"`) {
				values = append(values, [2]string{"1700000000000000001", text})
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
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

// selectors is every query the source has sent so far.
func (f *nodeLabelledLoki) selectors() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

// logsThroughMux asks the real route table for one node's logs, so a 404 here is
// the handler's and not an unmounted pattern's.
func logsThroughMux(h http.Handler, runID, nodeID string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/runs/"+runID+"/nodes/"+nodeID+"/logs", nil))
	return w
}

// decodeLogResult reads the endpoint's one response shape off a recorder.
func decodeLogResult(t *testing.T, w *httptest.ResponseRecorder) LogResult {
	t.Helper()
	var res LogResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	return res
}

// TestNodeLogsRefuseANodeOfAnotherRun is the cross-run isolation proof. Two runs
// of one workflow, both readable by the caller, so owner scoping and the selector's
// workflow matcher are both satisfied and the node id is the only thing left
// choosing which run's lines come back.
func TestNodeLogsRefuseANodeOfAnotherRun(t *testing.T) {
	const nodeA, nodeB = "wf-1-aaaa", "wf-1-bbbb"
	loki := newNodeLabelledLoki(t, map[string]string{
		nodeA: "the line run A produced",
		nodeB: "the line run B produced",
	})
	st := store.NewMemory()
	s := &Server{Store: st, Runs: st, Dispatcher: NewDispatcher(), LogSource: NewLokiLogSource(loki.url)}
	h := s.Handler()

	runA := seedRun(t, st, store.GlobalOwner, "wf-1", nodeA, "SUCCEEDED", "", nil)
	runB := seedRun(t, st, store.GlobalOwner, "wf-1", nodeB, "SUCCEEDED", "", nil)

	// Fatal and ahead of the refusal: without two runs whose lines differ, a 404 below says nothing.
	for _, tc := range []struct{ run, node, want string }{
		{runA, nodeA, "the line run A produced"},
		{runB, nodeB, "the line run B produced"},
	} {
		w := logsThroughMux(h, tc.run, tc.node)
		if w.Code != http.StatusOK {
			t.Fatalf("run %s reading its own node %s: status %d, want 200 (%s)", tc.run, tc.node, w.Code, w.Body)
		}
		if res := decodeLogResult(t, w); res.Kind != LogResultContent || res.Content != tc.want {
			t.Fatalf("run %s node %s returned %+v, want %q; with nothing to read the refusal below proves nothing",
				tc.run, tc.node, res, tc.want)
		}
	}

	before := len(loki.selectors())
	w := logsThroughMux(h, runA, nodeB)
	if w.Code != http.StatusNotFound {
		t.Fatalf("run A's log path naming run B's node: status %d, want 404 (%s); the node id is the caller's and "+
			"the run id is the only one the owner-scoped load checked", w.Code, w.Body)
	}
	if got := loki.selectors()[before:]; len(got) > 0 {
		t.Fatalf("the refused read still queried Loki with %q; the selector's workflow matcher is holding the "+
			"line rather than the check, which is the arrangement this fix exists to end", got)
	}
}

// TestNodeLogsCannotReachAnAdoptedRunsNode covers an adopted run. It belongs to
// whoever holds dispatch on the reporting connector and nobody else, and
// requireMaySeeRun refuses it on its own path, but it shares its owner and its
// workflow label with a run this caller may read, so without the node check its
// lines are one path segment away.
func TestNodeLogsCannotReachAnAdoptedRunsNode(t *testing.T) {
	const mine, theirs = "wf-1-mine", "wf-1-theirs"
	loki := newNodeLabelledLoki(t, map[string]string{theirs: "a line off the cluster nobody granted them"})
	st := store.NewMemory()
	s := &Server{Store: st, Runs: st, Connectors: st, Dispatcher: NewDispatcher(),
		LogSource: NewLokiLogSource(loki.url), Authz: checkerFor("u1", authz.RoleEditor)}

	dispatched := seedRun(t, st, "u1", "wf-1", mine, "SUCCEEDED", "", nil)
	nodes, err := json.Marshal([]runNode{{ID: theirs, Name: theirs, Phase: "SUCCEEDED"}})
	if err != nil {
		t.Fatalf("marshal nodes: %v", err)
	}
	adopted, err := st.CreateRun(store.Run{OwnerID: "u1", WorkflowID: "wf-1", Phase: "SUCCEEDED",
		Adopted: true, ConnectorID: "conn-1", Nodes: nodes})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// The gate this must not route around: an editor holding no dispatch grant cannot read the adopted run.
	wDirect := httptest.NewRecorder()
	s.getNodeLogs(wDirect, logReqAs("u1", adopted, theirs, ""))
	if wDirect.Code != http.StatusNotFound {
		t.Fatalf("an editor reading the adopted run head-on: status %d, want 404; the dispatch gate is not in "+
			"play, so the read below has nothing to route around", wDirect.Code)
	}

	// The way round it: the same node id, under the run id they are allowed to name.
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("u1", dispatched, theirs, ""))
	if w.Code != http.StatusNotFound {
		t.Fatalf("a dispatched run's log path naming the adopted run's node: status %d, want 404 (%s); this is "+
			"the adopted-run gate answered by naming a different run id", w.Code, w.Body)
	}
	if got := loki.selectors(); len(got) > 0 {
		t.Fatalf("Loki was queried %q for a node on a run the caller may not see", got)
	}

	// Last, so a failure above is never this: the caller can still read their own run's node.
	wMine := httptest.NewRecorder()
	s.getNodeLogs(wMine, logReqAs("u1", dispatched, mine, ""))
	if wMine.Code != http.StatusOK {
		t.Fatalf("the caller reading their own dispatched run's node: status %d, want 200 (%s); the refusals "+
			"above are then a caller who could read nothing at all", wMine.Code, wMine.Body)
	}
}
