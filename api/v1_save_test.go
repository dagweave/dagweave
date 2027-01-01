package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// put issues a bearer-authenticated update, the way post issues a create.
func (f *v1Fixture) put(path, token, key string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(raw))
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

// postSave issues a create with an idempotency key and a JSON body.
func (f *v1Fixture) postSave(token, key string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	return f.post("/api/v1/workflows", token, key, string(raw))
}

// saved decodes the {id, version} a successful save answers with.
func saved(t *testing.T, w *httptest.ResponseRecorder) v1SavedWorkflow {
	t.Helper()
	var got v1SavedWorkflow
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	if got.ID == "" || got.Version == "" {
		t.Fatalf("save answered %s, want an id and a version", w.Body.String())
	}
	return got
}

// storedIR is the workflow body the owner actually holds under id.
func (f *v1Fixture) storedIR(t *testing.T, owner, id string) []byte {
	t.Helper()
	ir, err := f.store.Get(id, owner)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	return ir
}

// A draft that passes the check is created by the handler the canvas posts to,
// and is a workflow the team can read back afterwards.
func TestV1CreateWorkflowStoresACheckedDraft(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsWrite, scopeWorkflowsRead)

	w := f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft})
	if w.Code != http.StatusOK {
		t.Fatalf("POST create = %d, body %s", w.Code, w.Body.String())
	}
	got := saved(t, w)

	list := mustList(t, f.store, uid)
	if len(list) != 1 || list[0].ID != got.ID {
		t.Fatalf("store holds %+v, want the one created workflow %s", list, got.ID)
	}
	ir := f.storedIR(t, uid, got.ID)
	if got.Version != workflowVersion(ir) {
		t.Fatalf("version %s does not fingerprint what was stored", got.Version)
	}
	// The graph, not the YAML: the save stored what the checker compiled, exactly as an import would.
	if res := validateWorkflowDocument(ir); !res.Valid || res.Format != formatIR {
		t.Fatalf("what was stored is not valid IR: format %s faults %+v", res.Format, res.Faults)
	}

	// Readable afterwards, through the public read the same token carries.
	read := f.get("/api/v1/workflows", tok.Token)
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), got.ID) {
		t.Fatalf("GET workflows = %d body %s, want the new workflow", read.Code, read.Body.String())
	}
	events := f.auditFor(t, uid, auditActionWorkflowCreate)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeSuccess || events[0].ActorUserID != uid {
		t.Fatalf("workflow.create events = %+v, want one success by %s", events, uid)
	}
}

// The gate: a machine's draft meets the checks a canvas save meets, so a broken one is refused with its faults and never lands.
func TestV1CreateWorkflowRefusesABadDraftAndStoresNothing(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	w := f.postSave(tok.Token, "key-1", map[string]any{"workflow": badDraft})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST a broken draft = %d, body %s", w.Code, w.Body.String())
	}
	var res workflowValidation
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	if res.Valid {
		t.Fatal("the refusal called the draft valid")
	}
	// The refusal is only useful if it says where to look, and it is the same answer the check gives.
	if _, ok := faultAt(res, "spec.templates[0].dag.tasks[1].template"); !ok {
		t.Fatalf("the refusal named no fault at the broken template reference: %+v", res.Faults)
	}
	if len(res.Faults) != len(validateWorkflowDocument([]byte(badDraft)).Faults) {
		t.Fatalf("the save reported %d faults, the check reports %d", len(res.Faults), len(validateWorkflowDocument([]byte(badDraft)).Faults))
	}
	if list := mustList(t, f.store, uid); len(list) != 0 {
		t.Fatalf("a refused draft was stored: %+v", list)
	}
	events := f.auditFor(t, uid, auditActionWorkflowCreate)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("workflow.create events = %+v, want one denial", events)
	}
	if !strings.Contains(string(events[0].Details), "invalid_workflow") {
		t.Fatalf("the denial does not say why: %s", events[0].Details)
	}
}

// This draft is well-formed everywhere the document itself is read: it parses,
// every template it names exists, every task it depends on exists. It is refused
// because the cluster would refuse it, which the save learns by putting the
// compiled bytes to the same admission rules the dispatch uses. A model that
// could store this would find out at the first run instead.
func TestV1CreateWorkflowRefusesADraftTheClusterWouldNotAdmit(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	draft := `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: draft-
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: build
            template: run
    - name: run
      inputs:
        parameters:
          - name: tag
      container:
        image: alpine:3.19
        command: [sh, -c, "echo {{inputs.parameters.tag}}"]
`
	w := f.postSave(tok.Token, "key-1", map[string]any{"workflow": draft})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST a draft the cluster refuses = %d, body %s", w.Code, w.Body.String())
	}
	var res workflowValidation
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	if res.Valid {
		t.Fatal("the refusal called the draft valid")
	}
	var named bool
	for _, fault := range res.Faults {
		if fault.Rule == ruleNotAccepted && strings.Contains(fault.Message, "inputs.parameters.tag was not supplied") {
			named = true
		}
	}
	if !named {
		t.Fatalf("the refusal never says the cluster would not take it: %+v", res.Faults)
	}
	if list := mustList(t, f.store, uid); len(list) != 0 {
		t.Fatalf("a refused draft was stored: %+v", list)
	}
	events := f.auditFor(t, uid, auditActionWorkflowCreate)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("workflow.create events = %+v, want one denial", events)
	}
}

