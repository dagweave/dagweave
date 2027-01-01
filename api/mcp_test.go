package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/registry"
)

// rpc posts one JSON-RPC request without the browser CSRF header.
func (f *v1Fixture) rpc(t *testing.T, token, method string, params any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, mcpPath, bytes.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// decode reads a JSON-RPC envelope out of a recorded reply.
func decodeRPC(t *testing.T, w *httptest.ResponseRecorder) jsonRPCResponse {
	t.Helper()
	var resp jsonRPCResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	return resp
}

// callTool runs one tool and returns the HTTP reply beside the JSON-RPC envelope.
func (f *v1Fixture) callTool(t *testing.T, token, tool string, args map[string]any) (*httptest.ResponseRecorder, jsonRPCResponse) {
	t.Helper()
	w := f.rpc(t, token, "tools/call", map[string]any{"name": tool, "arguments": args})
	return w, decodeRPC(t, w)
}

// toolText pulls the single text block and the error flag out of a tool result.
func toolText(t *testing.T, resp jsonRPCResponse) (string, bool) {
	t.Helper()
	res, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("result %v is not an object (error: %+v)", resp.Result, resp.Error)
	}
	isErr, _ := res["isError"].(bool)
	content, ok := res["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("content = %v, want exactly one block", res["content"])
	}
	block, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("content block %v is not an object", content[0])
	}
	text, ok := block["text"].(string)
	if !ok {
		t.Fatalf("content block %v carries no text", block)
	}
	return text, isErr
}

// toolNames lists what tools/list advertised to this token.
func (f *v1Fixture) toolNames(t *testing.T, token string) []string {
	t.Helper()
	resp := decodeRPC(t, f.rpc(t, token, "tools/list", nil))
	res, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("tools/list result %v is not an object (error: %+v)", resp.Result, resp.Error)
	}
	list, ok := res["tools"].([]any)
	if !ok {
		t.Fatalf("tools = %v, want an array", res["tools"])
	}
	names := make([]string, 0, len(list))
	for _, tool := range list {
		m, ok := tool.(map[string]any)
		if !ok {
			t.Fatalf("tool %v is not an object", tool)
		}
		names = append(names, m["name"].(string))
	}
	return names
}

// allScopes is the whole vocabulary, read from the source, so a token minted here
// always carries everything a token can.
func allScopes() []string {
	return append([]string(nil), apiScopeList...)
}

