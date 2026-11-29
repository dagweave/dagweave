// Step logs for runs Dagweave did not start, and the two empty reads the run view could leave loading. Adopted pods carry no dagweave labels, so they are filed under Argo's own name, namespace and node, and read back from there in the run owner's team only.
package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// seed files one line straight into a team, for reads that need no ingest in front.
func (f *partitionedLoki) seed(tenant string, labels map[string]string, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines[tenant] = append(f.lines[tenant], lokiLine{labels: labels, text: text})
}

const (
	argoName = "nightly-1727500000"
	argoNode = "nightly-1727500000-2345"
)

// adoptedRun stores a run the connector reported and nobody dispatched, the shape UpdateRunStatus adopts.
func adoptedRun(t *testing.T, st store.RunStore, owner, connectorID, phase string, finishedAt *time.Time) string {
	t.Helper()
	nodes, _ := json.Marshal([]runNode{{ID: argoNode, Name: "main", Phase: phase, FinishedAt: finishedAt}})
	id, err := st.CreateRun(store.Run{
		OwnerID: owner, ConnectorID: connectorID, Adopted: true,
		ArgoNamespace: "argo", ArgoName: argoName, ArgoUID: "uid-" + owner,
		Phase: phase, Nodes: nodes, FinishedAt: finishedAt,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return id
}

func readLogs(t *testing.T, s *Server, team, runID, nodeID, query string) LogResult {
	t.Helper()
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs(team, runID, nodeID, query))
	if w.Code != http.StatusOK {
		t.Fatalf("%s reading run %s node %s: status %d (%s)", team, runID, nodeID, w.Code, w.Body)
	}
	return decodeLogResult(t, w)
}

func TestAdoptedLokiSelector(t *testing.T) {
	if got := adoptedLokiSelector("argo", "nightly-1", "nightly-1-9", false); got !=
		`{workflow="",argo_workflow="nightly-1",namespace="argo",node="nightly-1-9",container="main"}` {
		t.Errorf("main-container selector = %s", got)
	}
	if got := adoptedLokiSelector("argo", "nightly-1", "nightly-1-9", true); got !=
		`{workflow="",argo_workflow="nightly-1",namespace="argo",node="nightly-1-9"}` {
		t.Errorf("all-containers selector = %s", got)
	}
	// Argo's name is the cluster's, so it is quoted like any other value.
	if got := adoptedLokiSelector("argo", `x",workflow="wf-1`, "n", true); !strings.Contains(got, `argo_workflow="x\",workflow=\"wf-1"`) {
		t.Errorf("an injected name escaped the quote: %s", got)
	}
	if _, ok := selectorFor(store.Run{}, "n", false); ok {
		t.Error("a run with neither a workflow id nor an Argo name got a selector; it would match every adopted stream with that node id")
	}
}

// Same Argo name, namespace and node in two teams, plus a dispatched stream sharing them: each adopted read gets its own line only.
func TestAdoptedRunLogsStayInTheReadersTenant(t *testing.T) {
	loki, lokiURL := newPartitionedLoki(t)
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(),
		LogIngest: NewLokiIngest(lokiURL, st), LogSource: NewLokiLogSource(lokiURL)}
	app := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, s.Dispatcher, nil)))
	defer app.Close()

	runs := map[string]string{}
	for _, team := range []string{"team-a", "team-b"} {
		id, key := connectorFor(t, st, team)
		runs[team] = adoptedRun(t, st, team, id, "SUCCEEDED", nil)
		batch := fmt.Sprintf(`{"streams":[{"stream":{"argo_workflow":%q,"namespace":"argo","node":%q,"container":"main"},`+
			`"values":[["1700000000000000001","%s adopted line"]]}]}`, argoName, argoNode, team)
		resp := push(t, app.URL+"/api/logs/push",
			"Bearer "+signAssertion(t, key, id, logIngestAudience, time.Now().Add(time.Minute)), "", batch)
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("%s push answered %d, want 204", team, resp.StatusCode)
		}
	}
	loki.seed("team-a", map[string]string{"workflow": "wf-1", "argo_workflow": argoName, "namespace": "argo",
		"node": argoNode, "container": "main"}, "team-a dispatched line")

	for team, want := range map[string]string{"team-a": "team-a adopted line", "team-b": "team-b adopted line"} {
		res := readLogs(t, s, team, runs[team], argoNode, "")
		if res.Kind != LogResultContent || res.Content != want {
			t.Errorf("%s reading its adopted run: %+v, want only %q", team, res, want)
		}
	}
}