// Authoring is its own scope: a token that could read workflows cannot write one,
// and the refusal is in the trail like any other blocked attempt.
func TestV1SaveNeedsTheWorkflowsWriteScope(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	reader := f.mint(t, sess, scopeWorkflowsRead)
	writer := f.mint(t, sess, scopeWorkflowsWrite)

	existing := f.postSave(writer.Token, "key-1", map[string]any{"workflow": goodDraft})
	if existing.Code != http.StatusOK {
		t.Fatalf("seed create = %d, body %s", existing.Code, existing.Body.String())
	}
	seed := saved(t, existing)

	create := f.postSave(reader.Token, "key-2", map[string]any{"workflow": goodDraft})
	if create.Code != http.StatusForbidden {
		t.Fatalf("workflows:read create = %d, want 403 (body %s)", create.Code, create.Body.String())
	}
	update := f.put("/api/v1/workflows/"+seed.ID, reader.Token, "key-3",
		map[string]any{"workflow": goodDraft, "baseVersion": seed.Version})
	if update.Code != http.StatusForbidden {
		t.Fatalf("workflows:read update = %d, want 403 (body %s)", update.Code, update.Body.String())
	}
	if list := mustList(t, f.store, uid); len(list) != 1 {
		t.Fatalf("the refused writes changed the workspace: %+v", list)
	}
	if v := workflowVersion(f.storedIR(t, uid, seed.ID)); v != seed.Version {
		t.Fatal("the refused update changed the stored workflow")
	}

	events := append(f.auditFor(t, uid, auditActionWorkflowUpdate), f.deniedFor(t, uid, auditActionWorkflowCreate)...)
	if len(events) != 2 {
		t.Fatalf("refusal events = %d, want one per refused call", len(events))
	}
	for _, e := range events {
		if e.Outcome != store.AuditOutcomeDenied || !strings.Contains(string(e.Details), scopeWorkflowsWrite) {
			t.Fatalf("scope refusal recorded as %+v, want a denial naming %s", e, scopeWorkflowsWrite)
		}
	}
}

// deniedFor is auditFor narrowed to the refusals.
func (f *v1Fixture) deniedFor(t *testing.T, owner, action string) []store.AuditEvent {
	t.Helper()
	var out []store.AuditEvent
	for _, e := range f.auditFor(t, owner, action) {
		if e.Outcome == store.AuditOutcomeDenied {
			out = append(out, e)
		}
	}
	return out
}

// succeededFor is auditFor narrowed to what went through.
func (f *v1Fixture) succeededFor(t *testing.T, owner, action string) []store.AuditEvent {
	t.Helper()
	var out []store.AuditEvent
	for _, e := range f.auditFor(t, owner, action) {
		if e.Outcome == store.AuditOutcomeSuccess {
			out = append(out, e)
		}
	}
	return out
}

// Writing is not a way in: a token that can author cannot read a single workflow.
func TestV1WriteScopeDoesNotWidenReads(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	if w := f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft}); w.Code != http.StatusOK {
		t.Fatalf("workflows:write create = %d, body %s", w.Code, w.Body.String())
	}
	for _, c := range []struct {
		what string
		w    *httptest.ResponseRecorder
	}{
		{"listing workflows", f.get("/api/v1/workflows", tok.Token)},
		{"checking a draft", f.postV1("/api/v1/workflows/validate", tok.Token, map[string]any{"workflow": goodDraft})},
		{"listing runs", f.get("/api/v1/runs", tok.Token)},
	} {
		if c.w.Code != http.StatusForbidden {
			t.Errorf("%s with workflows:write = %d, want 403 (body %s)", c.what, c.w.Code, c.w.Body.String())
		}
	}
	// The same person still reads everything in the UI; the scope narrowed the token, not them.
	if ui := f.session("/api/workflows", sess); ui.Code != http.StatusOK {
		t.Fatalf("the minting user lists workflows in the UI = %d, want 200", ui.Code)
	}
	if list := mustList(t, f.store, uid); len(list) != 1 {
		t.Fatalf("workspace = %+v, want the one workflow the write created", list)
	}
}

