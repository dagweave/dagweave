// The public writes against something that already exists: deleting a workflow, relabelling one, and rerunning a past run. Each asks the same three questions (does its scope gate it, does the wrong owner get the answer the canvas gets, does the refusal reach the trail) because those make a token safe to hand to a machine.

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// tokenDel issues a bearer-authenticated delete, the way post issues a create.
// The plain del is the session-authenticated one the UI comparisons use.
func (f *v1Fixture) tokenDel(path, token, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodDelete, path, nil)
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

// sessionPut is the browser's own relabelling, for comparing the two answers.
func (f *v1Fixture) sessionPut(path, session, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// workflow stores one workflow owned by owner and returns its id.
func (f *v1Fixture) workflow(t *testing.T, owner, name string) string {
	t.Helper()
	id, err := f.store.Create(json.RawMessage(`{"name":"`+name+`","nodes":[],"edges":[]}`), name, "", owner)
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	return id
}

// labelsOf reads the labels the store actually holds for one workflow.
func (f *v1Fixture) labelsOf(t *testing.T, owner, id string) []string {
	t.Helper()
	for _, wf := range mustList(t, f.store, owner) {
		if wf.ID == id {
			return wf.Labels
		}
	}
	t.Fatalf("workflow %s is not in %s's workspace", id, owner)
	return nil
}

// has reports whether the workspace still holds id.
func (f *v1Fixture) has(t *testing.T, owner, id string) bool {
	t.Helper()
	for _, wf := range mustList(t, f.store, owner) {
		if wf.ID == id {
			return true
		}
	}
	return false
}

// --- DELETE /api/v1/workflows/{id} ---

// A delete goes through the handler behind the workspace's delete button, and the
// key makes a retry answer 204 rather than "there is no such workflow".
func TestV1DeleteWorkflowRemovesItThroughTheUIHandler(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "doomed")
	tok := f.mint(t, sess, scopeWorkflowsDelete)

	w := f.tokenDel("/api/v1/workflows/"+id, tok.Token, "key-1")
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, body %s", w.Code, w.Body.String())
	}
	if f.has(t, uid, id) {
		t.Fatal("the workflow is still in the workspace")
	}
	events := f.auditFor(t, uid, auditActionWorkflowDelete)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeSuccess || events[0].ObjectID != id {
		t.Fatalf("workflow.delete events = %+v, want one success on %s", events, id)
	}
	if events[0].ActorUserID != uid {
		t.Fatalf("actor = %q, want the token's owner %q", events[0].ActorUserID, uid)
	}

	// The retry a client with a lost reply has no choice but to send.
	retry := f.tokenDel("/api/v1/workflows/"+id, tok.Token, "key-1")
	if retry.Code != http.StatusNoContent {
		t.Fatalf("retry under the same key = %d, want the first answer 204", retry.Code)
	}
	if retry.Header().Get(idempotencyReplayed) != "true" {
		t.Fatalf("the retry did not say it was replayed: headers %v", retry.Header())
	}
	if events := f.auditFor(t, uid, auditActionWorkflowDelete); len(events) != 1 {
		t.Fatalf("workflow.delete events after the retry = %d, want 1; a replay is not a second deletion", len(events))
	}
}

// Destroying is not editing. A token that can rewrite every workflow the team
// owns still cannot remove one, and asking is recorded.
func TestV1DeleteNeedsAScopeOfItsOwn(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "doomed")
	writer := f.mint(t, sess, scopeWorkflowsWrite)
	deleter := f.mint(t, sess, scopeWorkflowsDelete)

	w := f.tokenDel("/api/v1/workflows/"+id, writer.Token, "key-1")
	if w.Code != http.StatusForbidden {
		t.Fatalf("workflows:write delete = %d, want 403 (body %s)", w.Code, w.Body.String())
	}
	for _, want := range []string{scopeWorkflowsDelete, "Delete workflows", "API tokens, Edit scopes"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("the refusal %s doesn't say %q", w.Body.String(), want)
		}
	}
	if !f.has(t, uid, id) {
		t.Fatal("a token without workflows:delete deleted the workflow")
	}
	events := f.auditFor(t, uid, auditActionWorkflowDelete)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("refusal events = %+v, want one denial", events)
	}
	if !strings.Contains(string(events[0].Details), scopeWorkflowsDelete) {
		t.Fatalf("the refusal does not name the scope it wanted: %s", events[0].Details)
	}

	// The new scope buys the delete and nothing else: it is no way to read.
	if read := f.get("/api/v1/workflows", deleter.Token); read.Code != http.StatusForbidden {
		t.Fatalf("workflows:delete listing workflows = %d, want 403 (body %s)", read.Code, read.Body.String())
	}
	if w := f.tokenDel("/api/v1/workflows/"+id, deleter.Token, "key-2"); w.Code != http.StatusNoContent {
		t.Fatalf("workflows:delete delete = %d, want 204 (body %s)", w.Code, w.Body.String())
	}
}

