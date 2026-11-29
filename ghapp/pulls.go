// What the update watch reads through the App: open pull requests, whether a
// commit has been checked yet, and when a branch last moved. All three are
// installation-scoped, so each mints that repository's own token the way
// CompleteCheckRun does. Read-only, and nothing here writes to GitHub.
package ghapp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// PullRequest is one open pull request, as the watch needs to judge it.
type PullRequest struct {
	Number    int
	Title     string
	URL       string
	Author    string
	AuthorBot bool
	Draft     bool
	CreatedAt time.Time
	UpdatedAt time.Time
	HeadSHA   string
	BaseRef   string
}

// CheckRunState is one check run on a commit, finished or not.
type CheckRunState struct {
	Name        string
	Status      string
	Conclusion  string
	StartedAt   *time.Time
	CompletedAt *time.Time
	URL         string
}

// Commit is a commit and when it was committed.
type Commit struct {
	SHA         string
	CommittedAt time.Time
}

// OpenPullRequests lists the open pull requests on owner/repo, newest first.
// ok is false with a nil error when the App is not installed on the repo.
func (c *Client) OpenPullRequests(ctx context.Context, owner, repo string) (prs []PullRequest, ok bool, err error) {
	token, ok, err := c.RepoInstallationToken(ctx, owner, repo)
	if err != nil || !ok {
		return nil, false, err
	}
	var out []struct {
		Number    int       `json:"number"`
		Title     string    `json:"title"`
		HTMLURL   string    `json:"html_url"`
		Draft     bool      `json:"draft"`
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
		User      struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"user"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	u := fmt.Sprintf("%s/repos/%s/%s/pulls?state=open&sort=created&direction=desc&per_page=100", c.baseURL, owner, repo)
	if err := c.do(ctx, http.MethodGet, u, token, &out); err != nil {
		return nil, false, err
	}
	for _, p := range out {
		prs = append(prs, PullRequest{
			Number: p.Number, Title: p.Title, URL: p.HTMLURL,
			Author: p.User.Login, AuthorBot: p.User.Type == "Bot", Draft: p.Draft,
			CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
			HeadSHA: p.Head.SHA, BaseRef: p.Base.Ref,
		})
	}
	return prs, true, nil
}

// CheckRunsFor lists the check runs GitHub holds against one commit. An empty
// slice is the answer that matters here: nothing has reported on that commit.
func (c *Client) CheckRunsFor(ctx context.Context, owner, repo, ref string) (runs []CheckRunState, ok bool, err error) {
	token, ok, err := c.RepoInstallationToken(ctx, owner, repo)
	if err != nil || !ok {
		return nil, false, err
	}
	var out struct {
		CheckRuns []struct {
			Name        string     `json:"name"`
			Status      string     `json:"status"`
			Conclusion  string     `json:"conclusion"`
			StartedAt   *time.Time `json:"started_at"`
			CompletedAt *time.Time `json:"completed_at"`
			HTMLURL     string     `json:"html_url"`
		} `json:"check_runs"`
	}
	u := fmt.Sprintf("%s/repos/%s/%s/commits/%s/check-runs?per_page=100", c.baseURL, owner, repo, url.PathEscape(ref))
	if err := c.do(ctx, http.MethodGet, u, token, &out); err != nil {
		return nil, false, err
	}
	runs = []CheckRunState{}
	for _, r := range out.CheckRuns {
		runs = append(runs, CheckRunState{
			Name: r.Name, Status: r.Status, Conclusion: r.Conclusion,
			StartedAt: r.StartedAt, CompletedAt: r.CompletedAt, URL: r.HTMLURL,
		})
	}
	return runs, true, nil
}

// HeadCommit reads a branch's tip. The committer date is used rather than the
// author date, because a rebase keeps the author date of the original work.
func (c *Client) HeadCommit(ctx context.Context, owner, repo, branch string) (commit Commit, ok bool, err error) {
	token, ok, err := c.RepoInstallationToken(ctx, owner, repo)
	if err != nil || !ok {
		return Commit{}, false, err
	}
	var out struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	u := fmt.Sprintf("%s/repos/%s/%s/commits/%s", c.baseURL, owner, repo, url.PathEscape(branch))
	if err := c.do(ctx, http.MethodGet, u, token, &out); err != nil {
		return Commit{}, false, err
	}
	return Commit{SHA: out.SHA, CommittedAt: out.Commit.Committer.Date}, true, nil
}
