package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/store"
)

// fakeLinkRepo is one repo on one branch: a head commit and the files at it.
type fakeLinkRepo struct {
	mu        sync.Mutex
	head      string
	files     map[string]string
	fetchedAt string
}

func (f *fakeLinkRepo) RepoInstallationToken(_ context.Context, owner, name string) (string, bool, error) {
	return "ghs_test", owner+"/"+name == "acme/flows", nil
}

func (f *fakeLinkRepo) ListRepoYAML(_ context.Context, _, _, _, _, subpath string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for p := range f.files {
		if subpath == "" || p == subpath || strings.HasPrefix(p, subpath+"/") {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeLinkRepo) FetchRepoFile(_ context.Context, _, _, _, path, ref string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetchedAt = ref
	c, ok := f.files[path]
	if !ok {
		return nil, fmt.Errorf("fetch %s: %w", path, ghapp.ErrNotFound)
	}
	return []byte(c), nil
}

func (f *fakeLinkRepo) HeadCommit(_ context.Context, _, _, branch string) (ghapp.Commit, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if branch != "main" {
		return ghapp.Commit{}, true, fmt.Errorf("branch %s: %w", branch, ghapp.ErrNotFound)
	}
	return ghapp.Commit{SHA: f.head}, true, nil
}

func (f *fakeLinkRepo) push(head string, change func(files map[string]string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head = head
	change(f.files)
}

func wftWithImage(name, image string) string {
	return "apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: " + name +
		"\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n" +
		"        image: " + image + "\n        command: [echo]\n"
}

func newLinkFixture(t *testing.T) (*httptest.Server, *store.Memory, *fakeLinkRepo, *fakePublisher) {
	t.Helper()
	repo := &fakeLinkRepo{head: "c1", files: map[string]string{
		"wft/build-image.yaml": wftWithImage("build-image", "alpine:3.20"),
		"wft/notify.yaml":      wftWithImage("notify", "alpine:3.20"),
		"wft/README.yaml":      "title: not argo\n",
		"wft/pair.yaml":        wftWithImage("one", "a:1") + "---\n" + wftWithImage("two", "a:1"),
		"elsewhere/x.yaml":     wftWithImage("x", "a:1"),
	}}
	st := store.NewMemory()
	pub := &fakePublisher{}
	d := NewDispatcher()
	s := &Server{Store: st, Triggers: st, Connectors: st, Runs: st, Dispatcher: d, Publisher: pub, githubLinks: repo,
		GitHubWebhookSecret: "hook-secret"}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv, st, repo, pub
}

func linkFolderOK(t *testing.T, url string) importBulkResponse {
	t.Helper()
	var res importBulkResponse
	postJSON(t, url+"/api/git/link", []byte(`{"repo":"acme/flows","ref":"main","path":"wft"}`), 200, &res)
	return res
}

func idOf(t *testing.T, res importBulkResponse, name string) string {
	t.Helper()
	for _, r := range res.Results {
		if r.Name == name && r.Status == importImported {
			return r.ID
		}
	}
	t.Fatalf("%s was not linked: %+v", name, res.Results)
	return ""
}

func TestGitLinkFolder(t *testing.T) {
	srv, st, _, _ := newLinkFixture(t)
	res := linkFolderOK(t, srv.URL)
	if res.Imported != 2 {
		t.Fatalf("linked %d, want the two WorkflowTemplates: %+v", res.Imported, res.Results)
	}
	statuses := map[string]string{}
	for _, r := range res.Results {
		statuses[r.Name] = r.Status
	}
	if statuses["wft/README.yaml"] != importSkipped || statuses["wft/pair.yaml"] != importFailed {
		t.Fatalf("non-Argo file and two-resource file = %v, want skipped and failed", statuses)
	}
	id := idOf(t, res, "build-image")
	l, err := st.GetGitLink(id, store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	if l.Path != "wft/build-image.yaml" || l.CommitSHA != "c1" || l.Kind != "WorkflowTemplate" || l.State != store.GitLinkOK {
		t.Fatalf("link = %+v", l)
	}

	// The Workflows list says where a linked one lives.
	resp, err := http.Get(srv.URL + "/api/workflows")
	if err != nil {
		t.Fatal(err)
	}
	var rows []store.Summary
	_ = json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	marked := 0
	for _, row := range rows {
		if row.Git != nil && row.Git.Repo == "acme/flows" && strings.HasPrefix(row.Git.Path, "wft/") {
			marked++
		}
	}
	if marked != 2 {
		t.Fatalf("list marks %d rows as linked, want 2: %+v", marked, rows)
	}

	// Linking again re-reads what is there rather than making copies.
	again := linkFolderOK(t, srv.URL)
	if idOf(t, again, "build-image") != id || len(mustList(t, st, store.GlobalOwner)) != 2 {
		t.Fatalf("second link made new workflows: %d rows", len(mustList(t, st, store.GlobalOwner)))
	}
}

func TestGitLinkedWorkflowIsReadOnly(t *testing.T) {
	srv, st, _, _ := newLinkFixture(t)
	id := idOf(t, linkFolderOK(t, srv.URL), "notify")
	current, _ := st.Get(id, store.GlobalOwner)

	edited := bytes.Replace(current, []byte("alpine:3.20"), []byte("alpine:3.21"), 1)
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/workflows/"+id, bytes.NewReader(edited))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), gitLinkedCode) {
		t.Fatalf("edit of a linked workflow = %d %s, want 409 %s", resp.StatusCode, body, gitLinkedCode)
	}

	// Filing it in a folder is Dagweave's business, not the file's.
	var doc map[string]any
	_ = json.Unmarshal(current, &doc)
	doc["folder"] = "ci"
	moved, _ := json.Marshal(doc)
	putJSON(t, srv.URL+"/api/workflows/"+id, moved, http.StatusOK)
	if got, _ := st.Get(id, store.GlobalOwner); folderOf(got) != "ci" {
		t.Fatalf("folder = %q, want ci", folderOf(got))
	}

	// Unlinked, it is an ordinary workflow again.
	req, _ = http.NewRequest(http.MethodDelete, srv.URL+"/api/workflows/"+id+"/git", nil)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unlink = %v %v", resp, err)
	}
	putJSON(t, srv.URL+"/api/workflows/"+id, edited, http.StatusOK)
}

func signedPush(t *testing.T, url, delivery string, payload map[string]any) {
	t.Helper()
	body, _ := json.Marshal(payload)
	mac := hmac.New(sha256.New, []byte("hook-secret"))
	mac.Write(body)
	req, _ := http.NewRequest(http.MethodPost, url+"/api/webhooks/github", bytes.NewReader(body))
	req.Header.Set(githubSignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set(githubDeliveryHeader, delivery)
	req.Header.Set(githubEventHeader, "push")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("push delivery = %d, want 202", resp.StatusCode)
	}
}

func waitForLink(t *testing.T, st *store.Memory, id string, ok func(store.GitLink) bool) store.GitLink {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		l, _ := st.GetGitLink(id, store.GlobalOwner)
		if ok(l) {
			return l
		}
		if time.Now().After(deadline) {
			t.Fatalf("link never settled: %+v", l)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func pushPayload(after string, modified, removed []string) map[string]any {
	return map[string]any{
		"ref": "refs/heads/main", "after": after,
		"repository": map[string]any{"full_name": "acme/flows"},
		"commits":    []map[string]any{{"modified": modified, "removed": removed}},
	}
}

func TestGitLinkFollowsPushes(t *testing.T) {
	srv, st, repo, _ := newLinkFixture(t)
	res := linkFolderOK(t, srv.URL)
	build, notify := idOf(t, res, "build-image"), idOf(t, res, "notify")

	// A push that changes one file re-reads it and moves the other one's commit only.
	repo.push("c2", func(f map[string]string) { f["wft/build-image.yaml"] = wftWithImage("build-image", "alpine:3.21") })
	signedPush(t, srv.URL, "d1", pushPayload("c2", []string{"wft/build-image.yaml"}, nil))
	waitForLink(t, st, build, func(l store.GitLink) bool { return l.CommitSHA == "c2" })
	if ir, _ := st.Get(build, store.GlobalOwner); !strings.Contains(string(ir), "alpine:3.21") {
		t.Fatalf("the pushed change never reached the copy: %s", ir)
	}
	waitForLink(t, st, notify, func(l store.GitLink) bool { return l.CommitSHA == "c2" })

	// A file Dagweave can't read keeps the last good copy and says why.
	repo.push("c3", func(f map[string]string) { f["wft/notify.yaml"] = "kind: [" })
	signedPush(t, srv.URL, "d2", pushPayload("c3", []string{"wft/notify.yaml"}, nil))
	l := waitForLink(t, st, notify, func(l store.GitLink) bool { return l.State == store.GitLinkUnreadable })
	if l.CommitSHA != "c2" || l.Error == "" {
		t.Fatalf("unreadable link = %+v, want the c2 copy kept and a reason", l)
	}

	// Moved: the old path goes missing, and linking the folder again follows it.
	repo.push("c4", func(f map[string]string) {
		f["wft/ci/build-image.yaml"] = f["wft/build-image.yaml"]
		delete(f, "wft/build-image.yaml")
	})
	signedPush(t, srv.URL, "d3", pushPayload("c4", nil, []string{"wft/build-image.yaml"}))
	waitForLink(t, st, build, func(l store.GitLink) bool { return l.State == store.GitLinkMissing })
	if _, err := st.Get(build, store.GlobalOwner); err != nil {
		t.Fatalf("a deleted file took its workflow with it: %v", err)
	}
	again := linkFolderOK(t, srv.URL)
	if idOf(t, again, "build-image") != build {
		t.Fatal("the moved file got a new workflow instead of its old one")
	}
	if l, _ := st.GetGitLink(build, store.GlobalOwner); l.Path != "wft/ci/build-image.yaml" || l.State != store.GitLinkOK {
		t.Fatalf("moved link = %+v", l)
	}
}

func TestGitLinkedPushRefusesAChangedFile(t *testing.T) {
	srv, st, repo, pub := newLinkFixture(t)
	id := idOf(t, linkFolderOK(t, srv.URL), "notify")
	opened, _ := st.GetGitLink(id, store.GlobalOwner)
	ir, _ := st.Get(id, store.GlobalOwner)
	edited := bytes.Replace(ir, []byte("alpine:3.20"), []byte("alpine:3.22"), 1)
	body, _ := json.Marshal(map[string]any{"repo": "someone/else", "path": "x.yaml", "branch": "dev",
		"mode": "pr", "ir": json.RawMessage(edited), "contentHash": opened.ContentHash})

	var res git.Result
	postJSON(t, srv.URL+"/api/workflows/"+id+"/publish", body, 200, &res)
	if pub.got.Repo != "acme/flows" || pub.got.Path != "wft/notify.yaml" || pub.got.Branch != "main" || pub.got.Mode != git.ModePR {
		t.Fatalf("push went to %+v, want the linked file on main as a pull request", pub.got)
	}

	repo.push("c9", func(f map[string]string) { f["wft/notify.yaml"] = wftWithImage("notify", "alpine:9") })
	resp, err := http.Post(srv.URL+"/api/workflows/"+id+"/publish", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(out), gitChangedCode) {
		t.Fatalf("push over a changed file = %d %s, want 409 %s", resp.StatusCode, out, gitChangedCode)
	}
	if l, _ := st.GetGitLink(id, store.GlobalOwner); l.CommitSHA != "c9" {
		t.Fatalf("the refusal did not re-read the file: %+v", l)
	}
}

func TestLinkedWorkflowTemplateRunsByReference(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	_, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeWorkflowsWrite, scopeRunsWrite)
	id := saved(t, f.postSave(tok.Token, "key-1", map[string]any{"workflow": twoRequiredParams["template with workflow parameters"]})).ID
	if err := f.store.PutGitLink(store.GitLink{WorkflowID: id, OwnerID: uid, Repo: "acme/flows", Ref: "main",
		Path: "wft/two.yaml", CommitSHA: "abc123", Name: "two-required", Kind: "WorkflowTemplate", State: store.GitLinkOK}); err != nil {
		t.Fatal(err)
	}
	run := func(key string, params map[string]string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]any{"connectorId": connID, "namespace": "argo", "params": params})
		return f.post("/api/v1/workflows/"+id+"/run", tok.Token, key, string(b))
	}

	// The required-parameter check still runs against Dagweave's copy.
	if w := run("r-1", map[string]string{"region": "eu"}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "tier") {
		t.Fatalf("run without tier = %d %s, want 400 naming tier", w.Code, w.Body.String())
	}
	if w := run("r-2", map[string]string{"region": "eu", "tier": "gold"}); w.Code != http.StatusOK {
		t.Fatalf("run = %d %s", w.Code, w.Body.String())
	}
	runs := f.runsFor(t, uid)
	got := f.runByID(t, uid, runs[0].ID)
	m := got.Manifest
	if !strings.Contains(m, "workflowTemplateRef") || !strings.Contains(m, "name: two-required") || strings.Contains(m, "templates:") {
		t.Fatalf("manifest does not run the WorkflowTemplate by reference:\n%s", m)
	}
	if !strings.Contains(m, "value: gold") {
		t.Fatalf("manifest lost the run's parameters:\n%s", m)
	}
	if !strings.Contains(string(got.GitSource), `"sha":"abc123"`) {
		t.Fatalf("run git source = %s, want the linked commit", got.GitSource)
	}
}

// downChecker is an authz backend that cannot answer.
type downChecker struct{ fakeRepoChecker }

func (downChecker) Can(context.Context, authz.Subject, authz.Action, authz.Object) (bool, error) {
	return false, errors.New("authz backend unreachable")
}

// linksDown is a store whose Git links cannot be read.
type linksDown struct{ *store.Memory }

func (linksDown) GetGitLink(string, string) (store.GitLink, error) {
	return store.GitLink{}, errors.New("git_links unreachable")
}

// An outage is never an answer: a checker that can't answer is not "not yours",
// and a link table that can't be read is not "not linked", which would let a
// save through onto a file Git owns.
func TestGitLinkOutagesAreNotAnswers(t *testing.T) {
	repo := &fakeLinkRepo{head: "c1", files: map[string]string{"wft/a.yaml": wftWithImage("a", "alpine:3.20")}}
	st := store.NewMemory()
	s := &Server{Store: st, githubLinks: repo}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	var res importBulkResponse
	postJSON(t, srv.URL+"/api/git/link", []byte(`{"repo":"acme/flows","ref":"main","path":"wft"}`), 200, &res)
	id := idOf(t, res, "a")
	current, _ := st.Get(id, store.GlobalOwner)

	s.Authz = downChecker{}
	for _, path := range []string{"/api/workflows/" + id + "/git", "/api/workflows/" + id + "/git/sync"} {
		method := http.MethodGet
		if strings.HasSuffix(path, "sync") {
			method = http.MethodPost
		}
		req, _ := http.NewRequest(method, srv.URL+path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s %s with the checker down = %d, want 503", method, path, resp.StatusCode)
		}
	}

	s.Authz = nil
	s.Store = linksDown{st}
	edited := bytes.Replace(current, []byte("alpine:3.20"), []byte("alpine:9"), 1)
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/workflows/"+id, bytes.NewReader(edited))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("save with the link table down = %d, want 500", resp.StatusCode)
	}
	if got, _ := st.Get(id, store.GlobalOwner); bytes.Contains(got, []byte("alpine:9")) {
		t.Fatal("the save went through onto a workflow Git owns")
	}
}

