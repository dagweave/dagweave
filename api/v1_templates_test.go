package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestV1PublishAndReadTemplates(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.Templates = f.store
	uid, sess := f.user(t, "owner@test")
	wfID, _ := f.runnable(t, uid)
	publish := `{"name":"hello-base","workflowId":"` + wfID + `"}`

	if w := f.post("/api/v1/templates/publish", f.mint(t, sess, scopeTemplatesRead).Token, "p-0", publish); w.Code != http.StatusForbidden {
		t.Fatalf("publish with templates:read = %d, want 403", w.Code)
	}
	tok := f.mint(t, sess, scopeTemplatesRead, scopeTemplatesWrite)
	w := f.post("/api/v1/templates/publish", tok.Token, "p-1", publish)
	if w.Code != http.StatusOK {
		t.Fatalf("publish = %d %s", w.Code, w.Body.String())
	}
	var minted struct{ Name string }
	_ = json.Unmarshal(w.Body.Bytes(), &minted)
	if w := f.post("/api/v1/templates/publish", tok.Token, "p-2", `{"name":"x","workflowId":"nope"}`); w.Code != http.StatusNotFound {
		t.Fatalf("publish of a workflow that isn't there = %d, want 404", w.Code)
	}

	assertReadsMatchTheUI(t, f, tok.Token, sess, []v1ReadCase{
		{"/api/v1/templates", "/api/templates", "dagweave_list_templates", nil, false},
		{"/api/v1/templates/" + minted.Name, "/api/templates/" + minted.Name, "dagweave_get_template", map[string]any{"name": minted.Name}, false},
	})

	if w := f.send(http.MethodPut, "/api/v1/templates/"+minted.Name+"/published", tok.Token, "p-3", `{"published":false}`); w.Code != http.StatusOK {
		t.Fatalf("unpublish = %d %s", w.Code, w.Body.String())
	}

	_, resp := f.callTool(t, tok.Token, "dagweave_decompose_workflow", map[string]any{"workflowId": wfID, mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, `"yaml"`) {
		t.Fatalf("decompose = %s (isError %v)", text, isErr)
	}

	// An install answers what the Library's Install answers.
	body := `{"name":"no-such-listing"}`
	api := f.post("/api/v1/marketplace/install", tok.Token, "p-4", body)
	ui := f.sessionWrite(http.MethodPost, "/api/marketplace/install", sess, body)
	if api.Code != ui.Code || api.Body.String() != ui.Body.String() {
		t.Fatalf("install = %d %s, the UI's = %d %s", api.Code, api.Body.String(), ui.Code, ui.Body.String())
	}
}
