package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

func TestV1ImportPastedManifests(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	body, _ := json.Marshal(map[string]string{"yaml": manifest("one") + "---\n" + manifest("two")})

	if w := f.post("/api/v1/import/bulk", f.mint(t, sess, scopeWorkflowsRead).Token, "i-0", string(body)); w.Code != http.StatusForbidden {
		t.Fatalf("import with workflows:read = %d, want 403", w.Code)
	}
	tok := f.mint(t, sess, scopeWorkflowsWrite)
	w := f.post("/api/v1/import/bulk", tok.Token, "i-1", string(body))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"imported":2`) {
		t.Fatalf("import = %d %s", w.Code, w.Body.String())
	}
	if replay := f.post("/api/v1/import/bulk", tok.Token, "i-1", string(body)); replay.Body.String() != w.Body.String() {
		t.Fatalf("retried import answered %s", replay.Body.String())
	}
	if n := len(mustList(t, f.store, uid)); n != 2 {
		t.Fatalf("workflows after a retried import = %d, want 2", n)
	}

	_, resp := f.callTool(t, tok.Token, "dagweave_import_manifests", map[string]any{"yaml": manifest("three"), mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, `"imported":1`) {
		t.Fatalf("import tool = %s (isError %v)", text, isErr)
	}
}

func TestV1ImportFromGitHub(t *testing.T) {
	f, uid, sess, repo, _ := gitFixture(t)
	f.srv.githubImport = repo
	tok := f.mint(t, sess, scopeWorkflowsWrite)
	w := f.post("/api/v1/git/import", tok.Token, "g-1", `{"repo":"acme/flows","branch":"main","path":"wft"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"imported":2`) {
		t.Fatalf("git import = %d %s", w.Code, w.Body.String())
	}
	if n := len(mustList(t, f.store, uid)); n != 2 {
		t.Fatalf("workflows = %d, want 2", n)
	}
}

func TestMCPImportFromCluster(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	connID, _, err := f.store.CreateConnector(uid, "c")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	servesArgoNamespace(t, f.store, connID, "argo-a", "argo")
	listed := &connectorv1.ListResourcesResult{Items: []*connectorv1.ListResourcesResult_Item{
		{Kind: "WorkflowTemplate", Name: "imported-tmpl", Namespace: "argo", ManifestYaml: []byte(importableTemplateYAML)},
	}}
	tok := f.mint(t, sess, scopeClustersRead, scopeWorkflowsWrite)

	playConnector(f.srv.Dispatcher, connID, listed)
	_, resp := f.callTool(t, tok.Token, "dagweave_list_cluster_definitions", map[string]any{
		"connectorId": connID, "namespace": "argo", "argoInstanceId": "argo-a"})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, "imported-tmpl") {
		t.Fatalf("list = %s (isError %v)", text, isErr)
	}

	playConnector(f.srv.Dispatcher, connID, listed)
	_, resp = f.callTool(t, tok.Token, "dagweave_import_from_cluster", map[string]any{
		"connectorId": connID, "namespace": "argo", "argoInstanceId": "argo-a",
		"names": []any{"imported-tmpl"}, mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, `"imported":1`) {
		t.Fatalf("import = %s (isError %v)", text, isErr)
	}
	if n := len(mustList(t, f.store, uid)); n != 1 {
		t.Fatalf("workflows = %d, want 1", n)
	}
}
