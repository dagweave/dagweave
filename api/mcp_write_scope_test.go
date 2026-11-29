package api

import (
	"net/http"
	"strings"
	"testing"
)

// A scope refusal tested through MCP needs a tool that takes arguments. A tool
// with none reaches the gate whatever happens; a WRITE tool does not, and the
// order in mcpCallTool is why:
//
//	mcpToolByName    unknown tool
//	v1RouteFor       a tool whose route is not mounted is as absent as the route
//	tool.resolve     argument validation
//	s.delegate       the scope check, via the same s.guarded(rt) the HTTP route uses
//
// So a malformed write call comes back isError with `argument "workflow" must be
// a string` and reads like a refusal it never earned. The arguments here are
// therefore complete: if a later edit makes them wrong, the assertion on the word
// "scope" fails instead of passing on an argument error.
func TestMCPWriteToolWithoutItsScopeIsRefusedAfterItsArgumentsAreAccepted(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	// Reads everything, writes nothing.
	tok := f.mint(t, sess, scopeWorkflowsRead, scopeRunsRead)

	for _, name := range f.toolNames(t, tok.Token) {
		if name == "dagweave_create_workflow" {
			t.Fatal("the create tool was advertised to a token without workflows:write")
		}
	}

	w, resp := f.callTool(t, tok.Token, "dagweave_create_workflow", map[string]any{
		"workflow":       `{"name":"scope probe","nodes":[],"edges":[]}`,
		"idempotencyKey": "scope-probe-1",
	})
	if resp.Error == nil {
		text, isErr := toolText(t, resp)
		t.Fatalf("a token without workflows:write created one through MCP: err=%v text=%q", isErr, text)
	}
	// The refusal has to be the scope. An argument complaint here means the call
	// never reached the gate and this test proved nothing about it.
	if !strings.Contains(resp.Error.Message, "scope") {
		t.Fatalf("refused with %q, which is not the scope gate: the call stopped at argument validation", resp.Error.Message)
	}
	// And it says which scope, as the token screen labels it, and where to add it.
	for _, want := range []string{scopeWorkflowsWrite, "Save workflows", "API tokens, Edit scopes"} {
		if !strings.Contains(resp.Error.Message, want) {
			t.Fatalf("the refusal %q doesn't say %q", resp.Error.Message, want)
		}
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("write tool without the scope = %d, want 403", w.Code)
	}

	// The same two controls the audit-scope test carries, for the same reason.
	if api := f.get("/api/v1/workflows", tok.Token); api.Code != http.StatusOK {
		t.Fatalf("the scopes it does hold stopped working over HTTP: %d", api.Code)
	}
	if _, ok := f.callTool(t, tok.Token, "dagweave_list_workflows", nil); ok.Error != nil {
		t.Fatalf("in-scope tool failed, so the refusal above was the transport and not the scope: %+v", ok.Error)
	}
}
