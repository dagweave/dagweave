package api

import (
	"encoding/json"
	"log"

	"github.com/dagweave/dagweave/store"
)

// hasLiveCommitTwin reports whether the workflow already has an unfinished GitHub run
// for the commit in params that arrived as the other half of a push and pull request
// pair. Renovate's branch push and the pull_request event for the same head commit
// are one change, and a CI row that takes an hour should not run it twice.
func (s *Server) hasLiveCommitTwin(t store.Trigger, params map[string]string) bool {
	if s.Runs == nil || params[paramGitHubSha] == "" {
		//failopen:allow hasLiveCommitTwin open=false 0352-one-run-per-commit-of-a-push-and-its-pull-request.md -- with no runs to look at the delivery dispatches, and a second run beats a lost one
		return false
	}
	live, err := s.Runs.LiveWorkflowRuns(t.OwnerID, t.WorkflowID)
	if err != nil {
		log.Printf("commit twin: list live runs of workflow %s: %v", t.WorkflowID, err)
		//failopen:allow hasLiveCommitTwin open=false 0352-one-run-per-commit-of-a-push-and-its-pull-request.md -- a store fault dispatches the delivery, and a second run beats a lost one
		return false
	}
	for _, c := range live {
		run, err := s.Runs.GetRun(c.ID, t.OwnerID)
		if err != nil || run.Source != runSourceGitHub || len(run.Params) == 0 {
			continue
		}
		var p map[string]string
		if json.Unmarshal(run.Params, &p) == nil && isCommitTwin(p, params) {
			return true
		}
	}
	return false
}

// isCommitTwin reports whether a and b are a branch push and a pull request of one commit
// in one repo. A push to the pull request's own base branch is a merge landing, not a twin.
func isCommitTwin(a, b map[string]string) bool {
	if a[paramGitHubRepo] != b[paramGitHubRepo] || a[paramGitHubSha] != b[paramGitHubSha] {
		return false
	}
	if a[paramGitHubEvent] == store.GitEventPullRequest {
		a, b = b, a
	}
	return a[paramGitHubEvent] == store.GitEventPush && b[paramGitHubEvent] == store.GitEventPullRequest &&
		a[paramGitHubBranch] != "" && a[paramGitHubBranch] != b["githubBaseRef"]
}
