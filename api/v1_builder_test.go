package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// v1ReadCase is one public read and the UI route it has to agree with.
type v1ReadCase struct {
	v1, ui, tool string
	args         map[string]any
	// timed says the body carries the time it was read, so only the status is compared.
	timed bool
}

// assertReadsMatchTheUI checks each read against the UI's answer and its tool against the read.
func assertReadsMatchTheUI(t *testing.T, f *v1Fixture, token, session string, cases []v1ReadCase) {
	t.Helper()
	for _, c := range cases {
		api := f.get(c.v1, token)
		ui := f.session(c.ui, session)
		if api.Code != http.StatusOK || ui.Code != http.StatusOK || (!c.timed && api.Body.String() != ui.Body.String()) {
			t.Errorf("GET %s = %d %.200s, but the UI's %s answered %d %.200s", c.v1, api.Code, api.Body.String(), c.ui, ui.Code, ui.Body.String())
			continue
		}
		_, resp := f.callTool(t, token, c.tool, c.args)
		if text, isErr := toolText(t, resp); isErr || (!c.timed && text != strings.TrimSpace(api.Body.String())) {
			t.Errorf("%s returned %.200q (isError %v), want the endpoint's body", c.tool, text, isErr)
		}
	}
}

func TestV1BuilderReadsMatchTheUI(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	if _, err := f.store.CreateTrigger(store.Trigger{OwnerID: uid, WorkflowID: wfID, ConnectorID: connID, Namespace: "argo", Type: store.TriggerTypeManual}); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	tok := f.mint(t, sess, allScopes()...)
	assertReadsMatchTheUI(t, f, tok.Token, sess, []v1ReadCase{
		{"/api/v1/ir-schema", "/api/ir-schema", "dagweave_get_ir_schema", nil, false},
		{"/api/v1/blueprints", "/api/blueprints", "dagweave_list_blueprints", nil, false},
		{"/api/v1/catalog", "/api/catalog", "dagweave_list_catalog", nil, false},
		{"/api/v1/expressions/vocabulary", "/api/expressions/vocabulary", "dagweave_get_expression_vocabulary", nil, false},
		{"/api/v1/schedule-preview?spec=0+3+*+*+*", "/api/schedule-preview?spec=0+3+*+*+*", "dagweave_preview_schedule", map[string]any{"spec": "0 3 * * *"}, false},
		{"/api/v1/workflows/" + wfID + "/triggers", "/api/workflows/" + wfID + "/triggers", "dagweave_list_workflow_triggers", map[string]any{"workflowId": wfID}, false},
	})
	// Every read adds a row, so the action list grows between calls and is checked on its own.
	if w := f.get("/api/v1/audit/actions", tok.Token); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), auditActionAPITokenCreate) {
		t.Fatalf("audit actions = %d %s", w.Code, w.Body.String())
	}
}

func TestV1DecompileAndExpressions(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)
	body, _ := json.Marshal(map[string]string{"workflow": manifest("one")})
	if w := f.post("/api/v1/decompile", tok.Token, "", string(body)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"nodes"`) {
		t.Fatalf("decompile = %d %s", w.Code, w.Body.String())
	}
	_, resp := f.callTool(t, tok.Token, "dagweave_check_expression", map[string]any{
		"kind": "when", "text": "{{workflow.parameters.env}} == prod", "scope": map[string]any{"params": []any{"env"}}})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, `"ok":true`) {
		t.Fatalf("check = %s (isError %v)", text, isErr)
	}
	if w := f.post("/api/v1/expressions/check", tok.Token, "", `{"kind":"when","text":"x","other":1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("check with an undeclared field = %d, want 400", w.Code)
	}
}

func TestV1DuplicateUnpinAndDeploySchedule(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	if w := f.post("/api/v1/workflows/"+wfID+"/duplicate", f.mint(t, sess, scopeWorkflowsRead).Token, "d-0", ""); w.Code != http.StatusForbidden {
		t.Fatalf("duplicate with workflows:read = %d, want 403", w.Code)
	}
	tok := f.mint(t, sess, scopeWorkflowsWrite, scopeRunsWrite)
	w := f.post("/api/v1/workflows/"+wfID+"/duplicate", tok.Token, "d-1", "")
	if w.Code != http.StatusOK {
		t.Fatalf("duplicate = %d %s", w.Code, w.Body.String())
	}
	if replay := f.post("/api/v1/workflows/"+wfID+"/duplicate", tok.Token, "d-1", ""); replay.Body.String() != w.Body.String() {
		t.Fatalf("retried duplicate answered %s", replay.Body.String())
	}
	if n := len(mustList(t, f.store, uid)); n != 2 {
		t.Fatalf("workflows = %d, want the original and one copy", n)
	}
	_, resp := f.callTool(t, tok.Token, "dagweave_unpin_workflow_versions", map[string]any{"workflowId": wfID, mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, `"upgraded"`) {
		t.Fatalf("unpin = %s (isError %v)", text, isErr)
	}

	// The deploy answers what the UI's own button answers for the same request.
	target := `{"connectorId":"` + connID + `","namespace":"argo"}`
	api := f.post("/api/v1/workflows/"+wfID+"/deploy-schedule", tok.Token, "s-1", target)
	ui := f.sessionWrite(http.MethodPost, "/api/workflows/"+wfID+"/deploy-schedule", sess, target)
	if api.Code != ui.Code || api.Body.String() != ui.Body.String() {
		t.Fatalf("deploy = %d %s, the UI's = %d %s", api.Code, api.Body.String(), ui.Code, ui.Body.String())
	}
	if w := f.post("/api/v1/workflows/"+wfID+"/deploy-schedule", tok.Token, "s-2", `{"connectorId":"x","namespace":"argo","params":{}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("deploy with an undeclared field = %d, want 400", w.Code)
	}
}