// An empty-owner row (a seeded example) and another team's row are neither listed nor deletable, and the token is answered exactly what the canvas is.
func TestV1DeleteRefusesWhatTheCanvasRefuses(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	other, _ := f.user(t, "stranger@test")
	theirs := f.workflow(t, other, "theirs")
	f.store.Seed("example-1", "example", json.RawMessage(`{"name":"example","nodes":[],"edges":[]}`))
	tok := f.mint(t, sess, scopeWorkflowsDelete, scopeWorkflowsRead)

	listed := f.get("/api/v1/workflows", tok.Token)
	if strings.Contains(listed.Body.String(), "example-1") {
		t.Fatalf("an empty-owner example is listed to a team: %s", listed.Body.String())
	}

	for _, id := range []string{"example-1", theirs, "no-such-workflow"} {
		api := f.tokenDel("/api/v1/workflows/"+id, tok.Token, "key-"+id)
		ui := f.del("/api/workflows/"+id, sess)
		if api.Code != http.StatusNotFound {
			t.Errorf("DELETE %s over the API = %d, want 404 (body %s)", id, api.Code, api.Body.String())
		}
		if api.Code != ui.Code {
			t.Errorf("DELETE %s: API %d, UI %d; the two have drifted", id, api.Code, ui.Code)
		}
	}
	if _, err := f.store.Get("example-1", store.GlobalOwner); err != nil {
		t.Fatalf("the seeded example was deleted: %v", err)
	}
	if !f.has(t, other, theirs) {
		t.Fatal("the other team's workflow was deleted")
	}
}

// A role that may not delete is refused at the choke point, which is also where the attempt is recorded, once rather than once per call site.
func TestV1DeleteRefusedByRoleIsAuditedOnce(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "doomed")
	tok := f.mint(t, sess, scopeWorkflowsDelete)
	f.srv.Authz = checkerFor(uid, authz.RoleViewer)

	w := f.tokenDel("/api/v1/workflows/"+id, tok.Token, "key-1")
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer delete = %d, want 403 (body %s)", w.Code, w.Body.String())
	}
	if !f.has(t, uid, id) {
		t.Fatal("a denied delete removed the workflow")
	}
	events := f.auditFor(t, uid, auditActionWorkflowDelete)
	if len(events) != 1 {
		t.Fatalf("workflow.delete events = %d, want exactly 1 (a second would be the double-record bug)", len(events))
	}
	if events[0].Outcome != store.AuditOutcomeDenied || events[0].ObjectID != id {
		t.Fatalf("event = %+v, want a denial naming %s", events[0], id)
	}
}

// --- PUT /api/v1/workflows/{id}/labels ---

// Relabelling lands through the handler the workspace calls, and the trail says how many labels it ended up with without repeating the user's own words.
func TestV1SetLabelsWritesThroughTheUIHandler(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "nightly")
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	w := f.put("/api/v1/workflows/"+id+"/labels", tok.Token, "key-1", map[string]any{"labels": []string{"prod", "etl"}})
	if w.Code != http.StatusOK {
		t.Fatalf("PUT labels = %d, body %s", w.Code, w.Body.String())
	}
	got := f.labelsOf(t, uid, id)
	if len(got) != 2 || !containsString(got, "prod") || !containsString(got, "etl") {
		t.Fatalf("labels = %v, want prod and etl", got)
	}
	events := f.auditFor(t, uid, auditActionWorkflowLabels)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeSuccess || events[0].ObjectID != id {
		t.Fatalf("workflow.labels events = %+v, want one success on %s", events, id)
	}
	if !strings.Contains(string(events[0].Details), `"labels":2`) {
		t.Fatalf("the record does not say how many labels landed: %s", events[0].Details)
	}

	// Clearing is spelled out, and it works.
	if w := f.put("/api/v1/workflows/"+id+"/labels", tok.Token, "key-2", map[string]any{"labels": []string{}}); w.Code != http.StatusOK {
		t.Fatalf("clearing the labels = %d, body %s", w.Code, w.Body.String())
	}
	if got := f.labelsOf(t, uid, id); len(got) != 0 {
		t.Fatalf("labels after an explicit clear = %v, want none", got)
	}
}

