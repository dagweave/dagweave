package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/store"
)

// pushLinked sends a linked workflow's stored body as an edit made on the opened hash.
func pushLinked(t *testing.T, url, id string, st *store.Memory, opened, mode string, overwrite bool) (int, string) {
	t.Helper()
	ir, _ := st.Get(id, store.GlobalOwner)
	body, _ := json.Marshal(map[string]any{"mode": mode, "ir": json.RawMessage(ir), "contentHash": opened, "overwrite": overwrite})
	resp, err := http.Post(url+"/api/workflows/"+id+"/publish", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// Pushing over a file Dagweave can't read replaces it with the last copy Dagweave read.
func TestPushReplacesAnUnreadableFile(t *testing.T) {
	srv, st, repo, pub := newLinkFixture(t)
	id := idOf(t, linkFolderOK(t, srv.URL), "notify")
	opened, _ := st.GetGitLink(id, store.GlobalOwner)
	repo.push("c2", func(f map[string]string) { f["wft/notify.yaml"] = "kind: WorkflowTemplate\nspec: [\n" })
	var l store.GitLink
	postJSON(t, srv.URL+"/api/workflows/"+id+"/git/sync", nil, 200, &l)
	if l.State != store.GitLinkUnreadable || l.ContentHash != opened.ContentHash {
		t.Fatalf("after a broken push the link = %+v, want unreadable on the last good hash", l)
	}

	if code, out := pushLinked(t, srv.URL, id, st, l.ContentHash, "pr", false); code != http.StatusOK {
		t.Fatalf("push over the unreadable file = %d %s, want it to go through", code, out)
	}
	if pub.got.Path != "wft/notify.yaml" || pub.got.Branch != "main" {
		t.Fatalf("push went to %+v, want the linked file", pub.got)
	}

	// A push from an older copy over a changed file is still refused.
	repo.push("c3", func(f map[string]string) { f["wft/notify.yaml"] = wftWithImage("notify", "alpine:9") })
	if code, out := pushLinked(t, srv.URL, id, st, opened.ContentHash, "commit", false); code != http.StatusConflict || !strings.Contains(out, gitChangedCode) {
		t.Fatalf("push over a readable changed file = %d %s, want 409 %s", code, out, gitChangedCode)
	}
}

// A pull request can go over a changed file because its diff shows what it
// replaces. A commit can't.
func TestPullRequestCanGoOverAChangedFile(t *testing.T) {
	srv, st, repo, pub := newLinkFixture(t)
	id := idOf(t, linkFolderOK(t, srv.URL), "notify")
	opened, _ := st.GetGitLink(id, store.GlobalOwner)
	repo.push("c9", func(f map[string]string) { f["wft/notify.yaml"] = wftWithImage("notify", "alpine:9") })

	if code, out := pushLinked(t, srv.URL, id, st, opened.ContentHash, "commit", true); code != http.StatusConflict {
		t.Fatalf("commit over a changed file = %d %s, want 409", code, out)
	}
	if code, out := pushLinked(t, srv.URL, id, st, opened.ContentHash, "pr", true); code != http.StatusOK {
		t.Fatalf("pull request over a changed file = %d %s, want 200", code, out)
	}
	if pub.got.Mode != git.ModePR || pub.got.Path != "wft/notify.yaml" {
		t.Fatalf("publisher saw %+v, want a pull request on the linked file", pub.got)
	}
}

// The link keeps the pull request, so the banner can say one is already open.
func TestLinkRemembersItsPullRequest(t *testing.T) {
	srv, st, _, _ := newLinkFixture(t)
	id := idOf(t, linkFolderOK(t, srv.URL), "notify")
	opened, _ := st.GetGitLink(id, store.GlobalOwner)
	if code, out := pushLinked(t, srv.URL, id, st, opened.ContentHash, "pr", false); code != http.StatusOK {
		t.Fatalf("push = %d %s", code, out)
	}
	resp, err := http.Get(srv.URL + "/api/workflows/" + id + "/git")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var l store.GitLink
	if err := json.NewDecoder(resp.Body).Decode(&l); err != nil {
		t.Fatal(err)
	}
	if l.PullRequest != "https://github.com/acme/repo/pull/1" || l.PullRequestHash != opened.ContentHash {
		t.Fatalf("link after a pull request = %+v, want the PR and the hash it was opened on", l)
	}
}
