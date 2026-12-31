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

// sessionWrite is the browser's own write, for comparing with the token's.
func (f *v1Fixture) sessionWrite(method, path, session, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// send is a bearer write with any method.
func (f *v1Fixture) send(method, path, token, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	if key != "" {
		r.Header.Set(idempotencyHeader, key)
	}
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

func (f *v1Fixture) queuedRun(t *testing.T, owner string) string {
	t.Helper()
	wfID, connID := f.runnable(t, owner)
	id, err := f.store.CreateRun(store.Run{OwnerID: owner, WorkflowID: wfID, ConnectorID: connID, Phase: store.PhaseQueued})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	return id
}

func TestV1CancelRunCancelsAQueuedRun(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.queuedRun(t, uid)

	reader := f.mint(t, sess, scopeRunsRead)
	if w := f.post("/api/v1/runs/"+runID+"/cancel", reader.Token, "c-1", ""); w.Code != http.StatusForbidden {
		t.Fatalf("cancel with runs:read = %d, want 403", w.Code)
	}
	tok := f.mint(t, sess, scopeRunsWrite)
	if w := f.post("/api/v1/runs/"+runID+"/cancel", tok.Token, "", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("cancel without a key = %d, want 400", w.Code)
	}
	if w := f.post("/api/v1/runs/"+runID+"/cancel", tok.Token, "c-2", `{"force":true}`); w.Code != http.StatusBadRequest {
		t.Fatalf("cancel with a body field = %d, want 400", w.Code)
	}
	if w := f.post("/api/v1/runs/"+runID+"/cancel", tok.Token, "c-3", ""); w.Code != http.StatusNoContent {
		t.Fatalf("cancel = %d, body %s", w.Code, w.Body.String())
	}
	if w := f.post("/api/v1/runs/"+runID+"/cancel", tok.Token, "c-3", ""); w.Header().Get(idempotencyReplayed) != "true" {
		t.Fatalf("retried cancel = %d, not a replay", w.Code)
	}
	if n := len(f.runsFor(t, uid)); n != 0 {
		t.Fatalf("runs after cancel = %d, want 0", n)
	}
	if events := f.succeededFor(t, uid, auditActionRunCancel); len(events) != 1 || events[0].ActorTokenID != tok.ID {
		t.Fatalf("run.cancel events = %+v, want one naming the token", events)
	}

	// A run that reached its cluster is stopped, not cancelled.
	running := f.runningFor(t, uid)
	if w := f.post("/api/v1/runs/"+running+"/cancel", tok.Token, "c-4", ""); w.Code != http.StatusConflict {
		t.Fatalf("cancel of a running run = %d, want 409", w.Code)
	}
}

func TestMCPCancelRun(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.queuedRun(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)
	_, resp := f.callTool(t, tok.Token, "dagweave_cancel_run", map[string]any{"runId": runID, mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("cancel tool failed: %s", text)
	}
	if n := len(f.runsFor(t, uid)); n != 0 {
		t.Fatalf("runs after cancel = %d, want 0", n)
	}
}

// Each read answers what the UI's own route answers for the same person.
func TestV1ParityReadsMatchTheUI(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	if _, err := f.store.CreateRun(store.Run{OwnerID: uid, WorkflowID: wfID, ConnectorID: connID, Phase: "Failed"}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := f.store.CreateTrigger(store.Trigger{OwnerID: uid, WorkflowID: wfID, ConnectorID: connID, Namespace: "argo", Type: store.TriggerTypeManual}); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	tok := f.mint(t, sess, allScopes()...)

	cases := []struct {
		v1, ui, tool string
		args         map[string]any
		scope        string
	}{
		{"/api/v1/workflows/" + wfID + "/runs?phase=failed", "/api/workflows/" + wfID + "/runs?phase=failed",
			"dagweave_list_workflow_runs", map[string]any{"workflowId": wfID, "phase": "failed"}, scopeRunsRead},
		{"/api/v1/workflows/" + wfID + "/clusters", "/api/workflows/" + wfID + "/clusters",
			"dagweave_list_run_targets", map[string]any{"workflowId": wfID}, scopeRunsWrite},
		{"/api/v1/connectors", "/api/connectors", "dagweave_list_connectors", nil, scopeClustersRead},
		{"/api/v1/triggers", "/api/triggers", "dagweave_list_triggers", nil, scopeTriggersRead},
	}
	for _, c := range cases {
		api := f.get(c.v1, tok.Token)
		ui := f.session(c.ui, sess)
		if api.Code != http.StatusOK || api.Body.String() != ui.Body.String() {
			t.Errorf("GET %s = %d %s, but the UI's %s answered %s", c.v1, api.Code, api.Body.String(), c.ui, ui.Body.String())
		}
		if strings.TrimSpace(api.Body.String()) == "[]" {
			t.Errorf("GET %s answered an empty list, so the comparison proved nothing", c.v1)
		}
		_, resp := f.callTool(t, tok.Token, c.tool, c.args)
		if text, isErr := toolText(t, resp); isErr || text != strings.TrimSpace(api.Body.String()) {
			t.Errorf("%s returned %q (isError %v), want the endpoint's body", c.tool, text, isErr)
		}

		// Every other scope is refused.
		var others []string
		for _, s := range apiScopeList {
			if s != c.scope {
				others = append(others, s)
			}
		}
		if w := f.get(c.v1, f.mint(t, sess, others...).Token); w.Code != http.StatusForbidden {
			t.Errorf("GET %s without %s = %d, want 403", c.v1, c.scope, w.Code)
		}
	}
}

func TestV1TriggerLifecycle(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeTriggersRead, scopeTriggersWrite)

	create := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","type":"cron","cronSpec":"0 3 * * *","enabled":true}`
	if w := f.post("/api/v1/triggers", tok.Token, "", create); w.Code != http.StatusBadRequest {
		t.Fatalf("create without a key = %d, want 400", w.Code)
	}
	reader := f.mint(t, sess, scopeTriggersRead)
	if w := f.post("/api/v1/triggers", reader.Token, "t-0", create); w.Code != http.StatusForbidden {
		t.Fatalf("create with triggers:read = %d, want 403", w.Code)
	}
	w := f.post("/api/v1/triggers", tok.Token, "t-1", create)
	if w.Code != http.StatusOK {
		t.Fatalf("create = %d, body %s", w.Code, w.Body.String())
	}
	var created triggerView
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if replay := f.post("/api/v1/triggers", tok.Token, "t-1", create); replay.Body.String() != w.Body.String() {
		t.Fatalf("retried create answered %s, want the first reply", replay.Body.String())
	}
	if list, _ := f.store.ListTriggers(uid); len(list) != 1 {
		t.Fatalf("triggers = %d after a retried create, want 1", len(list))
	}

	update := `{"namespace":"argo","enabled":false,"cronSpec":"0 4 * * *"}`
	if w := f.send(http.MethodPut, "/api/v1/triggers/"+created.ID, tok.Token, "t-2", update); w.Code != http.StatusOK {
		t.Fatalf("update = %d, body %s", w.Code, w.Body.String())
	}
	got, _ := f.store.GetTrigger(created.ID, uid)
	if got.Enabled || got.CronSpec != "0 4 * * *" {
		t.Fatalf("trigger after update = %+v", got)
	}
	if w := f.send(http.MethodPut, "/api/v1/triggers/"+created.ID+"?rotateSecret=1", tok.Token, "t-3", update); w.Code != http.StatusBadRequest {
		t.Fatalf("rotating a cron trigger's secret = %d, want 400: it has none", w.Code)
	}

	if w := f.send(http.MethodDelete, "/api/v1/triggers/"+created.ID, tok.Token, "t-4", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d, body %s", w.Code, w.Body.String())
	}
	if list, _ := f.store.ListTriggers(uid); len(list) != 0 {
		t.Fatalf("triggers after delete = %d", len(list))
	}
	for _, action := range []string{auditActionTriggerCreate, auditActionTriggerUpdate, auditActionTriggerDelete} {
		if events := f.succeededFor(t, uid, action); len(events) != 1 || events[0].ActorTokenID != tok.ID {
			t.Errorf("%s events = %+v, want one naming the token", action, events)
		}
	}
}

// The replay guard keeps a copy of the reply, without the credential, for a day.
// A token can rotate, and a retry learns the rotation happened without being handed
// the secret a second time.
func TestV1RotatesAWebhookCredentialOnce(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	id, err := f.store.CreateTrigger(store.Trigger{OwnerID: uid, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeWebhook, Enabled: true, SecretHash: store.HashToken("old")})
	if err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	path := "/api/v1/triggers/" + id
	body := `{"namespace":"argo","enabled":true,"rotateSecret":true}`
	if w := f.send(http.MethodPut, path, f.mint(t, sess, scopeTriggersRead).Token, "r-0", body); w.Code != http.StatusForbidden {
		t.Fatalf("rotation with triggers:read = %d, want 403", w.Code)
	}
	tok := f.mint(t, sess, scopeTriggersWrite)
	w := f.send(http.MethodPut, path, tok.Token, "r-1", body)
	if w.Code != http.StatusOK {
		t.Fatalf("rotate = %d %s", w.Code, w.Body)
	}
	var got triggerCreateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Secret == "" || got.WebhookURL == "" {
		t.Fatalf("rotate answered %s (err %v), want the new secret and the URL", w.Body, err)
	}
	if stored, _ := f.store.GetTrigger(id, uid); stored.SecretHash != store.HashToken(got.Secret) {
		t.Fatal("the secret handed back is not the one the trigger now checks")
	}
	replay := f.send(http.MethodPut, path, tok.Token, "r-1", body)
	if replay.Code != http.StatusOK || strings.Contains(replay.Body.String(), got.Secret) || !strings.Contains(replay.Body.String(), got.WebhookURL) {
		t.Fatalf("replayed rotation = %d %s, want the trigger without its secret", replay.Code, replay.Body)
	}
	w = f.send(http.MethodPut, path, tok.Token, "r-2", `{"namespace":"argo","enabled":true,"rotateSigningKey":true}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"signingKey"`) {
		t.Fatalf("signing-key rotation = %d %s", w.Code, w.Body)
	}
}

// A webhook's secret would sit in the replay record, so only the UI makes one.
func TestV1RefusesAWebhookTrigger(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeTriggersWrite)
	body := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","type":"webhook"}`
	w := f.post("/api/v1/triggers", tok.Token, "t-1", body)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "in the app") {
		t.Fatalf("webhook create = %d %s, want 400 pointing at the UI", w.Code, w.Body.String())
	}
	if ui := f.sessionWrite(http.MethodPost, "/api/triggers", sess, body); ui.Code != http.StatusOK {
		t.Fatalf("the UI's webhook create = %d, body %s", ui.Code, ui.Body.String())
	}
}

// The UI's role check is the handler's, so a Viewer's token is refused the same way.
func TestV1TriggerWriteKeepsTheRoleCheck(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	f.srv.Authz = checkerFor(uid, authz.RoleViewer)
	tok := f.mint(t, sess, scopeTriggersWrite)
	body := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","type":"manual"}`
	if w := f.post("/api/v1/triggers", tok.Token, "t-1", body); w.Code != http.StatusForbidden {
		t.Fatalf("viewer create = %d, want 403", w.Code)
	}
	if list, _ := f.store.ListTriggers(uid); len(list) != 0 {
		t.Fatalf("a refused create stored %d triggers", len(list))
	}
}

func TestV1FireTriggerStartsARunWithParams(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.paramWorkflow(t, uid)
	trig, err := f.store.CreateTrigger(store.Trigger{OwnerID: uid, WorkflowID: wfID, ConnectorID: connID, Namespace: "argo", Type: store.TriggerTypeManual, Enabled: true})
	if err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	path := "/api/v1/triggers/" + trig + "/fire"

	if w := f.post(path, f.mint(t, sess, scopeTriggersWrite).Token, "f-0", ""); w.Code != http.StatusForbidden {
		t.Fatalf("fire with triggers:write = %d, want 403: it starts a run", w.Code)
	}
	tok := f.mint(t, sess, scopeRunsWrite)
	if w := f.post(path, tok.Token, "f-1", `{"params":{"region":"eu"},"extra":1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("fire with an undeclared field = %d, want 400", w.Code)
	}
	w := f.post(path, tok.Token, "f-2", `{"params":{"region":"eu"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("fire = %d, body %s", w.Code, w.Body.String())
	}
	if replay := f.post(path, tok.Token, "f-2", `{"params":{"region":"eu"}}`); replay.Body.String() != w.Body.String() {
		t.Fatalf("retried fire answered %s, want %s", replay.Body.String(), w.Body.String())
	}
	runs := f.runsFor(t, uid)
	if len(runs) != 1 || runs[0].TriggerID != trig {
		t.Fatalf("runs = %+v, want one from the trigger", runs)
	}
	if p := f.runByID(t, uid, runs[0].ID).Params; !strings.Contains(string(p), `"region":"eu"`) {
		t.Fatalf("run params = %s", p)
	}

	_, resp := f.callTool(t, tok.Token, "dagweave_run_trigger", map[string]any{
		"triggerId": trig, "params": map[string]any{"region": "us"}, mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("run_trigger tool failed: %s", text)
	}
	if n := len(f.runsFor(t, uid)); n != 2 {
		t.Fatalf("runs after the tool = %d, want 2", n)
	}
}

func TestMCPTriggerTools(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeTriggersRead, scopeTriggersWrite)

	_, resp := f.callTool(t, tok.Token, "dagweave_create_trigger", map[string]any{
		"workflowId": wfID, "connectorId": connID, "namespace": "argo", "type": "cron",
		"cronSpec": "0 3 * * *", "enabled": true, mcpIdempotencyArg: "m-1"})
	text, isErr := toolText(t, resp)
	if isErr {
		t.Fatalf("create_trigger failed: %s", text)
	}
	var created triggerView
	_ = json.Unmarshal([]byte(text), &created)

	// enabled is required, so leaving it out cannot switch the trigger off by accident.
	_, resp = f.callTool(t, tok.Token, "dagweave_update_trigger", map[string]any{
		"triggerId": created.ID, "namespace": "argo", "cronSpec": "0 4 * * *", mcpIdempotencyArg: "m-2"})
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, "enabled") {
		t.Fatalf("update without enabled answered %q", text)
	}
	_, resp = f.callTool(t, tok.Token, "dagweave_update_trigger", map[string]any{
		"triggerId": created.ID, "namespace": "argo", "cronSpec": "0 4 * * *", "enabled": true, mcpIdempotencyArg: "m-3"})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("update_trigger failed: %s", text)
	}
	_, resp = f.callTool(t, tok.Token, "dagweave_delete_trigger", map[string]any{"triggerId": created.ID, mcpIdempotencyArg: "m-4"})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("delete_trigger failed: %s", text)
	}
	if list, _ := f.store.ListTriggers(uid); len(list) != 0 {
		t.Fatalf("triggers after delete = %d", len(list))
	}
}