// Reading workflows is not permission to organise them.
func TestV1SetLabelsNeedsTheWorkflowsWriteScope(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "nightly")
	writer := f.mint(t, sess, scopeWorkflowsWrite)
	reader := f.mint(t, sess, scopeWorkflowsRead)

	if w := f.put("/api/v1/workflows/"+id+"/labels", writer.Token, "key-1", map[string]any{"labels": []string{"prod"}}); w.Code != http.StatusOK {
		t.Fatalf("seed relabel = %d, body %s", w.Code, w.Body.String())
	}
	w := f.put("/api/v1/workflows/"+id+"/labels", reader.Token, "key-2", map[string]any{"labels": []string{"stolen"}})
	if w.Code != http.StatusForbidden {
		t.Fatalf("workflows:read relabel = %d, want 403 (body %s)", w.Code, w.Body.String())
	}
	if got := f.labelsOf(t, uid, id); len(got) != 1 || got[0] != "prod" {
		t.Fatalf("labels = %v, want the refused write to have changed nothing", got)
	}
	events := f.deniedFor(t, uid, auditActionWorkflowLabels)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeDenied ||
		!strings.Contains(string(events[0].Details), scopeWorkflowsWrite) {
		t.Fatalf("refusal events = %+v, want one denial naming %s", events, scopeWorkflowsWrite)
	}
}

// The same 404 the canvas gets, for a listed example and for a row the caller was
// never shown.
func TestV1SetLabelsRefusesWhatTheCanvasRefuses(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	other, _ := f.user(t, "stranger@test")
	theirs := f.workflow(t, other, "theirs")
	f.store.Seed("example-1", "example", json.RawMessage(`{"name":"example","nodes":[],"edges":[]}`))
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	body := `{"labels":["mine-now"]}`
	for _, id := range []string{"example-1", theirs, "no-such-workflow"} {
		api := f.put("/api/v1/workflows/"+id+"/labels", tok.Token, "key-"+id, json.RawMessage(body))
		ui := f.sessionPut("/api/workflows/"+id+"/labels", sess, body)
		if api.Code != http.StatusNotFound {
			t.Errorf("PUT labels on %s over the API = %d, want 404 (body %s)", id, api.Code, api.Body.String())
		}
		if api.Code != ui.Code {
			t.Errorf("PUT labels on %s: API %d, UI %d; the two have drifted", id, api.Code, ui.Code)
		}
	}
	if got := f.labelsOf(t, other, theirs); len(got) != 0 {
		t.Fatalf("the other team's labels are now %v", got)
	}
}

// Labels are replaced wholesale, so a body that forgot to mention them would wipe
// the set. It is refused instead, and so is a field the route never declared.
func TestV1SetLabelsRefusesABodyThatWouldSilentlyStripThem(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "nightly")
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	if w := f.put("/api/v1/workflows/"+id+"/labels", tok.Token, "key-1", map[string]any{"labels": []string{"prod"}}); w.Code != http.StatusOK {
		t.Fatalf("seed relabel = %d, body %s", w.Code, w.Body.String())
	}
	// The second carries labels that would have landed, next to a field nobody declared.
	for _, body := range []string{`{}`, `{"labels":["stolen"],"tags":["x"]}`} {
		w := f.put("/api/v1/workflows/"+id+"/labels", tok.Token, "key-"+body, json.RawMessage(body))
		if w.Code != http.StatusBadRequest {
			t.Errorf("PUT labels %s = %d, want 400 (body %s)", body, w.Code, w.Body.String())
		}
		if got := f.labelsOf(t, uid, id); len(got) != 1 || got[0] != "prod" {
			t.Fatalf("PUT labels %s left the labels as %v", body, got)
		}
	}
}

