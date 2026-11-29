package ghapp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// CheckRun is one check run, the thing GitHub renders next to a commit and a pull
// request's merge button. There is no Status field to get wrong: StartCheckRun and
// CompleteCheckRun each set the one they mean.
//
// The App holds checks:write, not statuses:write, so this is the whole of what
// dagweave can say about a commit. The two are different endpoints and a commit
// status call would come back 403.
type CheckRun struct {
	Name        string       `json:"name"`
	HeadSHA     string       `json:"head_sha"`
	Conclusion  string       `json:"conclusion"`
	DetailsURL  string       `json:"details_url,omitempty"`
	ExternalID  string       `json:"external_id,omitempty"`
	StartedAt   *time.Time   `json:"started_at,omitempty"`
	CompletedAt *time.Time   `json:"completed_at,omitempty"`
	Output      *CheckOutput `json:"output,omitempty"`
}

// CheckOutput is the panel under the check run: a one-line verdict and the body
// beneath it. GitHub rejects an output with an empty summary, so a caller that
// sets one has to fill both.
type CheckOutput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

// StartCheckRun posts cr as in_progress, with no conclusion, so a branch whose run
// has only been dispatched reads as pending rather than as having no checks.
// Renovate merges a branch once every check it can see is green, and a run that has
// not reported yet is otherwise invisible to it.
//
// ok is false with a nil error when the App is not installed on the repo, the same
// answer CompleteCheckRun gives.
func (c *Client) StartCheckRun(ctx context.Context, owner, repo string, cr CheckRun) (bool, error) {
	token, ok, err := c.RepoInstallationToken(ctx, owner, repo)
	if err != nil || !ok {
		return false, err
	}
	body := struct {
		CheckRun
		Conclusion string `json:"conclusion,omitempty"`
		Status     string `json:"status"`
	}{CheckRun: cr, Status: "in_progress"}
	u := fmt.Sprintf("%s/repos/%s/%s/check-runs", c.baseURL, owner, repo)
	if err := c.doBody(ctx, http.MethodPost, u, token, body, nil); err != nil {
		return false, err
	}
	return true, nil
}

// CompleteCheckRun reports cr as completed against owner/repo, authenticated with
// that repository's own installation token rather than the App JWT: the check-runs
// endpoint is installation-scoped and refuses the JWT.
//
// When StartCheckRun already posted a run with the same name and ExternalID on
// HeadSHA, that one is patched to completed. Otherwise a new completed run is
// posted. A second run beside a stale in_progress one would leave the commit
// pending for good, and a failed lookup posts anyway, because a lost verdict is
// worse than a duplicate.
//
// ok is false with a nil error when the App is not installed on the repo, which
// is RepoInstallationToken's answer to a 404 and not a fault worth reporting: a
// repo that has removed dagweave has said it does not want the check. Anything
// else comes back as an error.
func (c *Client) CompleteCheckRun(ctx context.Context, owner, repo string, cr CheckRun) (bool, error) {
	token, ok, err := c.RepoInstallationToken(ctx, owner, repo)
	if err != nil || !ok {
		return false, err
	}
	body := struct {
		CheckRun
		Status string `json:"status"`
	}{CheckRun: cr, Status: "completed"}
	method := http.MethodPost
	u := fmt.Sprintf("%s/repos/%s/%s/check-runs", c.baseURL, owner, repo)
	if id := c.openCheckRun(ctx, token, owner, repo, cr); id != 0 {
		method = http.MethodPatch
		u = fmt.Sprintf("%s/%d", u, id)
	}
	if err := c.doBody(ctx, method, u, token, body, nil); err != nil {
		return false, err
	}
	return true, nil
}

// openCheckRun finds the id of the unfinished run StartCheckRun left for cr, or 0.
func (c *Client) openCheckRun(ctx context.Context, token, owner, repo string, cr CheckRun) int64 {
	if cr.ExternalID == "" {
		return 0
	}
	var out struct {
		CheckRuns []struct {
			ID         int64  `json:"id"`
			ExternalID string `json:"external_id"`
			Status     string `json:"status"`
		} `json:"check_runs"`
	}
	u := fmt.Sprintf("%s/repos/%s/%s/commits/%s/check-runs?check_name=%s&filter=all&per_page=100",
		c.baseURL, owner, repo, url.PathEscape(cr.HeadSHA), url.QueryEscape(cr.Name))
	if err := c.do(ctx, http.MethodGet, u, token, &out); err != nil {
		return 0
	}
	for _, r := range out.CheckRuns {
		if r.ExternalID == cr.ExternalID && r.Status != "completed" {
			return r.ID
		}
	}
	return 0
}

// TagCommit peels an annotated tag object to the commit it names, via
// GET /repos/{owner}/{repo}/git/tags/{sha} with that repo's installation token.
// A tag push delivers the tag object's sha, and an endpoint that wants a commit
// refuses it: commits/{sha} answers 422 "No commit found for SHA", and the
// check-runs POST refuses it the same way.
//
// ok is false with a nil error when sha is not a tag object, which GitHub answers
// 404. That is a lightweight tag, whose ref points straight at a commit, so the
// caller's sha needs no peeling. It is also false when the App is not installed on
// the repo, which is RepoInstallationToken's answer to a 404.
func (c *Client) TagCommit(ctx context.Context, owner, repo, sha string) (commit string, ok bool, err error) {
	token, ok, err := c.RepoInstallationToken(ctx, owner, repo)
	if err != nil || !ok {
		return "", false, err
	}
	var out struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	url := fmt.Sprintf("%s/repos/%s/%s/git/tags/%s", c.baseURL, owner, repo, sha)
	if err := c.do(ctx, http.MethodGet, url, token, &out); err != nil {
		if statusOf(err) == http.StatusNotFound {
			return "", false, nil
		}
		return "", false, err
	}
	if out.Object.SHA == "" {
		return "", false, nil
	}
	return out.Object.SHA, true, nil
}