func TestMCPHandshakeAndToolList(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, allScopes()...)

	resp := decodeRPC(t, f.rpc(t, tok.Token, "initialize", map[string]any{"protocolVersion": mcpVersion}))
	res, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("initialize result %v is not an object", resp.Result)
	}
	if res["protocolVersion"] != mcpVersion {
		t.Fatalf("protocolVersion = %v, want %q", res["protocolVersion"], mcpVersion)
	}
	if _, ok := res["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("capabilities %v did not advertise tools", res["capabilities"])
	}

	got := f.toolNames(t, tok.Token)
	want := []string{"dagweave_list_runs", "dagweave_get_run", "dagweave_get_node_logs", "dagweave_list_workflows",
		"dagweave_get_workflow", "dagweave_list_audit_events", "dagweave_list_node_types", "dagweave_validate_workflow",
		"dagweave_create_workflow", "dagweave_update_workflow", "dagweave_set_workflow_labels",
		"dagweave_delete_workflow", "dagweave_run_workflow", "dagweave_rerun_run", "dagweave_stop_run",
		"dagweave_terminate_run", "dagweave_suspend_run", "dagweave_retry_run", "dagweave_resume_run",
		"dagweave_cancel_run", "dagweave_list_workflow_runs", "dagweave_list_run_targets", "dagweave_list_connectors",
		"dagweave_list_triggers", "dagweave_create_trigger", "dagweave_update_trigger", "dagweave_delete_trigger",
		"dagweave_run_trigger", "dagweave_get_git_status", "dagweave_list_git_repos", "dagweave_link_git",
		"dagweave_get_workflow_git_link", "dagweave_link_workflow_to_git", "dagweave_unlink_workflow_from_git",
		"dagweave_sync_workflow_from_git", "dagweave_push_to_git", "dagweave_import_manifests",
		"dagweave_import_from_github", "dagweave_list_cluster_definitions", "dagweave_import_from_cluster",
		"dagweave_decompile_workflow", "dagweave_get_ir_schema", "dagweave_list_blueprints", "dagweave_list_catalog",
		"dagweave_check_expression", "dagweave_evaluate_expression", "dagweave_get_expression_vocabulary",
		"dagweave_preview_schedule", "dagweave_duplicate_workflow", "dagweave_unpin_workflow_versions", "dagweave_set_step_resources",
		"dagweave_deploy_schedule", "dagweave_list_workflow_triggers", "dagweave_list_adopted_runs",
		"dagweave_get_run_diff", "dagweave_get_workflow_metrics", "dagweave_get_metrics", "dagweave_get_workflows_health", "dagweave_get_analysis",
		"dagweave_list_run_artifacts", "dagweave_share_run", "dagweave_unshare_run", "dagweave_list_templates",
		"dagweave_get_template", "dagweave_list_marketplace", "dagweave_get_marketplace_listing", "dagweave_publish_template", "dagweave_set_template_published",
		"dagweave_install_from_marketplace", "dagweave_decompose_workflow", "dagweave_list_machines",
		"dagweave_get_connector_logs", "dagweave_get_connector_health", "dagweave_delete_connector", "dagweave_delete_machine",
		"dagweave_get_log_usage", "dagweave_list_teams", "dagweave_rename_team", "dagweave_list_members",
		"dagweave_add_member", "dagweave_set_member_role", "dagweave_get_member_removal", "dagweave_remove_member",
		"dagweave_list_waiting_permissions", "dagweave_hand_over_waiting_permission", "dagweave_get_notifications",
		"dagweave_set_notifications", "dagweave_list_invites", "dagweave_invite_member", "dagweave_revoke_invite",
		"dagweave_list_groups", "dagweave_create_group", "dagweave_rename_group", "dagweave_delete_group",
		"dagweave_list_group_members", "dagweave_add_group_member", "dagweave_remove_group_member",
		"dagweave_remove_group_invite", "dagweave_list_audit_actions"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("tools = %v, want %v", got, want)
	}
}

// The tools are exactly the routes, so neither list can grow alone.
func TestMCPToolsCoverTheWholeV1SurfaceAndNothingElse(t *testing.T) {
	// Every seam set, so every route is mounted.
	srv := productionConfigServer(t)
	routes := map[string]bool{}
	for _, rt := range srv.v1Routes() {
		routes[rt.method+" "+rt.pattern] = true
	}
	for _, tool := range mcpToolset {
		key := tool.httpMethod() + " " + tool.route
		if !routes[key] {
			t.Errorf("tool %s names %s, which is not a v1 route", tool.name, key)
		}
		delete(routes, key)
	}
	for pattern := range routes {
		t.Errorf("route %s is served over HTTP but has no MCP tool", pattern)
	}
}

// The tool result is the endpoint's body, byte for byte, for the same token.
func TestMCPToolResultMatchesTheHTTPEndpoint(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.seedRun(t, uid, "Failed")
	f.seedRun(t, uid, "Succeeded")
	if _, err := f.store.Create(json.RawMessage(`{"name":"nightly etl"}`), "nightly etl", "", uid); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	tok := f.mint(t, sess, allScopes()...)
	// A real id off the registry, so the parity case does not pin a name another package owns.
	someNodeType := registry.NodeTypes()[0].TypeID

	cases := []struct {
		tool string
		args map[string]any
		path string
	}{
		{"dagweave_list_runs", nil, "/api/v1/runs"},
		{"dagweave_list_node_types", nil, "/api/v1/node-types"},
		{"dagweave_list_node_types", map[string]any{"typeId": someNodeType}, "/api/v1/node-types?typeId=" + someNodeType},
		{"dagweave_list_runs", map[string]any{"limit": 1, "includeTest": true}, "/api/v1/runs?includeTest=true&limit=1"},
		{"dagweave_get_run", map[string]any{"runId": runID}, "/api/v1/runs/" + runID},
		{"dagweave_list_workflows", nil, "/api/v1/workflows"},
		{"dagweave_list_workflows", map[string]any{"q": "nightly"}, "/api/v1/workflows?q=nightly"},
		{"dagweave_list_workflows", map[string]any{"q": "nothing matches this"}, "/api/v1/workflows?q=nothing+matches+this"},
		// Reads hidden, because each call adds a read row and the GET after it would see one more.
		{"dagweave_list_audit_events", map[string]any{"reads": "hide"}, "/api/v1/audit?reads=hide"},
		{"dagweave_list_audit_events", map[string]any{"action": auditActionAPITokenCreate}, "/api/v1/audit?action=" + auditActionAPITokenCreate},
		{"dagweave_list_audit_events", map[string]any{"objectType": "api_token", "objectId": tok.ID}, "/api/v1/audit?objectId=" + tok.ID + "&objectType=api_token"},
	}
	for _, c := range cases {
		_, resp := f.callTool(t, tok.Token, c.tool, c.args)
		text, isErr := toolText(t, resp)
		if isErr {
			t.Fatalf("%s %v reported a tool error: %s", c.tool, c.args, text)
		}
		w := f.get(c.path, tok.Token)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, body %s", c.path, w.Code, w.Body.String())
		}
		if want := strings.TrimSpace(w.Body.String()); text != want {
			t.Errorf("%s %v returned\n%s\nbut GET %s returned\n%s", c.tool, c.args, text, c.path, want)
		}
		if text == "" || text == "[]" && c.args["q"] == nil {
			t.Errorf("%s %v returned %q, so the comparison proved nothing", c.tool, c.args, text)
		}
	}
}