// The tenant header is the run owner's, whatever the adopted selector says.
func TestAdoptedRunQueryIsTheOwnersTenant(t *testing.T) {
	loki := newFakeLoki(t)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(loki.server.URL)}
	runID := adoptedRun(t, st, "team-a", "", "SUCCEEDED", nil)

	res := readLogs(t, s, "team-a", runID, argoNode, "org=team-b&workflow=wf-1&namespace=other")
	if res.Kind != LogResultContent {
		t.Fatalf("result = %+v, want the canned content", res)
	}
	if want := `{workflow="",argo_workflow="nightly-1727500000",namespace="argo",node="nightly-1727500000-2345",container="main"}`; loki.gotQuery != want {
		t.Errorf("loki query = %s, want %s", loki.gotQuery, want)
	}
	if loki.gotOrg != "team-a" {
		t.Errorf("X-Scope-OrgID = %q, want the run owner team-a", loki.gotOrg)
	}
}

// A Workflow recreated under the same name shares one stream, so an adopted read stops at its own run's span.
func TestAdoptedRunQueryIsBoundedByTheRun(t *testing.T) {
	loki := newFakeLoki(t)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(loki.server.URL)}
	started := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	finished := started.Add(10 * time.Minute)
	nodes, _ := json.Marshal([]runNode{{ID: argoNode, Name: "main", Phase: "SUCCEEDED", FinishedAt: &finished}})
	runID, err := st.CreateRun(store.Run{
		OwnerID: "team-a", Adopted: true, ArgoNamespace: "argo", ArgoName: argoName, ArgoUID: "uid-a",
		Phase: "SUCCEEDED", Nodes: nodes, StartedAt: &started, FinishedAt: &finished,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	readLogs(t, s, "team-a", runID, argoNode, "")
	if want := strconv.FormatInt(started.Add(-adoptedLogSkew).UnixNano(), 10); loki.gotStart != want {
		t.Errorf("start = %s, want the run start less skew %s", loki.gotStart, want)
	}
	if want := strconv.FormatInt(finished.Add(adoptedLogSkew).UnixNano(), 10); loki.gotEnd != want {
		t.Errorf("end = %s, want the run finish plus skew %s", loki.gotEnd, want)
	}
}

// Silence about adoptedRunLogs means an older chart, so an empty adopted read is an answer and not lag.
func TestAdoptedRunOnAnOlderConnectorNamesTheChart(t *testing.T) {
	empty := newEmptyLoki(t)
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, LogSource: NewLokiLogSource(empty.URL)}
	if _, err := st.RecordLogBytes("team-a", monthStart(time.Now()), 10, time.Now()); err != nil {
		t.Fatalf("RecordLogBytes: %v", err)
	}
	connID, _ := connectorFor(t, st, "team-a")
	recent := time.Now().Add(-10 * time.Second)
	adopted := adoptedRun(t, st, "team-a", connID, "SUCCEEDED", &recent)

	res := readLogs(t, s, "team-a", adopted, argoNode, "")
	if res.Kind != LogResultNone || res.Reason != LogReasonConnectorUpgrade || !strings.Contains(res.Message, "chart 0.13.0") {
		t.Fatalf("adopted run on a connector that never reported adoptedRunLogs: %+v, want none, "+
			"connector-upgrade and the chart version", res)
	}
	if strings.Contains(res.Message, "—") {
		t.Errorf("message carries an em dash: %q", res.Message)
	}

	dispatched, err := st.CreateRun(store.Run{OwnerID: "team-a", ConnectorID: connID, WorkflowID: "wf-1",
		Phase: "SUCCEEDED", FinishedAt: &recent, Nodes: mustNodes(t, "n1", "SUCCEEDED", &recent)})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if res := readLogs(t, s, "team-a", dispatched, "n1", ""); res.Kind != LogResultCollecting || res.Reason != "" {
		t.Errorf("a run Dagweave started, same old connector: %+v, want plain collecting", res)
	}

	served := []store.ServedInstance{{ArgoInstanceID: "local", Namespace: "argo",
		Features: []store.FeatureState{{Name: "adoptedRunLogs", Enabled: true}}}}
	if err := st.TouchHeartbeat(connID, "v0.13.0", served, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	if res := readLogs(t, s, "team-a", adopted, argoNode, ""); res.Kind != LogResultCollecting || res.Reason != "" {
		t.Errorf("adopted run once the connector reports adoptedRunLogs: %+v, want plain collecting", res)
	}
}

// A finished step whose pod logged from wait but not main printed nothing; a running step is not judged yet.
func TestStepThatPrintedNothing(t *testing.T) {
	loki, lokiURL := newPartitionedLoki(t)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(lokiURL)}
	for _, n := range []string{"quiet-old", "quiet-new", "quiet-running"} {
		loki.seed("team-a", map[string]string{"workflow": "wf-1", "node": n, "container": "wait"},
			"level=info msg=\"sub-process exited\"")
	}

	old := time.Now().Add(-30 * time.Minute)
	res := readLogs(t, s, "team-a", seedRun(t, st, "team-a", "wf-1", "quiet-old", "SUCCEEDED", "", &old), "quiet-old", "")
	if res.Kind != LogResultNone || res.Reason != LogReasonPrintedNothing || res.Message != "This step printed nothing." {
		t.Errorf("long-finished step with only a wait stream: %+v, want none and printed-nothing", res)
	}

	recent := time.Now().Add(-10 * time.Second)
	res = readLogs(t, s, "team-a", seedRun(t, st, "team-a", "wf-1", "quiet-new", "SUCCEEDED", "", &recent), "quiet-new", "")
	if res.Kind != LogResultCollecting || res.Reason != LogReasonPrintedNothing {
		t.Errorf("just-finished step with only a wait stream: %+v, want collecting and printed-nothing", res)
	}

	started := time.Now().Add(-3 * time.Second)
	nodes, _ := json.Marshal([]runNode{{ID: "quiet-running", Name: "quiet-running", Phase: "RUNNING", StartedAt: &started}})
	running, err := st.CreateRun(store.Run{OwnerID: "team-a", WorkflowID: "wf-1", Phase: "RUNNING", Nodes: nodes})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if res := readLogs(t, s, "team-a", running, "quiet-running", ""); res.Reason != "" {
		t.Errorf("running step: %+v; main may still print, so it is not judged yet", res)
	}

	silent := seedRun(t, st, "team-a", "wf-1", "silent", "SUCCEEDED", "", &old)
	if res := readLogs(t, s, "team-a", silent, "silent", ""); res.Reason != "" || res.Kind != LogResultNone {
		t.Errorf("step with no stream at all: %+v; nothing arrived, so nothing says it printed nothing", res)
	}

	all := readLogs(t, s, "team-a", seedRun(t, st, "team-a", "wf-1", "quiet-old", "SUCCEEDED", "", &old), "quiet-old", "containers=all")
	if all.Kind != LogResultContent || !strings.Contains(all.Content, "sub-process exited") {
		t.Errorf("all containers of the quiet step: %+v, want the wait container's line", all)
	}
}

func mustNodes(t *testing.T, id, phase string, finishedAt *time.Time) json.RawMessage {
	t.Helper()
	b, err := json.Marshal([]runNode{{ID: id, Name: id, Phase: phase, FinishedAt: finishedAt}})
	if err != nil {
		t.Fatalf("marshal nodes: %v", err)
	}
	return b
}
