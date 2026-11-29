package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

const githubTestSecret = "gh-webhook-secret-abc123"

// githubWebhookTestServer builds an auth-off server with an enrolled connector, a
// stored workflow, one enabled github trigger matching acme/widget@main, and the
// shared App webhook secret configured.
func githubWebhookTestServer(t *testing.T) (*httptest.Server, *store.Memory) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d,
		GitHubWebhookSecret: githubTestSecret}

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)

	// A push trigger (GitEvent left empty to also cover the "" == push default).
	if _, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main",
	}); err != nil {
		t.Fatalf("CreateTrigger push: %v", err)
	}
	// A pull_request trigger on the same repo, base branch main.
	if _, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: store.GitEventPullRequest,
	}); err != nil {
		t.Fatalf("CreateTrigger pull_request: %v", err)
	}
	// A tag trigger on the same repo (branch not meaningful).
	if _, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitEvent: store.GitEventTag,
	}); err != nil {
		t.Fatalf("CreateTrigger tag: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv, st
}

// githubPushBody is a minimal push payload for repo full_name + ref.
func githubPushBody(repo, ref string) []byte {
	return []byte(fmt.Sprintf(`{"ref":%q,"repository":{"full_name":%q}}`, ref, repo))
}

// githubPRBody is a minimal pull_request payload for repo full_name, action, and
// base branch.
func githubPRBody(repo, action, baseRef string) []byte {
	return []byte(fmt.Sprintf(
		`{"action":%q,"repository":{"full_name":%q},"pull_request":{"base":{"ref":%q}}}`,
		action, repo, baseRef))
}

// postGithub signs the raw body with secret (GitHub scheme: body only) and sends
// the delivery with the given event + delivery id. Returns the status code.
func postGithub(t *testing.T, url, secret, event, delivery string, body []byte) int {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(githubEventHeader, event)
	if delivery != "" {
		req.Header.Set(githubDeliveryHeader, delivery)
	}
	req.Header.Set(githubSignatureHeader, sig)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// githubParamTestServer builds an auth-off server with an enrolled connector, a
// stored workflow, and exactly the one github trigger passed in (its OwnerID /
// WorkflowID / ConnectorID / Namespace / Type / Enabled are filled in), returning
// the dispatcher + connector id so a test can drain the submitted manifest and
// assert the threaded event params.
func githubParamTestServer(t *testing.T, tr store.Trigger) (*httptest.Server, *Dispatcher, string) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d,
		GitHubWebhookSecret: githubTestSecret}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)
	tr.OwnerID, tr.WorkflowID, tr.ConnectorID = store.GlobalOwner, wfID, connID
	tr.Namespace, tr.Type, tr.Enabled = "argo", store.TriggerTypeGithub, true
	if _, err := st.CreateTrigger(tr); err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv, d, connID
}

// A push threads repo/ref/branch/sha/event into the dispatched run's parameters.
func TestGithubWebhookPushThreadsEventParams(t *testing.T) {
	srv, d, connID := githubParamTestServer(t, store.Trigger{GitRepo: "acme/widget", GitBranch: "main"})
	body := []byte(`{"ref":"refs/heads/main","after":"abc123def","repository":{"full_name":"acme/widget"}}`)
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("push = %d, want 202", code)
	}
	cmds := d.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("want 1 SubmitWorkflow, got %d", len(cmds))
	}
	got := paramMapFromManifest(t, cmds[0].GetSubmitWorkflow().GetManifestYaml())
	if got["githubRepo"] != "acme/widget" || got["githubBranch"] != "main" ||
		got["githubSha"] != "abc123def" || got["githubRef"] != "refs/heads/main" ||
		got["githubEvent"] != store.GitEventPush {
		t.Fatalf("threaded push params = %+v", got)
	}
}

// A pull_request threads repo/base-ref/PR#/head-sha/event into the run's parameters.
func TestGithubWebhookPullRequestThreadsEventParams(t *testing.T) {
	srv, d, connID := githubParamTestServer(t, store.Trigger{
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: store.GitEventPullRequest})
	body := []byte(`{"action":"opened","repository":{"full_name":"acme/widget"},` +
		`"pull_request":{"number":42,"base":{"ref":"main"},"head":{"sha":"deadbeef"}}}`)
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "pull_request", "d2", body); code != http.StatusAccepted {
		t.Fatalf("pull_request = %d, want 202", code)
	}
	cmds := d.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("want 1 SubmitWorkflow, got %d", len(cmds))
	}
	got := paramMapFromManifest(t, cmds[0].GetSubmitWorkflow().GetManifestYaml())
	if got["githubRepo"] != "acme/widget" || got["githubBaseRef"] != "main" ||
		got["githubPrNumber"] != "42" || got["githubSha"] != "deadbeef" ||
		got["githubEvent"] != store.GitEventPullRequest {
		t.Fatalf("threaded pull_request params = %+v", got)
	}
}