// A scope the token lacks hides the tool and refuses the call, exactly as the route does.
func TestMCPTokenWithoutAuditScopeCannotReadTheAuditLog(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsRead)

	for _, name := range f.toolNames(t, tok.Token) {
		if name == "dagweave_list_audit_events" {
			t.Fatal("the audit tool was advertised to a token without audit:read")
		}
	}

	w, resp := f.callTool(t, tok.Token, "dagweave_list_audit_events", nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("audit tool without the scope = %d, want 403", w.Code)
	}
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "scope") {
		t.Fatalf("error %+v did not name the missing scope", resp.Error)
	}
	if api := f.get("/api/v1/audit", tok.Token); api.Code != w.Code {
		t.Fatalf("HTTP refused with %d but MCP refused with %d", api.Code, w.Code)
	}
	// The scope it does hold still works, so the refusal was the scope and not the transport.
	if _, resp := f.callTool(t, tok.Token, "dagweave_list_runs", nil); resp.Error != nil {
		t.Fatalf("in-scope tool failed: %+v", resp.Error)
	}
}

// A token reads its own team and no other, through MCP just as through the route.
func TestMCPTokenCannotCrossATeamBoundary(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	mine, sess := f.user(t, "mine@test")
	theirs, _ := f.user(t, "theirs@test")

	myRun := f.seedRun(t, mine, "Succeeded")
	theirRun := f.seedRun(t, theirs, "Succeeded")
	f.seedRun(t, theirs, "Failed")
	tok := f.mint(t, sess, scopeRunsRead)

	_, resp := f.callTool(t, tok.Token, "dagweave_list_runs", nil)
	text, isErr := toolText(t, resp)
	if isErr {
		t.Fatalf("list runs failed: %s", text)
	}
	var runs []runSummary
	if err := json.Unmarshal([]byte(text), &runs); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	if len(runs) != 1 || runs[0].ID != myRun {
		t.Fatalf("runs = %+v, want only the caller's run %s", runs, myRun)
	}

	// Naming the other team's run id directly is refused the same way the route refuses it.
	_, resp = f.callTool(t, tok.Token, "dagweave_get_run", map[string]any{"runId": theirRun})
	text, isErr = toolText(t, resp)
	if !isErr {
		t.Fatalf("reading a foreign run succeeded and returned %s", text)
	}
	if strings.Contains(text, theirRun) && !strings.Contains(strings.ToLower(text), "not found") {
		t.Fatalf("the refusal leaked the foreign run: %s", text)
	}
}

// A token pinned to a team its holder has left is refused before any tool runs.
func TestMCPTokenPinnedToAForeignTeamIsRefused(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	uid, _ := f.user(t, "outsider@test")
	other, _ := f.user(t, "insider@test")
	f.seedRun(t, other, "Succeeded")

	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	if _, err := f.auth.CreateAPIToken(context.Background(), auth.APIToken{
		UserID: uid, TeamID: other, TokenHash: hash, Scopes: allScopes(),
	}); err != nil {
		t.Fatalf("create token: %v", err)
	}
	w, _ := f.callTool(t, plaintext, "dagweave_list_runs", nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("foreign-team token = %d, want 403", w.Code)
	}
	if api := f.get("/api/v1/runs", plaintext); api.Code != w.Code {
		t.Fatalf("HTTP refused with %d but MCP refused with %d", api.Code, w.Code)
	}
}

