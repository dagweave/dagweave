package api

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// runnable seeds a workflow plus an enrolled connector owned by owner, so a
// dispatch reaches the queue instead of failing on its inputs.
func (f *v1Fixture) runnable(t *testing.T, owner string) (workflowID, connectorID string) {
	t.Helper()
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatalf("read ir: %v", err)
	}
	workflowID, err = f.store.Create(ir, "hello-world", "", owner)
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	connectorID, _, err = f.store.CreateConnector(owner, "c")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	if err := f.store.BindEnrollment(connectorID, pub, "cluster-1", "v1"); err != nil {
		t.Fatalf("bind enrollment: %v", err)
	}
	return workflowID, connectorID
}

// post issues a bearer-authenticated write. An empty key sends no
// Idempotency-Key header at all, which is how the missing-key path is exercised.
func (f *v1Fixture) post(path, token, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		r.Header.Set(idempotencyHeader, key)
	}
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// runBody is the smallest body the write accepts.
func runBody(connectorID string) string {
	return `{"connectorId":"` + connectorID + `","namespace":"argo"}`
}

// runsFor returns every run the owner holds, so a test can count dispatches.
func (f *v1Fixture) runsFor(t *testing.T, owner string) []store.Run {
	t.Helper()
	runs, err := f.store.ListRuns(owner)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	return runs
}

// auditFor returns the owner's events for one action.
func (f *v1Fixture) auditFor(t *testing.T, owner, action string) []store.AuditEvent {
	t.Helper()
	events, err := f.store.ListAudit(store.AuditFilter{OwnerID: owner, Action: action})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	return events
}