// A nested templateRef to a WorkflowTemplate kept in Git is Argo CD's to put on
// the cluster, even when the registry holds a body under the same name.
func TestNoInstallOverAWorkflowTemplateFromGit(t *testing.T) {
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d, Templates: st}
	name, _, err := st.ResolveOrMint("team1", "backing", "h1", []byte(backingWFTYAML), nil)
	if err != nil {
		t.Fatal(err)
	}
	connID, _ := enrolledOwnedConnector(t, st, "team1")
	id, _ := st.Create(json.RawMessage(`{"name":"`+name+`"}`), name, "", "team1")
	if err := st.PutGitLink(store.GitLink{WorkflowID: id, OwnerID: "team1", Repo: "acme/flows", Ref: "main",
		Path: "wft/backing.yaml", Name: name, Kind: "WorkflowTemplate", State: store.GitLinkOK}); err != nil {
		t.Fatal(err)
	}
	if err := s.ensureTemplatesInstalled("team1", connID, "inst", "argo", deployRefManifest(name), nil); err != nil {
		t.Fatal(err)
	}
	if cmds := d.drain(connID); len(cmds) != 0 {
		t.Fatalf("installed %d objects over a WorkflowTemplate that Git owns", len(cmds))
	}
}

func TestWorkflowTemplateRefRunKeepsOnlyWhatTheRunSupplied(t *testing.T) {
	manifest := []byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: run-1
  labels: {a: b}
spec:
  entrypoint: main
  podMetadata:
    labels: {dagweave.io/workflow: w1}
  arguments:
    parameters:
      - {name: region, value: eu}
      - {name: size, value: small}
  templates:
    - name: main
      container: {image: alpine}
`)
	l := store.GitLink{Name: "shared-steps", Kind: kindClusterWorkflowTemplate, Path: "x.yaml"}
	out, err := workflowTemplateRefRun(manifest, l, map[string]string{"region": "eu"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"clusterScope: true", "name: shared-steps", "name: region", "dagweave.io/workflow: w1", "name: run-1"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	for _, gone := range []string{"size", "templates:", "entrypoint"} {
		if strings.Contains(s, gone) {
			t.Errorf("kept %q in\n%s", gone, s)
		}
	}
}