func TestMCPRevokedTokenIsRefused(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	f.seedRun(t, uid, "Succeeded")
	tok := f.mint(t, sess, allScopes()...)

	if _, resp := f.callTool(t, tok.Token, "dagweave_list_runs", nil); resp.Error != nil {
		t.Fatalf("pre-revocation call failed: %+v", resp.Error)
	}

	r := httptest.NewRequest(http.MethodDelete, "/api/tokens/"+tok.ID, nil)
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d, want 204", w.Code)
	}

	// Every method dies with the token, not just the ones that read data.
	for _, method := range []string{"initialize", "tools/list", "tools/call"} {
		got := f.rpc(t, tok.Token, method, map[string]any{"name": "dagweave_list_runs"})
		if got.Code != http.StatusUnauthorized {
			t.Errorf("%s after revocation = %d, want 401", method, got.Code)
		}
		if strings.Contains(got.Body.String(), "dagweave_list_runs") {
			t.Errorf("%s leaked the tool surface to a revoked token: %s", method, got.Body.String())
		}
	}
}

func TestMCPUnknownAndMissingTokensAreRefused(t *testing.T) {
	f := newV1Fixture(t)
	f.user(t, "owner@test")
	for _, token := range []string{"", "dwk_not-a-real-token"} {
		w := f.rpc(t, token, "tools/list", nil)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("token %q = %d, want 401", token, w.Code)
		}
		if strings.Contains(w.Body.String(), "dagweave_list_runs") {
			t.Errorf("token %q was shown the tool surface: %s", token, w.Body.String())
		}
	}
}

// The log tool returns the endpoint's body, and forwards only the knobs it declares.
func TestMCPNodeLogsToolMatchesTheHTTPEndpoint(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.seedRunWithNode(t, uid, "n1")
	tok := f.mint(t, sess, scopeRunsLogs)

	cases := []struct {
		args map[string]any
		path string
	}{
		{map[string]any{"runId": runID, "nodeId": "n1"}, nodeLogsPath("/api/v1", runID, "n1")},
		{map[string]any{"runId": runID, "nodeId": "n1", "tail": 50, "since": "30m"}, nodeLogsPath("/api/v1", runID, "n1") + "?since=30m&tail=50"},
	}
	for _, c := range cases {
		_, resp := f.callTool(t, tok.Token, "dagweave_get_node_logs", c.args)
		text, isErr := toolText(t, resp)
		if isErr {
			t.Fatalf("%v reported a tool error: %s", c.args, text)
		}
		w := f.get(c.path, tok.Token)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, body %s", c.path, w.Code, w.Body.String())
		}
		if want := strings.TrimSpace(w.Body.String()); text != want {
			t.Errorf("%v returned\n%s\nbut GET %s returned\n%s", c.args, text, c.path, want)
		}
		if !strings.Contains(text, "s3://logs/n1") {
			t.Errorf("%v returned %q, so the comparison proved nothing", c.args, text)
		}
	}

	// Both path ids are required, and nothing undeclared reaches the endpoint.
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"nodeId": "n1"}, `argument "runId" is required`},
		{map[string]any{"runId": runID}, `argument "nodeId" is required`},
		{map[string]any{"runId": runID, "nodeId": "n1", "format": "raw"}, `unknown argument "format"`},
		{map[string]any{"runId": runID, "nodeId": "n1", "tail": "lots"}, `argument "tail" must be a integer`},
	} {
		_, resp := f.callTool(t, tok.Token, "dagweave_get_node_logs", c.args)
		text, isErr := toolText(t, resp)
		if !isErr || text != c.want {
			t.Errorf("%v returned (%q, isError=%v), want %q", c.args, text, isErr, c.want)
		}
	}
}