func TestV1RunWorkflowDispatchesThroughTheUIHandler(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID))
	if w.Code != http.StatusOK {
		t.Fatalf("POST run = %d, body %s", w.Code, w.Body.String())
	}
	var got struct {
		RunID string `json:"runId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.RunID == "" {
		t.Fatal("the write returned no run id")
	}

	runs := f.runsFor(t, uid)
	if len(runs) != 1 || runs[0].ID != got.RunID {
		t.Fatalf("runs = %+v, want the one dispatched run", runs)
	}
	// The UI handler is what stamped these, which is the proof it ran.
	if runs[0].Source != "manual" || runs[0].ActorID != uid {
		t.Fatalf("run source %q actor %q, want manual/%s", runs[0].Source, runs[0].ActorID, uid)
	}
	events := f.auditFor(t, uid, auditActionWorkflowRun)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeSuccess {
		t.Fatalf("workflow.run events = %+v, want one success", events)
	}
}

// With the key, a client that retried gets the first answer, not a second run.
func TestV1RunWorkflowReplaysARetriedKey(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	first := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID))
	if first.Code != http.StatusOK {
		t.Fatalf("first POST = %d, body %s", first.Code, first.Body.String())
	}
	second := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID))
	if second.Code != http.StatusOK {
		t.Fatalf("retry = %d, body %s", second.Code, second.Body.String())
	}
	if first.Body.String() != second.Body.String() {
		t.Fatalf("retry answered %s, want the first reply %s", second.Body.String(), first.Body.String())
	}
	if second.Header().Get(idempotencyReplayed) != "true" {
		t.Fatalf("retry did not say it was replayed: headers %v", second.Header())
	}
	if first.Header().Get(idempotencyReplayed) != "" {
		t.Fatal("the first call claimed to be a replay")
	}
	if runs := f.runsFor(t, uid); len(runs) != 1 {
		t.Fatalf("the retry started %d runs, want 1", len(runs))
	}
	// One dispatch, so one audit record: a replay is not a second thing that happened.
	if events := f.auditFor(t, uid, auditActionWorkflowRun); len(events) != 1 {
		t.Fatalf("workflow.run events = %d, want 1", len(events))
	}
}

// A key reused for a different run is a client bug, and answering it with the first run's id would hide it.
func TestV1RunWorkflowRefusesAKeyReusedForADifferentRequest(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	otherID, _ := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	if w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID)); w.Code != http.StatusOK {
		t.Fatalf("first POST = %d, body %s", w.Code, w.Body.String())
	}
	w := f.post("/api/v1/workflows/"+otherID+"/run", tok.Token, "key-1", runBody(connID))
	if w.Code != http.StatusConflict {
		t.Fatalf("reused key on another workflow = %d, want 409 (body %s)", w.Code, w.Body.String())
	}
	if runs := f.runsFor(t, uid); len(runs) != 1 {
		t.Fatalf("the refused reuse started a run: %d runs", len(runs))
	}
}

func TestV1RunWorkflowNeedsAnIdempotencyKey(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "", runBody(connID))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("keyless POST = %d, want 400 (body %s)", w.Code, w.Body.String())
	}
	if runs := f.runsFor(t, uid); len(runs) != 0 {
		t.Fatalf("a keyless write started %d runs", len(runs))
	}
}

// A test run is quota-exempt, so the public write does not offer it.
func TestV1RunWorkflowRefusesATestRun(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	body := `{"connectorId":"` + connID + `","namespace":"argo","test":true}`
	w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", body)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("test run over the API = %d, want 400 (body %s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "test") {
		t.Fatalf("refusal %s does not name the field it refused", w.Body.String())
	}
	if runs := f.runsFor(t, uid); len(runs) != 0 {
		t.Fatalf("the refused test run dispatched: %d runs", len(runs))
	}
}

// runs:write buys the write and nothing else, and runs:read buys no write at all.
func TestV1RunScopeOnlyNarrows(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	reader := f.mint(t, sess, scopeRunsRead)
	writer := f.mint(t, sess, scopeRunsWrite)

	w := f.post("/api/v1/workflows/"+wfID+"/run", reader.Token, "key-1", runBody(connID))
	if w.Code != http.StatusForbidden {
		t.Fatalf("runs:read POST = %d, want 403", w.Code)
	}
	// The budget was already charged, so the refusal reports it.
	if w.Header().Get("X-RateLimit-Limit") == "" {
		t.Fatal("the scope refusal carried no rate-limit headers, so the write was not charged")
	}
	if w := f.get("/api/v1/runs", writer.Token); w.Code != http.StatusForbidden {
		t.Fatalf("runs:write reading runs = %d, want 403", w.Code)
	}
	// The same person still does both in the UI: the scope narrowed them, nothing else.
	if ui := f.session("/api/runs", sess); ui.Code != http.StatusOK {
		t.Fatalf("the minting user reads runs in the UI = %d, want 200", ui.Code)
	}
	if runs := f.runsFor(t, uid); len(runs) != 0 {
		t.Fatalf("a refused write dispatched: %d runs", len(runs))
	}
}

// A refusal lands in the trail exactly once, recorded at the choke point.
func TestV1RefusedWriteIsAuditedOnceAsDenied(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	f.srv.Authz = checkerFor(uid, authz.RoleViewer)
	tok := f.mint(t, sess, scopeRunsWrite)

	w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID))
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer POST = %d, want 403 (body %s)", w.Code, w.Body.String())
	}
	if runs := f.runsFor(t, uid); len(runs) != 0 {
		t.Fatalf("a denied write dispatched: %d runs", len(runs))
	}
	events := f.auditFor(t, uid, auditActionWorkflowRun)
	if len(events) != 1 {
		t.Fatalf("workflow.run events = %d, want exactly 1 (a second would be the double-record bug)", len(events))
	}
	if events[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("outcome = %q, want %q", events[0].Outcome, store.AuditOutcomeDenied)
	}
	if events[0].ObjectType != "workflow" || events[0].ObjectID != wfID {
		t.Fatalf("event named %s/%s, want workflow/%s", events[0].ObjectType, events[0].ObjectID, wfID)
	}
	if events[0].ActorUserID != uid {
		t.Fatalf("actor = %q, want the token's owner %q", events[0].ActorUserID, uid)
	}
}

// A refusal started nothing, so its key is free again.
func TestV1RefusedWriteLeavesItsKeyReusable(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	f.srv.Authz = checkerFor(uid, authz.RoleViewer)
	tok := f.mint(t, sess, scopeRunsWrite)

	if w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID)); w.Code != http.StatusForbidden {
		t.Fatalf("viewer POST = %d, want 403", w.Code)
	}
	f.srv.Authz = checkerFor(uid, authz.RoleEditor)
	w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID))
	if w.Code != http.StatusOK {
		t.Fatalf("retry after the refusal = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	if w.Header().Get(idempotencyReplayed) != "" {
		t.Fatal("the retry replayed the refusal instead of running")
	}
	if runs := f.runsFor(t, uid); len(runs) != 1 {
		t.Fatalf("runs = %d, want the one allowed run", len(runs))
	}
}

// A cross-site form post cannot carry a bearer token, so the write is exempt from the cookie CSRF check.
func TestV1RunWorkflowNeedsNoCSRFHeader(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	if w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID)); w.Code != http.StatusOK {
		t.Fatalf("POST without %s = %d, body %s", csrfHeader, w.Code, w.Body.String())
	}
	if runs := f.runsFor(t, uid); len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
}

// The write route is absent, not unguarded, when nothing can record its keys.
func TestV1WriteIsUnmountedWithoutAnIdempotencyStore(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.Idempotency = nil
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	if w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "key-1", runBody(connID)); w.Code != http.StatusNotFound {
		t.Fatalf("POST with no idempotency store = %d, want 404", w.Code)
	}
	if _, ok := f.srv.v1RouteFor(http.MethodPost, "/api/v1/workflows/{id}/run"); ok {
		t.Fatal("the write route is still in the table")
	}
}

// The tool is the endpoint: the same key over MCP replays the first result.
func TestMCPRunWorkflowReplaysARetriedKey(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, allScopes()...)

	args := map[string]any{
		"workflowId":      wfID,
		"connectorId":     connID,
		"namespace":       "argo",
		mcpIdempotencyArg: "key-1",
	}
	_, first := f.callTool(t, tok.Token, "dagweave_run_workflow", args)
	firstText, isErr := toolText(t, first)
	if isErr {
		t.Fatalf("first tool call failed: %s", firstText)
	}
	_, second := f.callTool(t, tok.Token, "dagweave_run_workflow", args)
	secondText, isErr := toolText(t, second)
	if isErr {
		t.Fatalf("retry failed: %s", secondText)
	}
	if firstText != secondText {
		t.Fatalf("retry answered %s, want the first reply %s", secondText, firstText)
	}
	if runs := f.runsFor(t, uid); len(runs) != 1 {
		t.Fatalf("the retried tool call started %d runs, want 1", len(runs))
	}
}

// A token without runs:write is never shown the tool, and is refused if it asks anyway.
func TestMCPRunWorkflowNeedsRunsWrite(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsRead)

	for _, name := range f.toolNames(t, tok.Token) {
		if name == "dagweave_run_workflow" {
			t.Fatal("a runs:read token was offered the write tool")
		}
	}
	w, _ := f.callTool(t, tok.Token, "dagweave_run_workflow", map[string]any{
		"workflowId":      wfID,
		"connectorId":     connID,
		"namespace":       "argo",
		mcpIdempotencyArg: "key-1",
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("out-of-scope tool call = %d, want 403", w.Code)
	}
	if runs := f.runsFor(t, uid); len(runs) != 0 {
		t.Fatalf("the refused tool call dispatched: %d runs", len(runs))
	}
}

// The key is the tool's, not the endpoint's, so a model that omits it is told which argument is missing.
func TestMCPRunWorkflowNeedsAnIdempotencyKey(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, allScopes()...)

	_, resp := f.callTool(t, tok.Token, "dagweave_run_workflow", map[string]any{
		"workflowId":  wfID,
		"connectorId": connID,
		"namespace":   "argo",
	})
	text, isErr := toolText(t, resp)
	if !isErr || !strings.Contains(text, mcpIdempotencyArg) {
		t.Fatalf("keyless tool call answered %q (isError %v), want a refusal naming %s", text, isErr, mcpIdempotencyArg)
	}
	if runs := f.runsFor(t, uid); len(runs) != 0 {
		t.Fatalf("a keyless tool call dispatched: %d runs", len(runs))
	}
}

// A ranking sent over the public API is the UI's ranking: the first choice that
// cannot take the run is passed over for the next.
func TestV1RunWorkflowSpillsOverARankedCluster(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, first := f.runnable(t, uid)
	second, _, err := f.store.CreateConnector(uid, "second")
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := f.store.BindEnrollment(second, pub, "cluster-2", "v1"); err != nil {
		t.Fatal(err)
	}
	for id, healthy := range map[string]bool{first: false, second: true} {
		if err := f.store.TouchHeartbeat(id, "v1", []store.ServedInstance{{ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: healthy}}, nil, store.ConnectorStatusOnline); err != nil {
			t.Fatal(err)
		}
	}
	tok := f.mint(t, sess, scopeRunsWrite)

	body := `{"clusters":[{"connectorId":"` + first + `","argoInstanceId":"inst-1","namespace":"argo"},{"connectorId":"` + second + `","argoInstanceId":"inst-1","namespace":"argo"}]}`
	w := f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "k-rank", body)
	if w.Code != http.StatusOK {
		t.Fatalf("POST ranked run = %d, body %s", w.Code, w.Body.String())
	}
	runs := f.runsFor(t, uid)
	if len(runs) != 1 || runs[0].ConnectorID != second {
		t.Fatalf("runs = %+v, want one run on the second ranked cluster %s", runs, second)
	}

	// Without a ranking nothing changes: the named connector takes the run.
	w = f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "k-single", runBody(first))
	if w.Code != http.StatusOK {
		t.Fatalf("POST single run = %d, body %s", w.Code, w.Body.String())
	}
	// A ranking the app refuses is refused here too.
	w = f.post("/api/v1/workflows/"+wfID+"/run", tok.Token, "k-bad", `{"clusters":[{"connectorId":"x"}]}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("POST bad ranking = %d, want 400", w.Code)
	}
}

