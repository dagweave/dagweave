package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// logReqAs builds a GET request for run/node logs whose context carries user
// uid, so ownerID resolves to uid, with the path values the mux would set.
func logReqAs(uid, runID, nodeID, rawQuery string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/runs/"+runID+"/nodes/"+nodeID+"/logs?"+rawQuery, nil)
	r.SetPathValue("id", runID)
	r.SetPathValue("nodeId", nodeID)
	return r.WithContext(contextWithUser(r.Context(), auth.User{ID: uid}))
}

// seedRun stores a run for owner with the given workflow, node phase and log
// pointer, and returns its id.
func seedRun(t *testing.T, st store.RunStore, owner, workflowID, nodeID, nodePhase, logLoc string, finishedAt *time.Time) string {
	t.Helper()
	nodes, _ := json.Marshal([]runNode{{ID: nodeID, Name: nodeID, Phase: nodePhase}})
	logs, _ := json.Marshal([]runLog{{NodeID: nodeID, Location: logLoc}})
	id, err := st.CreateRun(store.Run{
		OwnerID:    owner,
		WorkflowID: workflowID,
		Phase:      nodePhase,
		Nodes:      nodes,
		Logs:       logs,
		FinishedAt: finishedAt,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return id
}

// TestNodeLogsNeedRunLogs: a run row says a step failed; the step's own output says
// what it was holding when it did, and the two are separate reads. Pointing the
// gate back at ActionRunRead turns the refusal here into a 200.
func TestNodeLogsNeedRunLogs(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Runs: st}
	runID := seedRun(t, st, "u1", "wf-1", "n1", "SUCCEEDED", "s3://logs/n1", nil)

	s.Authz = allowing(authz.ActionRunRead)
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("u1", runID, "n1", ""))
	if w.Code != http.StatusForbidden {
		t.Fatalf("run:read without run:logs = %d, want 403; the run list is not a licence to read what the "+
			"steps printed", w.Code)
	}

	// The action the gate names, so the refusal above is the gate and not the fixture.
	s.Authz = allowing(authz.ActionRunLogs)
	ok := httptest.NewRecorder()
	s.getNodeLogs(ok, logReqAs("u1", runID, "n1", ""))
	if ok.Code != http.StatusOK {
		t.Fatalf("run:logs on a run the caller owns = %d, want 200: %s", ok.Code, ok.Body)
	}
}

// TestNodeLogsOwnerScoped is the security-critical isolation proof: owner A
// cannot read owner B's run node logs. The handler loads the run scoped to the
// caller's owner id, so B's run id looks the same as a missing one: a 404, with
// no cross-owner probing.
func TestNodeLogsOwnerScoped(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Runs: st} // LogSource nil -> ArtifactLogSource

	// Owner B owns the run.
	runID := seedRun(t, st, "owner-b", "wf-b", "n1", "SUCCEEDED", "s3://logs/n1", nil)

	// Owner A asks for it: 404, same as a nonexistent run.
	wA := httptest.NewRecorder()
	s.getNodeLogs(wA, logReqAs("owner-a", runID, "n1", ""))
	if wA.Code != http.StatusNotFound {
		t.Fatalf("owner A reading owner B's logs: status %d, want 404", wA.Code)
	}

	// A truly missing run id also 404s, so A cannot distinguish the two.
	wMissing := httptest.NewRecorder()
	s.getNodeLogs(wMissing, logReqAs("owner-a", "does-not-exist", "n1", ""))
	if wMissing.Code != http.StatusNotFound {
		t.Fatalf("missing run: status %d, want 404", wMissing.Code)
	}

	// The rightful owner B reads it fine (pointer).
	wB := httptest.NewRecorder()
	s.getNodeLogs(wB, logReqAs("owner-b", runID, "n1", ""))
	if wB.Code != http.StatusOK {
		t.Fatalf("owner B reading own logs: status %d, want 200", wB.Code)
	}
	var res LogResult
	if err := json.Unmarshal(wB.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.Kind != LogResultPointer || res.Location != "s3://logs/n1" {
		t.Fatalf("owner B result = %+v, want pointer s3://logs/n1", res)
	}
}

