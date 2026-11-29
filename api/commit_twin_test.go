package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// twinServer has one workflow fired by a push to renovate/** and by a pull request into main.
func twinServer(t *testing.T) (string, *store.Memory, string) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d, GitHubWebhookSecret: githubTestSecret}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)
	for _, tr := range []store.Trigger{
		{GitBranch: "renovate/**", GitEvent: store.GitEventPush},
		{GitBranch: "main", GitEvent: store.GitEventPullRequest},
		{GitBranch: "main", GitEvent: store.GitEventPush},
	} {
		tr.OwnerID, tr.WorkflowID, tr.ConnectorID = store.GlobalOwner, wfID, connID
		tr.Namespace, tr.Type, tr.Enabled, tr.GitRepo = "argo", store.TriggerTypeGithub, true, "acme/widget"
		if _, err := st.CreateTrigger(tr); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv.URL + "/api/webhooks/github", st, wfID
}

func twinPush(ref, sha string) []byte {
	return []byte(fmt.Sprintf(`{"ref":%q,"after":%q,"repository":{"full_name":"acme/widget"}}`, ref, sha))
}

func twinPR(sha string) []byte {
	return []byte(fmt.Sprintf(`{"action":"synchronize","number":23,"repository":{"full_name":"acme/widget"},"pull_request":{"number":23,"base":{"ref":"main"},"head":{"sha":%q}}}`, sha))
}

func twinDeliver(t *testing.T, url, event, id string, body []byte) {
	t.Helper()
	if code := postGithub(t, url, githubTestSecret, event, id, body); code != http.StatusAccepted {
		t.Fatalf("%s %s = %d, want 202", event, id, code)
	}
}

func TestPushAndPullRequestOfOneCommitQueueOneRun(t *testing.T) {
	for _, order := range []string{"push first", "pull request first"} {
		url, st, _ := twinServer(t)
		push := func(id string) { twinDeliver(t, url, "push", id, twinPush("refs/heads/renovate/go-github", "sha1")) }
		pr := func(id string) { twinDeliver(t, url, "pull_request", id, twinPR("sha1")) }
		if order == "push first" {
			push("d1")
			pr("d2")
		} else {
			pr("d1")
			push("d2")
		}
		if n := runCount(t, st); n != 1 {
			t.Fatalf("%s: %d runs for one commit, want 1", order, n)
		}
	}
}

func TestNewCommitOfTheSamePullRequestStillRuns(t *testing.T) {
	url, st, _ := twinServer(t)
	twinDeliver(t, url, "push", "d1", twinPush("refs/heads/renovate/go-github", "sha1"))
	twinDeliver(t, url, "pull_request", "d2", twinPR("sha1"))
	twinDeliver(t, url, "push", "d3", twinPush("refs/heads/renovate/go-github", "sha2"))
	twinDeliver(t, url, "pull_request", "d4", twinPR("sha2"))
	if n := runCount(t, st); n != 2 {
		t.Fatalf("%d runs for two commits, want 2", n)
	}
}

func TestPushToTheBaseBranchIsNoTwinOfAPullRequestAtTheSameCommit(t *testing.T) {
	url, st, _ := twinServer(t)
	twinDeliver(t, url, "push", "d1", twinPush("refs/heads/main", "sha1"))
	twinDeliver(t, url, "pull_request", "d2", twinPR("sha1"))
	if n := runCount(t, st); n != 2 {
		t.Fatalf("%d runs, want 2", n)
	}
}

func TestFinishedRunDoesNotBlockItsTwin(t *testing.T) {
	url, st, wfID := twinServer(t)
	twinDeliver(t, url, "push", "d1", twinPush("refs/heads/renovate/go-github", "sha1"))
	runs, _ := st.LiveWorkflowRuns(store.GlobalOwner, wfID)
	if _, err := st.SupersedeRun(runs[0].ID, store.GlobalOwner, "other", time.Now()); err != nil {
		t.Fatal(err)
	}
	twinDeliver(t, url, "pull_request", "d2", twinPR("sha1"))
	if n := runCount(t, st); n != 2 {
		t.Fatalf("%d runs, want 2: a failed run should not stop the pull request's own", n)
	}
}

func TestIsCommitTwin(t *testing.T) {
	push := map[string]string{paramGitHubRepo: "a/b", paramGitHubSha: "s", paramGitHubEvent: store.GitEventPush, paramGitHubBranch: "renovate/x"}
	pr := map[string]string{paramGitHubRepo: "a/b", paramGitHubSha: "s", paramGitHubEvent: store.GitEventPullRequest, "githubBaseRef": "main"}
	with := func(m map[string]string, k, v string) map[string]string {
		c := map[string]string{}
		for a, b := range m {
			c[a] = b
		}
		c[k] = v
		return c
	}
	cases := []struct {
		name string
		a, b map[string]string
		want bool
	}{
		{"push and pr", push, pr, true},
		{"pr and push", pr, push, true},
		{"other sha", push, with(pr, paramGitHubSha, "t"), false},
		{"other repo", push, with(pr, paramGitHubRepo, "a/c"), false},
		{"push to the pr's base", with(push, paramGitHubBranch, "main"), pr, false},
		{"two pushes", push, push, false},
		{"two prs", pr, pr, false},
		{"tag", with(push, paramGitHubEvent, store.GitEventTag), pr, false},
	}
	for _, c := range cases {
		if got := isCommitTwin(c.a, c.b); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
