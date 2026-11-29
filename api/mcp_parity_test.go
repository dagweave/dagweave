package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// paramWorkflow seeds a runnable workflow that declares one parameter.
func (f *v1Fixture) paramWorkflow(t *testing.T, owner string) (workflowID, connectorID string) {
	t.Helper()
	_, connectorID = f.runnable(t, owner)
	raw, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatalf("read ir: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode ir: %v", err)
	}
	doc["params"] = []map[string]string{{"name": "region", "value": ""}}
	ir, _ := json.Marshal(doc)
	workflowID, err = f.store.Create(ir, "with-params", "", owner)
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	return workflowID, connectorID
}

func TestV1ListNamesAGenerateNameOnlyWorkflow(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	if _, err := f.store.Create(json.RawMessage(`{"generateName":"nightly-report-","nodes":[]}`), "", "", uid); err != nil {
		t.Fatalf("create: %v", err)
	}
	tok := f.mint(t, sess, scopeWorkflowsRead)
	w := f.get("/api/v1/workflows?q=nightly", tok.Token)
	if !strings.Contains(w.Body.String(), `"name":"nightly-report"`) {
		t.Fatalf("GET workflows = %d %s, want the row named nightly-report", w.Code, w.Body.String())
	}
}

func TestMCPRunWorkflowPassesParams(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.paramWorkflow(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	_, resp := f.callTool(t, tok.Token, "dagweave_run_workflow", map[string]any{
		"workflowId": wfID, "connectorId": connID, "namespace": "argo",
		"params": map[string]any{"region": "eu-west"}, mcpIdempotencyArg: "p-1",
	})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("run with params failed: %s", text)
	}
	runs := f.runsFor(t, uid)
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	run := f.runByID(t, uid, runs[0].ID)
	var got map[string]string
	if err := json.Unmarshal(run.Params, &got); err != nil || got["region"] != "eu-west" {
		t.Fatalf("run params = %s (%v), want region=eu-west", run.Params, err)
	}

	// Values must be strings, as in the endpoint's body.
	_, resp = f.callTool(t, tok.Token, "dagweave_run_workflow", map[string]any{
		"workflowId": wfID, "connectorId": connID, "namespace": "argo",
		"params": map[string]any{"region": 3}, mcpIdempotencyArg: "p-2",
	})
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, "params") {
		t.Fatalf("a numeric param answered %q (isError %v), want a refusal naming params", text, isErr)
	}
	if n := len(f.runsFor(t, uid)); n != 1 {
		t.Fatalf("the refused call dispatched: %d runs", n)
	}
}

// Two required parameters with no defaults, declared the three ways a template can.
var twoRequiredParams = map[string]string{
	"template with workflow parameters": `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: two-required
spec:
  entrypoint: main
  arguments:
    parameters:
      - name: region
      - name: tier
  templates:
    - name: main
      container:
        image: alpine:3.19
        command: [echo, "{{workflow.parameters.region}}", "{{workflow.parameters.tier}}"]
`,
	"template with entrypoint inputs": `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: two-required
spec:
  entrypoint: main
  templates:
    - name: main
      inputs:
        parameters:
          - name: region
          - name: tier
      container:
        image: alpine:3.19
        command: [echo, "{{inputs.parameters.region}}", "{{inputs.parameters.tier}}"]
`,
	"workflow with entrypoint inputs": `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: two-required-
spec:
  entrypoint: main
  templates:
    - name: main
      inputs:
        parameters:
          - name: region
          - name: tier
      container:
        image: alpine:3.19
        command: [echo, "{{inputs.parameters.region}}", "{{inputs.parameters.tier}}"]
`,
}

func TestRunSuppliesRequiredParamsWithoutDefaults(t *testing.T) {
	for shape, doc := range twoRequiredParams {
		t.Run(shape, func(t *testing.T) {
			f := newV1Fixture(t)
			uid, sess := f.user(t, "owner@test")
			_, connID := f.runnable(t, uid)
			tok := f.mint(t, sess, scopeWorkflowsWrite, scopeRunsWrite)
			created := f.postSave(tok.Token, "key-1", map[string]any{"workflow": doc})
			if created.Code != http.StatusOK {
				t.Fatalf("save = %d, body %s", created.Code, created.Body.String())
			}
			id := saved(t, created).ID
			both := map[string]string{"region": "eu", "tier": "gold"}
			runBody := func(params map[string]string) string {
				b, _ := json.Marshal(map[string]any{"connectorId": connID, "namespace": "argo", "params": params})
				return string(b)
			}

			if w := f.post("/api/v1/workflows/"+id+"/run", tok.Token, "r-1", runBody(both)); w.Code != http.StatusOK {
				t.Fatalf("REST run with both = %d, body %s", w.Code, w.Body.String())
			}
			_, resp := f.callTool(t, tok.Token, "dagweave_run_workflow", map[string]any{
				"workflowId": id, "connectorId": connID, "namespace": "argo",
				"params": map[string]any{"region": "eu", "tier": "gold"}, mcpIdempotencyArg: "m-1",
			})
			if text, isErr := toolText(t, resp); isErr {
				t.Fatalf("MCP run with both failed: %s", text)
			}
			r := httptest.NewRequest(http.MethodPost, "/api/workflows/"+id+"/run", strings.NewReader(runBody(both)))
			r.Header.Set(csrfHeader, "1")
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
			ui := httptest.NewRecorder()
			f.srv.Handler().ServeHTTP(ui, r)
			if ui.Code != http.StatusOK {
				t.Fatalf("UI run with both = %d, body %s", ui.Code, ui.Body.String())
			}

			want := `Parameter \"tier\" has no default, so the run has to supply it. Add a value for it to params.`
			w := f.post("/api/v1/workflows/"+id+"/run", tok.Token, "r-2", runBody(map[string]string{"region": "eu"}))
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), want) {
				t.Fatalf("run without tier = %d %s, want 400 naming tier", w.Code, w.Body.String())
			}
			if n := len(f.runsFor(t, uid)); n != 3 {
				t.Fatalf("runs = %d, want the three that carried both values", n)
			}
		})
	}
}