// A role that may not write is refused where every other write is refused.
func TestV1SetLabelsRefusedByRoleIsAuditedOnce(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "nightly")
	tok := f.mint(t, sess, scopeWorkflowsWrite)
	f.srv.Authz = checkerFor(uid, authz.RoleViewer)

	w := f.put("/api/v1/workflows/"+id+"/labels", tok.Token, "key-1", map[string]any{"labels": []string{"prod"}})
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer relabel = %d, want 403 (body %s)", w.Code, w.Body.String())
	}
	if got := f.labelsOf(t, uid, id); len(got) != 0 {
		t.Fatalf("a denied relabel wrote %v", got)
	}
	events := f.auditFor(t, uid, auditActionForRefusal(authz.ActionWorkflowWrite))
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeDenied || events[0].ObjectID != id {
		t.Fatalf("workflow.write events = %+v, want one denial naming %s", events, id)
	}
}

// --- POST /api/v1/runs/{id}/rerun ---

// firedRun dispatches one run over the public API and returns its id.
func (f *v1Fixture) firedRun(t *testing.T, token, key, workflowID, connectorID string) string {
	t.Helper()
	w := f.post("/api/v1/workflows/"+workflowID+"/run", token, key, runBody(connectorID))
	if w.Code != http.StatusOK {
		t.Fatalf("dispatch a run: %d, body %s", w.Code, w.Body.String())
	}
	var got struct {
		RunID string `json:"runId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return got.RunID
}

// runByID returns one of the owner's runs.
func (f *v1Fixture) runByID(t *testing.T, owner, id string) store.Run {
	t.Helper()
	run, err := f.store.GetRun(id, owner)
	if err != nil {
		t.Fatalf("get run %s: %v", id, err)
	}
	return run
}

// A rerun re-dispatches the original's workflow, connector and namespace through
// the handler behind the run view's button.
func TestV1RerunDispatchesThroughTheUIHandler(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)
	first := f.firedRun(t, tok.Token, "key-1", wfID, connID)

	w := f.post("/api/v1/runs/"+first+"/rerun", tok.Token, "key-2", "")
	if w.Code != http.StatusOK {
		t.Fatalf("POST rerun = %d, body %s", w.Code, w.Body.String())
	}
	var got struct {
		RunID string `json:"runId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.RunID == "" || got.RunID == first {
		t.Fatalf("rerun answered %q, want the id of a second run", got.RunID)
	}
	if runs := f.runsFor(t, uid); len(runs) != 2 {
		t.Fatalf("runs = %d, want the original and its rerun", len(runs))
	}
	// The UI handler is what reproduced these, which is the proof it ran.
	second := f.runByID(t, uid, got.RunID)
	if second.WorkflowID != wfID || second.ConnectorID != connID || second.ArgoNamespace != "argo" {
		t.Fatalf("the rerun landed on %s/%s/%s, want the original's %s/%s/argo",
			second.WorkflowID, second.ConnectorID, second.ArgoNamespace, wfID, connID)
	}
	if second.Test || second.Source != "manual" || second.ActorID != uid {
		t.Fatalf("rerun recorded as test=%v source=%q actor=%q, want a manual run by %s", second.Test, second.Source, second.ActorID, uid)
	}
	rerunEvents := 0
	for _, e := range f.auditFor(t, uid, auditActionWorkflowRun) {
		if e.Outcome == store.AuditOutcomeSuccess && strings.Contains(string(e.Details), "rerunOf") {
			rerunEvents++
		}
	}
	if rerunEvents != 1 {
		t.Fatalf("audited reruns = %d, want 1", rerunEvents)
	}

	// A retry of the rerun answers from the record rather than firing a third run.
	retry := f.post("/api/v1/runs/"+first+"/rerun", tok.Token, "key-2", "")
	if retry.Body.String() != w.Body.String() || retry.Header().Get(idempotencyReplayed) != "true" {
		t.Fatalf("the retry answered %s (replayed %q), want the first reply", retry.Body.String(), retry.Header().Get(idempotencyReplayed))
	}
	if runs := f.runsFor(t, uid); len(runs) != 2 {
		t.Fatalf("the retry started a third run: %d runs", len(runs))
	}
}

