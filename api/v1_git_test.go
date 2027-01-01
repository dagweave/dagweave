package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/store"
)

// gitFixture is the v1 fixture with a repo the team's claimed installation reaches.
func gitFixture(t *testing.T) (*v1Fixture, string, string, *fakeLinkRepo, *fakePublisher) {
	t.Helper()
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	repo := &fakeLinkRepo{head: "c1", files: map[string]string{
		"wft/build-image.yaml": wftWithImage("build-image", "alpine:3.20"),
		"wft/notify.yaml":      wftWithImage("notify", "alpine:3.20"),
	}}
	pub := &fakePublisher{}
	f.srv.githubLinks = repo
	f.srv.Publisher = pub
	f.srv.Installations = f.store
	if err := f.store.ClaimGitHubInstallation(store.GitHubInstallation{ID: 7, OwnerID: uid, AccountLogin: "acme", ClaimedBy: uid}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	return f, uid, sess, repo, pub
}

func TestV1GitLinkSyncPushAndUnlink(t *testing.T) {
	f, uid, sess, repo, pub := gitFixture(t)

	reader := f.mint(t, sess, scopeGitRead)
	link := `{"repo":"acme/flows","ref":"main","path":"wft"}`
	if w := f.post("/api/v1/git/link", reader.Token, "g-0", link); w.Code != http.StatusForbidden {
		t.Fatalf("link with git:read = %d, want 403", w.Code)
	}
	tok := f.mint(t, sess, scopeGitRead, scopeGitWrite)
	if w := f.post("/api/v1/git/link", tok.Token, "g-1", `{"repo":"acme/flows","ref":"main","path":"wft","extra":1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("link with an undeclared field = %d, want 400", w.Code)
	}
	w := f.post("/api/v1/git/link", tok.Token, "g-2", link)
	if w.Code != http.StatusOK {
		t.Fatalf("link = %d %s", w.Code, w.Body.String())
	}
	var res importBulkResponse
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Imported != 2 {
		t.Fatalf("linked %d, want 2: %s", res.Imported, w.Body.String())
	}
	id := idOf(t, res, "notify")

	if got := f.get("/api/v1/workflows/"+id+"/git", reader.Token); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"wft/notify.yaml"`) {
		t.Fatalf("get link = %d %s", got.Code, got.Body.String())
	}

	repo.push("c2", func(files map[string]string) { files["wft/notify.yaml"] = wftWithImage("notify", "alpine:3.21") })
	if w := f.post("/api/v1/workflows/"+id+"/git/sync", tok.Token, "g-3", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"c2"`) {
		t.Fatalf("sync = %d %s", w.Code, w.Body.String())
	}
	if ir, _ := f.store.Get(id, uid); !strings.Contains(string(ir), "alpine:3.21") {
		t.Fatalf("sync left the old body: %s", ir)
	}

	l, _ := f.store.GetGitLink(id, uid)
	push := `{"mode":"commit","contentHash":"` + l.ContentHash + `"}`
	if w := f.post("/api/v1/workflows/"+id+"/publish", tok.Token, "g-4", push); w.Code != http.StatusOK {
		t.Fatalf("push = %d %s", w.Code, w.Body.String())
	}
	if pub.got.Path != "wft/notify.yaml" || pub.got.Mode != git.ModeCommit {
		t.Fatalf("pushed %+v, want a commit to the linked file", pub.got)
	}

	if w := f.send(http.MethodDelete, "/api/v1/workflows/"+id+"/git", tok.Token, "g-5", ""); w.Code != http.StatusNoContent {
		t.Fatalf("unlink = %d %s", w.Code, w.Body.String())
	}
	if got := f.get("/api/v1/workflows/"+id+"/git", reader.Token); got.Code != http.StatusNotFound {
		t.Fatalf("link after unlink = %d, want 404", got.Code)
	}
}

func TestLinkedFileReadsAtTheLinkedCommit(t *testing.T) {
	f, uid, sess, repo, _ := gitFixture(t)
	tok := f.mint(t, sess, scopeGitRead, scopeGitWrite)
	w := f.post("/api/v1/git/link", tok.Token, "f-1", `{"repo":"acme/flows","ref":"main","path":"wft/notify.yaml"}`)
	var res importBulkResponse
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	id := idOf(t, res, "notify")

	before := len(f.allAudit(t, uid))
	got := f.session("/api/workflows/"+id+"/git/file", sess)
	if got.Code != http.StatusOK {
		t.Fatalf("git file = %d %s", got.Code, got.Body.String())
	}
	var file gitLinkedFile
	_ = json.Unmarshal(got.Body.Bytes(), &file)
	if file.SHA != "c1" || file.Path != "wft/notify.yaml" || file.Content != wftWithImage("notify", "alpine:3.20") || repo.fetchedAt != "c1" {
		t.Fatalf("git file = %+v fetched at %q, want notify.yaml as read at c1", file, repo.fetchedAt)
	}
	rows := f.newReads(t, uid, before)
	if len(rows) != 1 || rows[0].Action != gitFileRead.action || rows[0].ObjectID != id || !rows[0].Read ||
		rows[0].ActorCredential != store.AuditCredentialSession {
		t.Fatalf("the read wrote %+v, want one browser read of the file", rows)
	}

	_, other := f.user(t, "other@test")
	if w := f.session("/api/workflows/"+id+"/git/file", other); w.Code != http.StatusNotFound {
		t.Fatalf("another team's read = %d, want 404", w.Code)
	}
	plain, err := f.store.Create(json.RawMessage(`{"name":"plain"}`), "plain", "", uid)
	if err != nil {
		t.Fatal(err)
	}
	if w := f.session("/api/workflows/"+plain+"/git/file", sess); w.Code != http.StatusNotFound {
		t.Fatalf("an unlinked workflow's file = %d, want 404", w.Code)
	}
}

func TestMCPGitTools(t *testing.T) {
	f, uid, sess, _, _ := gitFixture(t)
	tok := f.mint(t, sess, scopeGitRead, scopeGitWrite, scopeWorkflowsRead)
	_, resp := f.callTool(t, tok.Token, "dagweave_link_git", map[string]any{
		"repo": "acme/flows", "ref": "main", "path": "wft/build-image.yaml", mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, `"imported":1`) {
		t.Fatalf("link_git = %s (isError %v)", text, isErr)
	}
	rows := mustList(t, f.store, uid)
	if len(rows) != 1 {
		t.Fatalf("workflows after link = %d", len(rows))
	}
	_, resp = f.callTool(t, tok.Token, "dagweave_sync_workflow_from_git", map[string]any{"workflowId": rows[0].ID, mcpIdempotencyArg: "m-2"})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("sync tool failed: %s", text)
	}
	_, resp = f.callTool(t, tok.Token, "dagweave_list_git_repos", nil)
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("list repos failed: %s", text)
	}
}