// A run naming a cluster that does not exist says so, not that the workflow is missing.
func TestV1RunWorkflowNamesAnUnknownCluster(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, real := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	refused := func(workflow, key, body string) string {
		t.Helper()
		w := f.post("/api/v1/workflows/"+workflow+"/run", tok.Token, key, body)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s: POST = %d, want 404, body %s", key, w.Code, w.Body.String())
		}
		var got struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: decode %s: %v", key, w.Body.String(), err)
		}
		return got.Error
	}

	target := `","argoInstanceId":"inst-1","namespace":"argo"}`
	ranked := `{"clusters":[{"connectorId":"` + real + target + `,{"connectorId":"nope` + target + `]}`
	for key, body := range map[string]string{"k-single": runBody("nope"), "k-ranked": ranked} {
		if got, want := refused(wfID, key, body), `cluster "nope" not found`; got != want {
			t.Errorf("%s: error = %q, want %q", key, got, want)
		}
	}
	if runs := f.runsFor(t, uid); len(runs) != 0 {
		t.Errorf("runs = %+v, want none", runs)
	}
	if got := refused("nope", "k-workflow", runBody(real)); got != "workflow not found" {
		t.Errorf("unknown workflow: error = %q, want %q", got, "workflow not found")
	}

	// Only a missing cluster is renamed: any other lookup failure passes through.
	down := errors.New("store down")
	f.srv.Connectors = failingConnectors{f.srv.Connectors, down}
	if _, err := f.srv.dispatchConnector(real, uid); err != down {
		t.Errorf("lookup error = %v, want %v", err, down)
	}
}

type failingConnectors struct {
	store.ConnectorStore
	err error
}

func (c failingConnectors) GetConnector(string, string) (store.Connector, error) {
	return store.Connector{}, c.err
}