// A rerun starts a run, so runs:write is what opens it. An authoring token does not.
func TestV1RerunNeedsTheRunsWriteScope(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	runner := f.mint(t, sess, scopeRunsWrite)
	first := f.firedRun(t, runner.Token, "key-1", wfID, connID)

	for _, tok := range []apiTokenView{
		f.mint(t, sess, scopeWorkflowsWrite),
		f.mint(t, sess, scopeRunsRead),
	} {
		w := f.post("/api/v1/runs/"+first+"/rerun", tok.Token, "key-"+tok.ID, "")
		if w.Code != http.StatusForbidden {
			t.Fatalf("rerun with %v = %d, want 403 (body %s)", tok.Scopes, w.Code, w.Body.String())
		}
	}
	if runs := f.runsFor(t, uid); len(runs) != 1 {
		t.Fatalf("a refused rerun dispatched: %d runs", len(runs))
	}
	events := f.deniedFor(t, uid, auditActionWorkflowRun)
	if len(events) != 2 {
		t.Fatalf("refusal events = %d, want one per refused call", len(events))
	}
	for _, e := range events {
		if e.Outcome != store.AuditOutcomeDenied || !strings.Contains(string(e.Details), scopeRunsWrite) {
			t.Fatalf("scope refusal recorded as %+v, want a denial naming %s", e, scopeRunsWrite)
		}
	}
}

// A test run is exempt from the execution quota, and a rerun of one stays a test.
// The public surface refuses it for the same reason it refuses `test` on the way
// in: a two-year token must not be able to start unmetered work.
func TestV1RerunRefusesATestRun(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	for _, seed := range []store.Run{
		{OwnerID: uid, WorkflowID: wfID, ConnectorID: connID, ArgoNamespace: "argo", Phase: "Failed", Source: store.RunSourceTest, Test: true},
		// The legacy shape: source says test, the marker was never written.
		{OwnerID: uid, WorkflowID: wfID, ConnectorID: connID, ArgoNamespace: "argo", Phase: "Failed", Source: store.RunSourceTest},
	} {
		id, err := f.store.CreateRun(seed)
		if err != nil {
			t.Fatalf("seed run: %v", err)
		}
		w := f.post("/api/v1/runs/"+id+"/rerun", tok.Token, "key-"+id, "")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("rerun of a test run = %d, want 400 (body %s)", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "test") {
			t.Fatalf("the refusal %s does not say what it refused", w.Body.String())
		}
	}
	// Two seeded runs and no third: neither refusal dispatched.
	if runs := f.runsFor(t, uid); len(runs) != 2 {
		t.Fatalf("runs = %d, want the two seeded test runs and nothing else", len(runs))
	}
	denials := 0
	for _, e := range f.auditFor(t, uid, auditActionWorkflowRun) {
		if e.Outcome == store.AuditOutcomeDenied && strings.Contains(string(e.Details), "rerun_of_test_run") {
			denials++
		}
	}
	if denials != 2 {
		t.Fatalf("audited test-rerun refusals = %d, want 2", denials)
	}
}

// Another team's run is indistinguishable from one that never existed, over the
// API exactly as in the UI.
func TestV1RerunRefusesWhatTheCanvasRefuses(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	other, otherSess := f.user(t, "stranger@test")
	wfID, connID := f.runnable(t, other)
	theirToken := f.mint(t, otherSess, scopeRunsWrite)
	theirs := f.firedRun(t, theirToken.Token, "key-1", wfID, connID)
	tok := f.mint(t, sess, scopeRunsWrite)

	for _, id := range []string{theirs, "no-such-run"} {
		api := f.post("/api/v1/runs/"+id+"/rerun", tok.Token, "key-"+id, "")
		ui := f.sessionPost("/api/runs/"+id+"/rerun", sess, "")
		if api.Code != http.StatusNotFound {
			t.Errorf("rerun of %s over the API = %d, want 404 (body %s)", id, api.Code, api.Body.String())
		}
		if api.Code != ui.Code {
			t.Errorf("rerun of %s: API %d, UI %d; the two have drifted", id, api.Code, ui.Code)
		}
	}
	if runs := f.runsFor(t, other); len(runs) != 1 {
		t.Fatalf("the other team now holds %d runs", len(runs))
	}
	if runs := f.runsFor(t, uid); len(runs) != 0 {
		t.Fatalf("a refused rerun dispatched into the caller's own workspace: %d runs", len(runs))
	}
}