func TestGithubWebhookValidPushDispatches(t *testing.T) {
	srv, st := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	body := githubPushBody("acme/widget", "refs/heads/main")
	if code := postGithub(t, url, githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("valid push = %d, want 202", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("want 1 run dispatched, got %d", n)
	}
}

func TestGithubWebhookBadSignatureIs401(t *testing.T) {
	srv, st := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	body := githubPushBody("acme/widget", "refs/heads/main")
	// Signature computed with the wrong secret.
	if code := postGithub(t, url, "wrong-secret", "push", "d1", body); code != http.StatusUnauthorized {
		t.Fatalf("bad signature = %d, want 401", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("bad signature must dispatch nothing, got %d", n)
	}
}

func TestGithubWebhookReplayedDeliveryDeduped(t *testing.T) {
	srv, st := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	body := githubPushBody("acme/widget", "refs/heads/main")
	// First delivery dispatches.
	if code := postGithub(t, url, githubTestSecret, "push", "dup", body); code != http.StatusAccepted {
		t.Fatalf("first delivery = %d, want 202", code)
	}
	// Same delivery id again is a deduped 200 with no second dispatch.
	if code := postGithub(t, url, githubTestSecret, "push", "dup", body); code != http.StatusOK {
		t.Fatalf("replayed delivery = %d, want 200", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("replay must dispatch nothing, want 1 run got %d", n)
	}
}

func TestGithubWebhookNonMatchingBranchNoDispatch(t *testing.T) {
	srv, st := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	body := githubPushBody("acme/widget", "refs/heads/dev")
	// A push to a branch no trigger matches still acks 202 (don't leak match count).
	if code := postGithub(t, url, githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("non-matching branch = %d, want 202", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("non-matching branch must dispatch nothing, got %d", n)
	}
}

func TestGithubWebhookNonPushEventIgnored(t *testing.T) {
	srv, st := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	body := githubPushBody("acme/widget", "refs/heads/main")
	// A non-push event we don't handle is a 204 with no dispatch.
	if code := postGithub(t, url, githubTestSecret, "issues", "d1", body); code != http.StatusNoContent {
		t.Fatalf("non-push event = %d, want 204", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("non-push event must dispatch nothing, got %d", n)
	}
}

func TestGithubWebhookPullRequestOpenedDispatches(t *testing.T) {
	srv, st := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	body := githubPRBody("acme/widget", "opened", "main")
	if code := postGithub(t, url, githubTestSecret, "pull_request", "d1", body); code != http.StatusAccepted {
		t.Fatalf("pull_request opened = %d, want 202", code)
	}
	// Only the pull_request trigger fires; the push trigger on the same repo+branch
	// must not (event discriminator).
	if n := runCount(t, st); n != 1 {
		t.Fatalf("want 1 run for pull_request, got %d", n)
	}
}

func TestGithubWebhookPullRequestClosedIgnored(t *testing.T) {
	srv, st := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	body := githubPRBody("acme/widget", "closed", "main")
	// A closed PR still acks 202 (don't leak match count) but dispatches nothing.
	if code := postGithub(t, url, githubTestSecret, "pull_request", "d1", body); code != http.StatusAccepted {
		t.Fatalf("pull_request closed = %d, want 202", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("closed pull_request must dispatch nothing, got %d", n)
	}
}

func TestGithubWebhookTagPushDispatches(t *testing.T) {
	srv, st := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	// GitHub delivers tag creation as a push event with a refs/tags/ ref.
	body := githubPushBody("acme/widget", "refs/tags/v1.0.0")
	if code := postGithub(t, url, githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("tag push = %d, want 202", code)
	}
	// Only the tag trigger fires; the push trigger (refs/heads/) must not.
	if n := runCount(t, st); n != 1 {
		t.Fatalf("want 1 run for tag push, got %d", n)
	}
}

// githubPushBodyWithFiles is a push payload carrying one commit per file list, so
// a test can say how many commits GitHub sent as well as which files they touched.
func githubPushBodyWithFiles(repo, ref string, commits ...[]string) []byte {
	parts := make([]string, 0, len(commits))
	for _, files := range commits {
		quoted := make([]string, 0, len(files))
		for _, f := range files {
			quoted = append(quoted, fmt.Sprintf("%q", f))
		}
		parts = append(parts, fmt.Sprintf(`{"added":[],"removed":[],"modified":[%s]}`, strings.Join(quoted, ",")))
	}
	return []byte(fmt.Sprintf(`{"ref":%q,"after":"abc123","repository":{"full_name":%q},"commits":[%s]}`,
		ref, repo, strings.Join(parts, ",")))
}

// A push that touches only excluded paths fires nothing. The ack is still 202, because it
// has never said whether anything matched.
func TestGithubWebhookDocsOnlyPushStartsNoRun(t *testing.T) {
	srv, st := githubFilteredTestServer(t, store.GitPathFilter{Exclude: []string{"docs/**", "**.md", ".beads/**"}})
	body := githubPushBodyWithFiles("acme/widget", "refs/heads/main",
		[]string{"docs/adr/0233.md"}, []string{".beads/issues.jsonl"})
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("docs-only push = %d, want 202", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("a docs-only push must start no run, got %d", n)
	}
}

func TestGithubWebhookCodePushStillRuns(t *testing.T) {
	srv, st := githubFilteredTestServer(t, store.GitPathFilter{Exclude: []string{"docs/**", "**.md"}})
	body := githubPushBodyWithFiles("acme/widget", "refs/heads/main",
		[]string{"docs/adr/0233.md"}, []string{"api/triggers.go"})
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("code push = %d, want 202", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("one code file in the push must still run every gate, got %d runs", n)
	}
}

// The truncation caveat, end to end: twenty commits of documentation still run,
// because the payload cannot prove there was not a twenty-first.
func TestGithubWebhookTruncatedPushStillRuns(t *testing.T) {
	srv, st := githubFilteredTestServer(t, store.GitPathFilter{Exclude: []string{"docs/**"}})
	commits := make([][]string, 0, githubPushCommitCap)
	for i := 0; i < githubPushCommitCap; i++ {
		commits = append(commits, []string{fmt.Sprintf("docs/adr/%04d.md", i)})
	}
	body := githubPushBodyWithFiles("acme/widget", "refs/heads/main", commits...)
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("truncated push = %d, want 202", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("a push at the truncation cap must run rather than skip, got %d runs", n)
	}
}

// A skip must not move last_fired_at, since nothing fired.
func TestGithubWebhookSkipDoesNotRecordAFire(t *testing.T) {
	srv, st := githubFilteredTestServer(t, store.GitPathFilter{Exclude: []string{"docs/**"}})
	body := githubPushBodyWithFiles("acme/widget", "refs/heads/main", []string{"docs/adr/0233.md"})
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("docs-only push = %d, want 202", code)
	}
	ts, err := st.ListTriggers(store.GlobalOwner)
	if err != nil {
		t.Fatalf("ListTriggers: %v", err)
	}
	for _, tr := range ts {
		if tr.LastFiredAt != nil {
			t.Fatalf("trigger %s reports a fire it did not do", tr.ID)
		}
		if tr.LastError != "" {
			t.Fatalf("a skip is not an error, got %q", tr.LastError)
		}
	}
}

// githubFilteredTestServer is one enabled push trigger on acme/widget@main
// carrying the given path filter, and nothing else that could fire.
func githubFilteredTestServer(t *testing.T, f store.GitPathFilter) (*httptest.Server, *store.Memory) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d,
		GitHubWebhookSecret: githubTestSecret}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if _, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: store.GitEventPush,
		GitPaths: f,
	}); err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv, st
}

func TestGithubWebhookPingIs200(t *testing.T) {
	srv, _ := githubWebhookTestServer(t)
	url := srv.URL + "/api/webhooks/github"
	if code := postGithub(t, url, githubTestSecret, "ping", "d1", []byte(`{"zen":"hi"}`)); code != http.StatusOK {
		t.Fatalf("ping = %d, want 200", code)
	}
}
