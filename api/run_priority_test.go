package api

import (
	"net/http"
	"testing"

	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

func TestRunPriorityFollowsTheTrigger(t *testing.T) {
	push := func(branch, def string) map[string]string {
		return map[string]string{paramGitHubEvent: store.GitEventPush, paramGitHubBranch: branch, paramGitHubDefaultBranch: def}
	}
	for _, c := range []struct {
		name   string
		source string
		params map[string]string
		want   int32
	}{
		{"tag", runSourceGitHub, map[string]string{paramGitHubEvent: store.GitEventTag}, priorityHigh},
		{"push to the default branch", runSourceGitHub, push("master", "master"), priorityHigh},
		{"push to a bot branch", runSourceGitHub, push("renovate/go-github", "master"), priorityLow},
		{"push to another branch", runSourceGitHub, push("feature/x", "master"), 0},
		{"push when the default branch is unknown", runSourceGitHub, push("master", ""), 0},
		{"pull request", runSourceGitHub, map[string]string{paramGitHubEvent: store.GitEventPullRequest}, 0},
		{"cron", "cron", nil, priorityLow},
		{"hand-started", "manual", nil, 0},
		{"generic webhook", "webhook", nil, 0},
	} {
		if got := runPriority(c.source, c.params); got != c.want {
			t.Errorf("%s: priority %d, want %d", c.name, got, c.want)
		}
	}
	if !(priorityHigh > 0 && priorityLow < 0) {
		t.Fatal("high must outrank the unset middle, and low must trail it")
	}
}

func specPriority(t *testing.T, manifest []byte) *int32 {
	t.Helper()
	var doc struct {
		Spec struct {
			Priority *int32 `json:"priority"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Spec.Priority
}

func TestSetRunPriorityKeepsTheWorkflowsOwn(t *testing.T) {
	own := []byte("spec:\n  priority: 3\n")
	got, err := setRunPriority(own, priorityLow)
	if err != nil {
		t.Fatal(err)
	}
	if p := specPriority(t, got); p == nil || *p != 3 {
		t.Fatalf("workflow's own priority replaced: %v", p)
	}
	got, err = setRunPriority([]byte("spec: {}\n"), 0)
	if err != nil || specPriority(t, got) != nil {
		t.Fatalf("zero must leave the manifest alone: %v %s", err, got)
	}
}

// The submitted Workflow carries the priority of what fired it.
func TestSubmittedGithubWorkflowCarriesItsPriority(t *testing.T) {
	for _, c := range []struct {
		name, event, branch, ref, body string
		want                           *int32
	}{
		{"default branch push", "push", "main", "refs/heads/main", `{"ref":"refs/heads/main","after":"a1","repository":{"full_name":"acme/widget","default_branch":"main"}}`, ptr32(priorityHigh)},
		{"bot branch push", "push", "renovate/**", "", `{"ref":"refs/heads/renovate/go-github","after":"a2","repository":{"full_name":"acme/widget","default_branch":"main"}}`, ptr32(priorityLow)},
		{"pull request", "pull_request", "main", "", `{"action":"opened","repository":{"full_name":"acme/widget"},"pull_request":{"number":4,"base":{"ref":"main"},"head":{"sha":"a3"}}}`, nil},
		{"tag", "push", "", "", `{"ref":"refs/tags/v1.2.3","after":"a4","repository":{"full_name":"acme/widget","default_branch":"main"}}`, ptr32(priorityHigh)},
	} {
		tr := store.Trigger{GitRepo: "acme/widget", GitBranch: c.branch}
		switch {
		case c.event == "pull_request":
			tr.GitEvent = store.GitEventPullRequest
		case c.name == "tag":
			tr.GitEvent = store.GitEventTag
		}
		srv, d, connID := githubParamTestServer(t, tr)
		if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, c.event, "d-"+c.name, []byte(c.body)); code != http.StatusAccepted {
			t.Fatalf("%s = %d, want 202", c.name, code)
		}
		cmds := d.drain(connID)
		if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
			t.Fatalf("%s: want 1 SubmitWorkflow, got %d", c.name, len(cmds))
		}
		got := specPriority(t, cmds[0].GetSubmitWorkflow().GetManifestYaml())
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: spec.priority %v, want %v", c.name, got, c.want)
		}
	}
}

func ptr32(v int32) *int32 { return &v }