// A refusal the HTTP status carries is mirrored as a JSON-RPC error; everything else is tool output.
func TestMCPNodeLogsToolMirrorsTheEndpointRefusals(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.seedRunWithNode(t, uid, "n1")
	args := map[string]any{"runId": runID, "nodeId": "n1"}
	path := nodeLogsPath("/api/v1", runID, "n1")

	// 401: no credential at all.
	if w := f.rpc(t, "", "tools/call", map[string]any{"name": "dagweave_get_node_logs", "arguments": args}); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d, want 401", w.Code)
	}

	// 403: a live token carrying runs:read, which lists runs and reads them and stops there.
	wrongScope := f.mint(t, sess, scopeRunsRead)
	for _, name := range f.toolNames(t, wrongScope.Token) {
		if name == "dagweave_get_node_logs" {
			t.Fatal("the log tool was advertised to a runs:read token; a model would call it and be refused")
		}
	}
	w, resp := f.callTool(t, wrongScope.Token, "dagweave_get_node_logs", args)
	assertMirrored(t, f, w, resp, path, wrongScope.Token, http.StatusForbidden)

	// No refusal to mirror: a team reads its own logs, narrowed by retention, not blocked.
	tok := f.mint(t, sess, scopeRunsLogs)
	_, resp = f.callTool(t, tok.Token, "dagweave_get_node_logs", args)
	if _, isErr := toolText(t, resp); isErr {
		t.Fatal("the team was refused its own node logs; retention narrows the window, it does not deny the read")
	}
	found := false
	for _, name := range f.toolNames(t, tok.Token) {
		if name == "dagweave_get_node_logs" {
			found = true
		}
	}
	if !found {
		t.Fatal("the log tool vanished from tools/list")
	}

	// Anything else is a tool result the model reads, not a transport error: a 404 here.
	_, resp = f.callTool(t, tok.Token, "dagweave_get_node_logs", map[string]any{"runId": "no-such-run", "nodeId": "n1"})
	text, isErr := toolText(t, resp)
	if !isErr {
		t.Fatalf("an unknown run returned a success result: %s", text)
	}
	if !strings.Contains(strings.ToLower(text), "not found") {
		t.Fatalf("the 404 text was %q, want it to say not found", text)
	}

	// 429: the budget the delegated read spends is the caller's own.
	for i := 0; i < apiRateLimitDefault.user; i++ {
		f.callTool(t, tok.Token, "dagweave_get_node_logs", args)
	}
	w, resp = f.callTool(t, tok.Token, "dagweave_get_node_logs", args)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over the cap = %d, want 429", w.Code)
	}
	if resp.Error == nil || resp.Error.Code != mcpDenied {
		t.Fatalf("over the cap returned %+v, want a denied error", resp.Error)
	}
}

// assertMirrored proves one refusal reached MCP as the endpoint's own status and message.
func assertMirrored(t *testing.T, f *v1Fixture, w *httptest.ResponseRecorder, resp jsonRPCResponse, path, token string, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("MCP refused with %d, want %d", w.Code, want)
	}
	api := f.get(path, token)
	if api.Code != w.Code {
		t.Fatalf("HTTP refused with %d but MCP refused with %d; the gates have drifted", api.Code, w.Code)
	}
	if resp.Error == nil || resp.Error.Code != mcpDenied || resp.Error.Message != mcpErrorText(api.Body.Bytes()) {
		t.Fatalf("MCP said %+v, HTTP said %s", resp.Error, api.Body.String())
	}
	if resp.Result != nil {
		t.Fatalf("a mirrored refusal also carried a tool result: %v", resp.Result)
	}
}

// Arguments are an allowlist, so a model cannot reach a query parameter no tool declares.
func TestMCPRefusesUndeclaredArguments(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	f.seedRun(t, uid, "Succeeded")
	tok := f.mint(t, sess, allScopes()...)

	cases := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"dagweave_list_audit_events", map[string]any{"format": "csv"}, `unknown argument "format"`},
		{"dagweave_list_runs", map[string]any{"ownerId": "someone-else"}, `unknown argument "ownerId"`},
		{"dagweave_list_runs", map[string]any{"limit": "ten"}, `argument "limit" must be a integer`},
		{"dagweave_get_run", nil, `argument "runId" is required`},
	}
	for _, c := range cases {
		_, resp := f.callTool(t, tok.Token, c.tool, c.args)
		text, isErr := toolText(t, resp)
		if !isErr || text != c.want {
			t.Errorf("%s %v returned (%q, isError=%v), want %q", c.tool, c.args, text, isErr, c.want)
		}
	}

	_, resp := f.callTool(t, tok.Token, "dagweave_start_run", nil)
	if resp.Error == nil || resp.Error.Code != mcpInvalidParams {
		t.Fatalf("an invented tool returned %+v, want an invalid-params error", resp.Error)
	}
}