// An update replaces the stored graph through the handler the canvas saves with.
func TestV1UpdateWorkflowReplacesTheStoredGraph(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	first := saved(t, f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft}))
	edited := strings.Replace(goodDraft, "command: [echo, hi]", "command: [echo, goodbye]", 1)

	w := f.put("/api/v1/workflows/"+first.ID, tok.Token, "key-2",
		map[string]any{"workflow": edited, "baseVersion": first.Version})
	if w.Code != http.StatusOK {
		t.Fatalf("PUT update = %d, body %s", w.Code, w.Body.String())
	}
	got := saved(t, w)
	if got.ID != first.ID {
		t.Fatalf("update answered id %s, want %s", got.ID, first.ID)
	}
	if got.Version == first.Version {
		t.Fatal("the version did not move, so a later stale save would be accepted")
	}
	ir := f.storedIR(t, uid, first.ID)
	if !strings.Contains(string(ir), "goodbye") {
		t.Fatalf("the edit did not land: %s", ir)
	}
	if got.Version != workflowVersion(ir) {
		t.Fatal("the returned version does not fingerprint what is stored")
	}
	if list := mustList(t, f.store, uid); len(list) != 1 {
		t.Fatalf("the update made a second workflow: %+v", list)
	}
	events := f.auditFor(t, uid, auditActionWorkflowUpdate)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeSuccess || events[0].ObjectID != first.ID {
		t.Fatalf("workflow.update events = %+v, want one success on %s", events, first.ID)
	}
}

// Two editors, one workflow: the second save has to have seen the first.
func TestV1UpdateRefusesAStaleBaseVersionRatherThanClobbering(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	first := saved(t, f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft}))
	theirs := strings.Replace(goodDraft, "command: [echo, hi]", "command: [echo, theirs]", 1)
	current := saved(t, f.put("/api/v1/workflows/"+first.ID, tok.Token, "key-2",
		map[string]any{"workflow": theirs, "baseVersion": first.Version}))

	mine := strings.Replace(goodDraft, "command: [echo, hi]", "command: [echo, mine]", 1)
	w := f.put("/api/v1/workflows/"+first.ID, tok.Token, "key-3",
		map[string]any{"workflow": mine, "baseVersion": first.Version})
	if w.Code != http.StatusConflict {
		t.Fatalf("a save off a stale version = %d, want 409 (body %s)", w.Code, w.Body.String())
	}
	ir := f.storedIR(t, uid, first.ID)
	if strings.Contains(string(ir), "mine") || !strings.Contains(string(ir), "theirs") {
		t.Fatalf("the stale save clobbered the other edit: %s", ir)
	}
	if workflowVersion(ir) != current.Version {
		t.Fatal("the stored workflow moved on a refused save")
	}
	// Quoting what is actually there now is how the loser recovers.
	retry := f.put("/api/v1/workflows/"+first.ID, tok.Token, "key-4",
		map[string]any{"workflow": mine, "baseVersion": current.Version})
	if retry.Code != http.StatusOK {
		t.Fatalf("re-save off the current version = %d, body %s", retry.Code, retry.Body.String())
	}
	denials := 0
	for _, e := range f.auditFor(t, uid, auditActionWorkflowUpdate) {
		if e.Outcome == store.AuditOutcomeDenied && strings.Contains(string(e.Details), "stale_base_version") {
			denials++
		}
	}
	if denials != 1 {
		t.Fatalf("stale-version denials in the trail = %d, want 1", denials)
	}
}

// An empty-owner example's id is public (GET /api/blueprints), so a save against it has to be refused, not applied.
func TestV1UpdateRefusesASeededExample(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsWrite, scopeWorkflowsRead)
	f.store.Seed("example-1", "example", json.RawMessage(`{"name":"example","nodes":[],"edges":[]}`))

	listed := f.get("/api/v1/workflows", tok.Token)
	if strings.Contains(listed.Body.String(), "example-1") {
		t.Fatalf("an empty-owner example is listed to a team: %s", listed.Body.String())
	}
	before := f.storedIR(t, store.GlobalOwner, "example-1")

	// No save ever handed out a version for an example, so a caller invents one.
	for _, version := range []string{"a-version-it-never-got", workflowVersion(before)} {
		w := f.put("/api/v1/workflows/example-1", tok.Token, "key-"+version,
			map[string]any{"workflow": goodDraft, "baseVersion": version})
		if w.Code != http.StatusNotFound {
			t.Fatalf("saving over a seeded example with %q = %d, want 404 (body %s)", version, w.Code, w.Body.String())
		}
	}
	if after := f.storedIR(t, store.GlobalOwner, "example-1"); !bytes.Equal(before, after) {
		t.Fatalf("the example was overwritten: %s", after)
	}
}