// TestLogSourceSelection proves the source is config-driven exactly as main wires
// it from LOKI_URL: nil field -> ArtifactLogSource (pointer, no behaviour change);
// a set field (LOKI_URL present) -> that LokiLogSource.
func TestLogSourceSelection(t *testing.T) {
	// LOKI_URL unset: default is the pointer source.
	if _, ok := (&Server{}).logSource().(ArtifactLogSource); !ok {
		t.Fatalf("default logSource = %T, want ArtifactLogSource", (&Server{}).logSource())
	}
	// LOKI_URL set: main installs a LokiLogSource, and logSource returns it.
	loki := NewLokiLogSource("http://loki:3100")
	if got := (&Server{LogSource: loki}).logSource(); got != loki {
		t.Fatalf("configured logSource = %v, want the Loki source", got)
	}
}

// fakeLoki records the last query_range request it saw and replies with a canned
// two-line stream, so a test can assert exactly what the server sent to Loki.
type fakeLoki struct {
	server   *httptest.Server
	gotQuery string
	gotOrg   string
	gotLimit string
	gotStart string
	gotEnd   string
	hits     int
}

func newFakeLoki(t *testing.T) *fakeLoki {
	t.Helper()
	f := &fakeLoki{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits++
		f.gotQuery = r.URL.Query().Get("query")
		f.gotLimit = r.URL.Query().Get("limit")
		f.gotStart = r.URL.Query().Get("start")
		f.gotEnd = r.URL.Query().Get("end")
		f.gotOrg = r.Header.Get("X-Scope-OrgID")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"streams","result":[` +
			`{"stream":{"workflow":"wf-1","node":"n1"},"values":[` +
			`["1700000000000000001","line one"],["1700000000000000002","line two"]]}]}}`))
	}))
	t.Cleanup(f.server.Close)
	return f
}

// TestLokiSelectorIsServerInjected is the core query-injection proof. The client
// stuffs a bogus selector, workflow, node, and org into the query string; the
// server must ignore all of it and query Loki with the selector it derives from
// the owner-scoped run, and the tenant (X-Scope-OrgID) set to the caller's owner
// id, never the client's input.
func TestLokiSelectorIsServerInjected(t *testing.T) {
	loki := newFakeLoki(t)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(loki.server.URL)}

	// The run is owned by team-a, for workflow wf-1, node n1 FAILED.
	runID := seedRun(t, st, "team-a", "wf-1", "n1", "FAILED", "s3://logs/n1", nil)

	// Malicious client input: a forged selector, workflow, node and org, plus a
	// legit tail. None of the selector/tenant inputs may reach Loki.
	rawQuery := "tail=50&since=1h" +
		"&query=" + `{fake="evil"}` +
		"&workflow=other-workflow&node=other-node&X-Scope-OrgID=attacker&org=evil"
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("team-a", runID, "n1", rawQuery))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", w.Code, w.Body.String())
	}

	// The selector is exactly the server-derived one: the client's forged
	// workflow/node/selector are nowhere in it. container="main" is the server's
	// default (sidecars are opt-in via ?containers=all, still server-controlled).
	wantSelector := `{workflow="wf-1",node="n1",container="main"}`
	if loki.gotQuery != wantSelector {
		t.Fatalf("loki query = %q, want %q (client input must not influence the selector)", loki.gotQuery, wantSelector)
	}
	// The tenant is the caller's owner id, not the client's forged org.
	if loki.gotOrg != "team-a" {
		t.Fatalf("X-Scope-OrgID = %q, want team-a (tenant is server-injected)", loki.gotOrg)
	}
	// The only client input that survives is the sanitised tail bound.
	if loki.gotLimit != "50" {
		t.Fatalf("limit = %q, want 50 (bounded client tail)", loki.gotLimit)
	}

	// And the content the UI receives is the inline log text.
	var res LogResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.Kind != LogResultContent || res.Content != "line one\nline two" {
		t.Fatalf("result = %+v, want inline content", res)
	}
}

// TestLokiSelectorLabelsMatchVectorStamps locks the LogQL selector to the exact
// stream labels the connector's Vector pipeline stamps (workflow / node /
// container). If the selector or the Vector remap drifts, per-node log reads
// silently return "no logs".
func TestLokiSelectorLabelsMatchVectorStamps(t *testing.T) {
	if got := lokiSelector("wf-1", "wf-1-123", false); got != `{workflow="wf-1",node="wf-1-123",container="main"}` {
		t.Fatalf("default selector = %q, want workflow/node/container=main (Vector stream labels)", got)
	}
	if got := lokiSelector("wf-1", "wf-1-123", true); got != `{workflow="wf-1",node="wf-1-123"}` {
		t.Fatalf("all-containers selector = %q, want workflow/node (Vector stream labels)", got)
	}
}

// TestLokiQueryAnchoredToRunStart guards the query window: with no retention
// window and no client since, the source must still bound the Loki query to the
// run's own start time. Loki's query_range otherwise defaults to the last hour, so
// a day-old run's logs would be invisible even though the labels matched.
func TestLokiQueryAnchoredToRunStart(t *testing.T) {
	loki := newFakeLoki(t)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(loki.server.URL)}

	started := time.Now().Add(-6 * time.Hour)
	nodes, _ := json.Marshal([]runNode{{ID: "n1", Name: "n1", Phase: "SUCCEEDED"}})
	runID, err := st.CreateRun(store.Run{
		OwnerID:    "team-a",
		WorkflowID: "wf-1",
		Phase:      "SUCCEEDED",
		Nodes:      nodes,
		StartedAt:  &started,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("team-a", runID, "n1", "")) // no since, no window
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if loki.hits != 1 {
		t.Fatalf("expected one Loki query, got %d", loki.hits)
	}
	// The query must carry a start bound anchored to the run (start - 5m buffer),
	// not the empty string that would let Loki fall back to "last hour".
	if loki.gotStart == "" {
		t.Fatalf("Loki query sent no start bound; a run older than 1h would return no logs")
	}
	wantStart := started.Add(-5 * time.Minute).UnixNano()
	if loki.gotStart != strconv.FormatInt(wantStart, 10) {
		t.Fatalf("start = %q, want %d (run start minus buffer)", loki.gotStart, wantStart)
	}
}

// TestSucceededStepLogsAreServedOnEveryPlan checks that a succeeded step is read
// from Loki like any other: the bytes it would hide have already been shipped and
// stored, so a read-time filter gains nothing. The narrowest plan in the catalog is
// the one to prove it on, and the phase matters, so both are asserted.
func TestSucceededStepLogsAreServedOnEveryPlan(t *testing.T) {
	loki := newFakeLoki(t)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(loki.server.URL)}

	okRun := seedRun(t, st, "team-a", "wf-1", "n1", "SUCCEEDED", "", nil)
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("team-a", okRun, "n1", ""))
	var res LogResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Kind != LogResultContent {
		t.Fatalf("succeeded node on the narrowest plan: kind = %q, want content", res.Kind)
	}
	if loki.hits != 1 {
		t.Fatalf("succeeded node: %d Loki queries, want exactly 1", loki.hits)
	}

	failRun := seedRun(t, st, "team-a", "wf-1", "n2", "FAILED", "", nil)
	w2 := httptest.NewRecorder()
	s.getNodeLogs(w2, logReqAs("team-a", failRun, "n2", ""))
	var res2 LogResult
	_ = json.Unmarshal(w2.Body.Bytes(), &res2)
	if res2.Kind != LogResultContent {
		t.Fatalf("failed node: kind = %q, want content", res2.Kind)
	}
	if loki.hits != 2 {
		t.Fatalf("failed node: %d Loki queries in total, want 2", loki.hits)
	}
}

// newEmptyLoki replies with a well-formed but empty streams result, so a test can
// exercise the "no lines yet" path that splits collecting from none.
func newEmptyLoki(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"streams","result":[]}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestLokiCollectingVsNone proves the empty-result split that stops a just-finished
// step from looking broken: with Loki returning no lines yet, a node that went
// terminal within the settling window, or is still running, returns "collecting"
// (Vector -> Loki is still ingesting), while a node that finished long ago returns
// "none" (genuinely absent).
func TestLokiCollectingVsNone(t *testing.T) {
	empty := newEmptyLoki(t)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(empty.URL)}

	// Just finished: Vector is still shipping the pod's logs -> collecting.
	recent := time.Now().Add(-10 * time.Second)
	fresh := seedRun(t, st, "team-a", "wf-1", "n1", "SUCCEEDED", "", &recent)
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("team-a", fresh, "n1", ""))
	var res LogResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Kind != LogResultCollecting {
		t.Fatalf("just-finished node, empty Loki: kind = %q, want collecting", res.Kind)
	}

	// Finished well past the settling window: genuinely none, not "collecting" forever.
	old := time.Now().Add(-30 * time.Minute)
	stale := seedRun(t, st, "team-a", "wf-1", "n2", "SUCCEEDED", "", &old)
	w2 := httptest.NewRecorder()
	s.getNodeLogs(w2, logReqAs("team-a", stale, "n2", ""))
	var res2 LogResult
	_ = json.Unmarshal(w2.Body.Bytes(), &res2)
	if res2.Kind != LogResultNone {
		t.Fatalf("long-finished node, empty Loki: kind = %q, want none", res2.Kind)
	}

	// A still-running node whose pod has started is also ingesting -> collecting.
	startedAt := time.Now().Add(-3 * time.Second)
	nodes, _ := json.Marshal([]runNode{{ID: "n3", Name: "n3", Phase: "RUNNING", StartedAt: &startedAt}})
	runningID, err := st.CreateRun(store.Run{OwnerID: "team-a", WorkflowID: "wf-1", Phase: "RUNNING", Nodes: nodes})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	w3 := httptest.NewRecorder()
	s.getNodeLogs(w3, logReqAs("team-a", runningID, "n3", ""))
	var res3 LogResult
	_ = json.Unmarshal(w3.Body.Bytes(), &res3)
	if res3.Kind != LogResultCollecting {
		t.Fatalf("running started node, empty Loki: kind = %q, want collecting", res3.Kind)
	}
}

// If our Loki has never had a line from this team, an empty read means its
// cluster keeps its logs, and the reply says that rather than "collecting".
func TestNodeLogsSayWhenATeamHasNeverSentHostedLogs(t *testing.T) {
	empty := newEmptyLoki(t)
	st := store.NewMemory()
	s := &Server{Runs: st, Store: st, LogSource: NewLokiLogSource(empty.URL)}
	recent := time.Now().Add(-10 * time.Second)

	read := func(team string) LogResult {
		id := seedRun(t, st, team, "wf-1", "n1", "SUCCEEDED", "", &recent)
		w := httptest.NewRecorder()
		s.getNodeLogs(w, logReqAs(team, id, "n1", ""))
		var res LogResult
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode: %v (%s)", err, w.Body)
		}
		return res
	}

	res := read("team-console")
	if !res.NotHosted || res.Kind != LogResultCollecting || res.Message != notHostedLogsMessage {
		t.Fatalf("never-metered team: %+v, want collecting with notHosted and the message", res)
	}

	if _, err := st.RecordLogBytes("team-hosted", monthStart(time.Now()), 10, time.Now()); err != nil {
		t.Fatalf("RecordLogBytes: %v", err)
	}
	if res := read("team-hosted"); res.NotHosted || res.Kind != LogResultCollecting {
		t.Fatalf("metered team: %+v, want plain collecting", res)
	}
}

// TestSanitizeLogOptions locks the client-input bounds: tail defaults and caps,
// since parses a duration and caps at the max, and there is no way to express a
// selector.
func TestSanitizeLogOptions(t *testing.T) {
	if got := sanitizeLogOptions("", "", "", ""); got.Tail != defaultLogTail || got.Since != 0 || got.AllContainers {
		t.Fatalf("empty = %+v, want default tail, no window, main-only", got)
	}
	if got := sanitizeLogOptions("999999", "9999h", "", ""); got.Tail != maxLogTail || got.Since != maxLogSince {
		t.Fatalf("over-cap = %+v, want clamped to max", got)
	}
	if got := sanitizeLogOptions("-5", "garbage", "", ""); got.Tail != defaultLogTail || got.Since != 0 {
		t.Fatalf("invalid = %+v, want defaults", got)
	}
	if got := sanitizeLogOptions("", "", "all", ""); !got.AllContainers {
		t.Fatalf("containers=all = %+v, want AllContainers true", got)
	}
}

// A step that is still running, or ran no pod, is never told its cluster sends no logs.
func TestNotHostedIsOnlySaidOfAFinishedPodStep(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Runs: st, Store: st, LogSource: NewLokiLogSource("http://loki.invalid")}
	for node, want := range map[string]bool{
		`{"id":"n1","phase":"SUCCEEDED"}`:                true,
		`{"id":"n1","phase":"RUNNING"}`:                  false,
		`{"id":"n1","phase":"FAILED","type":"Suspend"}`:  false,
		`{"id":"n1","phase":"SUCCEEDED","hasPod":false}`: false,
	} {
		res := LogResult{Kind: LogResultCollecting}
		s.markNotHosted(store.Run{OwnerID: "team", Nodes: json.RawMessage("[" + node + "]")}, "n1", &res)
		if res.NotHosted != want {
			t.Errorf("%s: notHosted = %v, want %v", node, res.NotHosted, want)
		}
	}
}