// A tool call spends the same budget as the endpoint it delegates to, and no more.
func TestMCPToolCallChargesTheAPIBudgetOnce(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "free@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	w, _ := f.callTool(t, tok.Token, "dagweave_list_workflows", nil)
	first := w.Header().Get("X-RateLimit-Remaining")
	w, _ = f.callTool(t, tok.Token, "dagweave_list_workflows", nil)
	second := w.Header().Get("X-RateLimit-Remaining")
	if first == "" || second == "" {
		t.Fatalf("the budget was not reported: %q then %q", first, second)
	}
	if want := atoiOr(first, -1) - 1; atoiOr(second, -1) != want {
		t.Fatalf("remaining went %s -> %s, want a single unit spent", first, second)
	}
	// The handshake is authenticated but free, so a client connecting costs no reads.
	f.rpc(t, tok.Token, "tools/list", nil)
	w, _ = f.callTool(t, tok.Token, "dagweave_list_workflows", nil)
	if got, want := atoiOr(w.Header().Get("X-RateLimit-Remaining"), -1), atoiOr(second, -1)-1; got != want {
		t.Fatalf("remaining = %d after a tools/list, want %d", got, want)
	}
}

// A route this server does not mount has no tool, so MCP cannot invent the endpoint.
func TestMCPHidesToolsForUnmountedRoutes(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.Audit = nil
	f.srv.Runs = nil
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, allScopes()...)

	got := " " + strings.Join(f.toolNames(t, tok.Token), " ") + " "
	for _, gone := range []string{"dagweave_list_runs", "dagweave_run_workflow", "dagweave_list_audit_events"} {
		if strings.Contains(got, " "+gone+" ") {
			t.Fatalf("tools =%s, and %s needs a store this server lacks", got, gone)
		}
	}
	if !strings.Contains(got, " dagweave_list_workflows ") {
		t.Fatalf("tools =%s, want the ones that need no run store", got)
	}
	_, resp := f.callTool(t, tok.Token, "dagweave_list_audit_events", nil)
	if resp.Error == nil || resp.Error.Code != mcpInvalidParams {
		t.Fatalf("the unmounted audit tool returned %+v, want an invalid-params error", resp.Error)
	}
}

// A notification has no id, so it is acknowledged and never answered with a body.
func TestMCPNotificationIsAcknowledgedWithoutABody(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsRead)

	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	r := httptest.NewRequest(http.MethodPost, mcpPath, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+tok.Token)
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusAccepted {
		t.Fatalf("notification = %d, want 202", w.Code)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("notification answered with %s, want no body", w.Body.String())
	}
}

func TestMCPTerminateAndResumePassSteps(t *testing.T) {
	for _, verb := range []string{"terminate", "resume"} {
		f := newV1Fixture(t)
		uid, sess := f.user(t, "owner@test")
		runID, seen := f.waitingRun(t, uid)
		tok := f.mint(t, sess, scopeRunsWrite)
		call := func(key, steps string) string {
			t.Helper()
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
				"name": "dagweave_" + verb + "_run", "arguments": map[string]any{"runId": runID, "steps": steps, "idempotencyKey": key},
			}})
			w := f.post("/api/v1/mcp", tok.Token, "", string(body))
			if w.Code != http.StatusOK {
				t.Fatalf("%s = %d, body %s", verb, w.Code, w.Body.String())
			}
			return w.Body.String()
		}
		if got := call("a", "approve-dev"); !strings.Contains(got, `"isError":true`) || !strings.Contains(got, "have changed") || len(*seen) != 0 {
			t.Fatalf("%s at a step the run is not at: %d commands, %s", verb, len(*seen), got)
		}
		if got := call("b", "approve-prod"); strings.Contains(got, `"isError":true`) || len(*seen) != 1 {
			t.Fatalf("%s at the waiting step: %d commands, %s", verb, len(*seen), got)
		}
	}
}