// A save that never says which version it is replacing cannot be checked at all.
func TestV1UpdateNeedsABaseVersion(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsWrite)

	first := saved(t, f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft}))
	edited := strings.Replace(goodDraft, "command: [echo, hi]", "command: [echo, edited]", 1)

	w := f.put("/api/v1/workflows/"+first.ID, tok.Token, "key-2", map[string]any{"workflow": edited})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("update without a baseVersion = %d, want 400 (body %s)", w.Code, w.Body.String())
	}
	if ir := f.storedIR(t, uid, first.ID); strings.Contains(string(ir), "edited") {
		t.Fatal("the unchecked update landed anyway")
	}
}

// The save tools are the save endpoints: the same scope opens both, and a token
// without it is neither shown them nor served by them.
func TestMCPSaveToolsNeedTheWorkflowsWriteScope(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	for _, name := range f.toolNames(t, tok.Token) {
		if name == "dagweave_create_workflow" || name == "dagweave_update_workflow" {
			t.Fatalf("a workflows:read token was offered %s", name)
		}
	}
	w, _ := f.callTool(t, tok.Token, "dagweave_create_workflow", map[string]any{
		"workflow": goodDraft, mcpIdempotencyArg: "key-1",
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("out-of-scope save tool = %d, want 403", w.Code)
	}
	if list := mustList(t, f.store, uid); len(list) != 0 {
		t.Fatalf("the refused tool call stored %+v", list)
	}
}

// A model saves the same bytes it checked, and a retried key answers from the
// record rather than making a second workflow.
func TestMCPCreateWorkflowToolSavesOncePerKey(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, allScopes()...)

	args := map[string]any{"workflow": goodDraft, mcpIdempotencyArg: "key-1"}
	_, first := f.callTool(t, tok.Token, "dagweave_create_workflow", args)
	firstText, isErr := toolText(t, first)
	if isErr {
		t.Fatalf("the save tool failed: %s", firstText)
	}
	_, second := f.callTool(t, tok.Token, "dagweave_create_workflow", args)
	secondText, isErr := toolText(t, second)
	if isErr {
		t.Fatalf("the retry failed: %s", secondText)
	}
	if firstText != secondText {
		t.Fatalf("the retry answered %s, want the first reply %s", secondText, firstText)
	}
	if list := mustList(t, f.store, uid); len(list) != 1 {
		t.Fatalf("the retried tool call stored %d workflows, want 1", len(list))
	}
}

// The tool hands back the faults, not a shrug, so the model can fix its draft.
func TestMCPCreateWorkflowToolReturnsTheFaultsOfABadDraft(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, allScopes()...)

	_, resp := f.callTool(t, tok.Token, "dagweave_create_workflow", map[string]any{
		"workflow": badDraft, mcpIdempotencyArg: "key-1",
	})
	text, isErr := toolText(t, resp)
	if !isErr {
		t.Fatalf("a broken draft came back as a success: %s", text)
	}
	var res workflowValidation
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		t.Fatalf("the tool did not return the check's answer, it returned %q", text)
	}
	if res.Valid || len(res.Faults) == 0 {
		t.Fatalf("the refusal carried no faults: %+v", res)
	}
	if list := mustList(t, f.store, uid); len(list) != 0 {
		t.Fatalf("the refused tool call stored %+v", list)
	}
}

// The update tool round-trips the version its own create handed back.
func TestMCPUpdateWorkflowToolEditsWhatCreateMade(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, allScopes()...)

	_, made := f.callTool(t, tok.Token, "dagweave_create_workflow", map[string]any{
		"workflow": goodDraft, mcpIdempotencyArg: "key-1",
	})
	text, isErr := toolText(t, made)
	if isErr {
		t.Fatalf("the save tool failed: %s", text)
	}
	var first v1SavedWorkflow
	if err := json.Unmarshal([]byte(text), &first); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}

	edited := strings.Replace(goodDraft, "command: [echo, hi]", "command: [echo, second-draft]", 1)
	_, resp := f.callTool(t, tok.Token, "dagweave_update_workflow", map[string]any{
		"workflowId": first.ID, "workflow": edited, "baseVersion": first.Version, mcpIdempotencyArg: "key-2",
	})
	text, isErr = toolText(t, resp)
	if isErr {
		t.Fatalf("the update tool failed: %s", text)
	}
	if ir := f.storedIR(t, uid, first.ID); !strings.Contains(string(ir), "second-draft") {
		t.Fatalf("the tool's edit did not land: %s", ir)
	}
	if list := mustList(t, f.store, uid); len(list) != 1 {
		t.Fatalf("the update tool made a second workflow: %+v", list)
	}
}