// A role that may not run is refused at the choke point, and the attempt lands in
// the trail once.
func TestV1RerunRefusedByRoleIsAuditedOnce(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)
	first := f.firedRun(t, tok.Token, "key-1", wfID, connID)
	f.srv.Authz = checkerFor(uid, authz.RoleViewer)

	w := f.post("/api/v1/runs/"+first+"/rerun", tok.Token, "key-2", "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer rerun = %d, want 403 (body %s)", w.Code, w.Body.String())
	}
	if runs := f.runsFor(t, uid); len(runs) != 1 {
		t.Fatalf("a denied rerun dispatched: %d runs", len(runs))
	}
	denials := 0
	for _, e := range f.auditFor(t, uid, auditActionWorkflowRun) {
		if e.Outcome == store.AuditOutcomeDenied {
			denials++
			if e.ObjectType != "workflow" || e.ObjectID != wfID {
				t.Fatalf("the denial named %s/%s, want workflow/%s", e.ObjectType, e.ObjectID, wfID)
			}
		}
	}
	if denials != 1 {
		t.Fatalf("workflow.run denials = %d, want exactly 1 (a second would be the double-record bug)", denials)
	}
}

// --- the same three as MCP tools ---

// The tool is the endpoint: a token that may save but not destroy is never shown
// the delete tool, and is refused the same 403 if it calls it anyway.
func TestMCPDeleteWorkflowNeedsTheDeleteScope(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "doomed")
	writer := f.mint(t, sess, scopeWorkflowsWrite)

	for _, name := range f.toolNames(t, writer.Token) {
		if name == "dagweave_delete_workflow" {
			t.Fatal("a workflows:write token was offered the delete tool")
		}
	}
	w, _ := f.callTool(t, writer.Token, "dagweave_delete_workflow", map[string]any{
		"workflowId": id, mcpIdempotencyArg: "key-1",
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("out-of-scope delete tool = %d, want 403", w.Code)
	}
	if !f.has(t, uid, id) {
		t.Fatal("the refused tool call deleted the workflow")
	}

	deleter := f.mint(t, sess, scopeWorkflowsDelete)
	_, resp := f.callTool(t, deleter.Token, "dagweave_delete_workflow", map[string]any{
		"workflowId": id, mcpIdempotencyArg: "key-2",
	})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("the delete tool failed: %s", text)
	}
	if f.has(t, uid, id) {
		t.Fatal("the in-scope tool call left the workflow behind")
	}
}

// The label tool carries a real list, not a string that looks like one, and says
// so when a model sends the wrong shape.
func TestMCPSetWorkflowLabelsCarriesTheWholeList(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "nightly")
	tok := f.mint(t, sess, allScopes()...)

	_, resp := f.callTool(t, tok.Token, "dagweave_set_workflow_labels", map[string]any{
		"workflowId": id, "labels": []any{"prod", "etl"}, mcpIdempotencyArg: "key-1",
	})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("the label tool failed: %s", text)
	}
	if got := f.labelsOf(t, uid, id); len(got) != 2 {
		t.Fatalf("labels = %v, want both of them", got)
	}

	_, resp = f.callTool(t, tok.Token, "dagweave_set_workflow_labels", map[string]any{
		"workflowId": id, "labels": "prod,etl", mcpIdempotencyArg: "key-2",
	})
	text, isErr := toolText(t, resp)
	if !isErr || !strings.Contains(text, "labels") {
		t.Fatalf("a string where the list goes answered %q (isError %v), want a refusal naming labels", text, isErr)
	}
	if got := f.labelsOf(t, uid, id); len(got) != 2 {
		t.Fatalf("the refused call changed the labels to %v", got)
	}
}

// The rerun tool is the rerun endpoint, so a repeated key answers from the record
// rather than starting a third run.
func TestMCPRerunRunReplaysARetriedKey(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, allScopes()...)
	first := f.firedRun(t, tok.Token, "key-1", wfID, connID)

	args := map[string]any{"runId": first, mcpIdempotencyArg: "key-2"}
	_, resp := f.callTool(t, tok.Token, "dagweave_rerun_run", args)
	text, isErr := toolText(t, resp)
	if isErr {
		t.Fatalf("the rerun tool failed: %s", text)
	}
	_, resp = f.callTool(t, tok.Token, "dagweave_rerun_run", args)
	retry, isErr := toolText(t, resp)
	if isErr {
		t.Fatalf("the retry failed: %s", retry)
	}
	if retry != text {
		t.Fatalf("the retry answered %s, want the first reply %s", retry, text)
	}
	if runs := f.runsFor(t, uid); len(runs) != 2 {
		t.Fatalf("the retried tool call left %d runs, want the original and one rerun", len(runs))
	}
}