// uiEdit saves the stored workflow from a browser session with one string swapped.
func (f *v1Fixture) uiEdit(t *testing.T, owner, session, id, from, to string) {
	t.Helper()
	ir := strings.Replace(string(f.storedIR(t, owner, id)), from, to, 1)
	if w := f.sessionPut("/api/workflows/"+id, session, ir); w.Code != http.StatusOK {
		t.Fatalf("UI save = %d, body %s", w.Code, w.Body.String())
	}
}

// A client that read, lost a race to a UI save and was refused can recover by reading again.
func TestV1StaleUpdateRecoversByReadingAgain(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsRead, scopeWorkflowsWrite)
	id := saved(t, f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft})).ID

	read := f.get("/api/v1/workflows/"+id, tok.Token)
	readVersion := strings.Trim(read.Header().Get("ETag"), `"`)
	if readVersion != workflowVersion(read.Body.Bytes()) {
		t.Fatalf("GET ETag %q does not fingerprint the body", readVersion)
	}
	listed := f.get("/api/v1/workflows", tok.Token)
	if !strings.Contains(listed.Body.String(), `"version":"`+readVersion+`"`) {
		t.Fatalf("list %s does not carry the version %s", listed.Body.String(), readVersion)
	}

	f.uiEdit(t, uid, sess, id, "hi", "from the ui")

	mine := strings.Replace(goodDraft, "command: [echo, hi]", "command: [echo, mine]", 1)
	stale := f.put("/api/v1/workflows/"+id, tok.Token, "key-2", map[string]any{"workflow": mine, "baseVersion": readVersion})
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale update = %d, want 409 (body %s)", stale.Code, stale.Body.String())
	}
	reread := f.get("/api/v1/workflows/"+id, tok.Token)
	current := strings.Trim(reread.Header().Get("ETag"), `"`)
	if current == readVersion || !strings.Contains(stale.Body.String(), current) {
		t.Fatalf("refusal %s does not name the current version %s", stale.Body.String(), current)
	}

	// The refusal released its key, so the same key works once it quotes the current version.
	w := f.put("/api/v1/workflows/"+id, tok.Token, "key-2", map[string]any{"workflow": mine, "baseVersion": current})
	if w.Code != http.StatusOK {
		t.Fatalf("update after re-reading = %d, body %s", w.Code, w.Body.String())
	}
	if !strings.Contains(string(f.storedIR(t, uid, id)), "mine") {
		t.Fatal("the recovered update did not land")
	}
	if etag := strings.Trim(w.Header().Get("ETag"), `"`); etag != saved(t, w).Version {
		t.Fatalf("update ETag %q is not the version it answered", etag)
	}

	// If-Match is the canvas's check, and a v1 update honours it too.
	r := httptest.NewRequest(http.MethodPut, "/api/v1/workflows/"+id, strings.NewReader(
		`{"workflow":`+strconvQuote(mine)+`,"baseVersion":"`+saved(t, w).Version+`"}`))
	r.Header.Set("Authorization", "Bearer "+tok.Token)
	r.Header.Set(idempotencyHeader, "key-3")
	r.Header.Set("If-Match", `"`+readVersion+`"`)
	stale = httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(stale, r)
	if stale.Code != http.StatusConflict {
		t.Fatalf("update with a stale If-Match = %d, want 409 (body %s)", stale.Code, stale.Body.String())
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The same race over MCP: the get's second block and the list rows give the version to quote.
func TestMCPStaleUpdateRecoversByReadingAgain(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsRead, scopeWorkflowsWrite)
	id := saved(t, f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft})).ID

	getVersion := func() string {
		t.Helper()
		_, resp := f.callTool(t, tok.Token, "dagweave_get_workflow", map[string]any{"workflowId": id})
		content := resp.Result.(map[string]any)["content"].([]any)
		if len(content) != 2 {
			t.Fatalf("get_workflow content = %v, want the document and its version", content)
		}
		text := content[1].(map[string]any)["text"].(string)
		return strings.TrimPrefix(text, "version: ")
	}
	first := getVersion()
	if first != workflowVersion(f.storedIR(t, uid, id)) {
		t.Fatalf("get_workflow version %q is not the stored version", first)
	}

	f.uiEdit(t, uid, sess, id, "hi", "from the ui")

	mine := strings.Replace(goodDraft, "command: [echo, hi]", "command: [echo, mine]", 1)
	args := map[string]any{"workflowId": id, "workflow": mine, "baseVersion": first, mcpIdempotencyArg: "m-1"}
	_, resp := f.callTool(t, tok.Token, "dagweave_update_workflow", args)
	text, isErr := toolText(t, resp)
	current := getVersion()
	if !isErr || !strings.Contains(text, current) {
		t.Fatalf("stale update answered %q (isError %v), want a refusal naming %s", text, isErr, current)
	}

	_, resp = f.callTool(t, tok.Token, "dagweave_list_workflows", nil)
	if listed, _ := toolText(t, resp); !strings.Contains(listed, current) {
		t.Fatalf("list_workflows %s does not carry the current version", listed)
	}

	args["baseVersion"] = current
	_, resp = f.callTool(t, tok.Token, "dagweave_update_workflow", args)
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("update after re-reading failed: %s", text)
	}
}
