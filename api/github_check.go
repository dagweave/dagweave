package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

// checkReportTimeout bounds the whole report: the installation lookup, the token
// mint behind it, a tag delivery's peel and the POST. The connector's status
// stream waits on this, so it is short enough that a slow GitHub delays a status
// batch and does not stall it, and there is no retry behind it.
const checkReportTimeout = 15 * time.Second

// RunCheckReporter posts a finished run's verdict back to the commit that started
// it. Without it a run a GitHub push began would end in a database row and
// nothing else: GitHub fired the webhook and never heard back.
//
// Every dispatch site calls it on store.Run.JustTerminal, so it fires exactly once
// per run however the run ended; a nil reporter turns the feature off. It reports
// on runs the GitHub webhook dispatched and on nothing else, because the repo and
// commit are that delivery's and any other run naming them is guessing.
//
// ReportRunStarted is the other end: an in_progress check the moment a push or
// pull request run is dispatched, which ReportRunCheck then completes. Without it
// a branch whose gate has not answered yet carries no check, and one row that has
// reported beside one that has not looks finished to Renovate.
type RunCheckReporter interface {
	ReportRunStarted(ctx context.Context, run store.Run)
	ReportRunCheck(ctx context.Context, run store.Run)
}

// githubChecks is the default RunCheckReporter. It resolves the commit from the
// run's own parameters and posts one completed check run through the App.
type githubChecks struct {
	app       *ghapp.Client
	workflows notifierWorkflowNamer
	baseURL   string
}

// NewGitHubChecks builds the default check reporter over the App client. workflows
// may be nil, which names the check after the workflow id instead of its name;
// baseURL empty leaves the check without a link back to the run.
func NewGitHubChecks(app *ghapp.Client, workflows notifierWorkflowNamer, baseURL string) *githubChecks {
	return &githubChecks{app: app, workflows: workflows, baseURL: baseURL}
}

// ReportRunCheck posts the run's result to GitHub. It is a no-op for a run the
// GitHub webhook did not dispatch, for a run whose delivery carried no repo or
// commit, and for a phase that is not terminal.
//
// Nothing here can fail the run. Every outcome GitHub can hand back is logged and
// dropped: the App uninstalled, the repo deleted, the private key rotated, GitHub
// itself down. There is one attempt and no queue behind it, because a check run
// is a report on a run that has already finished and a retry an hour later would
// annotate a commit nobody is looking at anymore.
//
// The POST runs on a context detached from the caller's, so a connector stream
// closing the moment its last run finishes cannot cancel the report of it.
func (g *githubChecks) ReportRunCheck(ctx context.Context, run store.Run) {
	if g.app == nil || run.Source != runSourceGitHub {
		return
	}
	owner, repo, sha, event := githubCommitOf(run)
	if owner == "" || repo == "" || sha == "" {
		return
	}
	conclusion, title := checkVerdict(run.Phase)
	if conclusion == "" {
		return
	}

	link := ""
	if g.baseURL != "" {
		link = runLink(g.baseURL, run.ID)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkReportTimeout)
	defer cancel()
	sha = g.headCommit(ctx, run, owner, repo, sha, event)
	cr := ghapp.CheckRun{
		Name:        "dagweave / " + workflowDisplayName(g.workflows, run),
		HeadSHA:     sha,
		Conclusion:  conclusion,
		DetailsURL:  link,
		ExternalID:  run.ID,
		StartedAt:   run.StartedAt,
		CompletedAt: run.FinishedAt,
		Output:      &ghapp.CheckOutput{Title: title, Summary: checkSummary(run, link)},
	}

	posted, err := g.app.CompleteCheckRun(ctx, owner, repo, cr)
	if err != nil {
		log.Printf("[checks] run %s on %s/%s@%s: %v", run.ID, owner, repo, sha, err)
		return
	}
	if !posted {
		log.Printf("[checks] run %s: dagweave is not installed on %s/%s; nothing reported", run.ID, owner, repo)
	}
}

// ReportRunStarted posts an in_progress check for a push or pull_request run the
// GitHub webhook dispatched, under the name ReportRunCheck will complete. A tag
// run gets nothing until it ends, because nothing merges on a tag. Failures are
// logged and dropped for the reasons ReportRunCheck gives.
func (g *githubChecks) ReportRunStarted(ctx context.Context, run store.Run) {
	if g.app == nil || run.Source != runSourceGitHub {
		return
	}
	owner, repo, sha, event := githubCommitOf(run)
	if owner == "" || repo == "" || sha == "" || event == store.GitEventTag {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkReportTimeout)
	defer cancel()
	cr := ghapp.CheckRun{
		Name:       "dagweave / " + workflowDisplayName(g.workflows, run),
		HeadSHA:    sha,
		ExternalID: run.ID,
		StartedAt:  run.StartedAt,
	}
	if g.baseURL != "" {
		cr.DetailsURL = runLink(g.baseURL, run.ID)
	}
	posted, err := g.app.StartCheckRun(ctx, owner, repo, cr)
	if err != nil {
		log.Printf("[checks] start run %s on %s/%s@%s: %v", run.ID, owner, repo, sha, err)
		return
	}
	if !posted {
		log.Printf("[checks] run %s: dagweave is not installed on %s/%s; nothing reported", run.ID, owner, repo)
	}
}

// headCommit resolves the sha the check run has to name. A tag delivery carries
// the annotated tag object's own sha, because that is what GitHub puts in a push
// payload's after, and the check-runs endpoint refuses a tag object with the same
// 422 GET /repos/{owner}/{repo}/commits/{sha} gives.
//
// Nothing else is peeled because nothing else needs it: a branch's after is the
// pushed head and a pull_request's is the PR head. A peel that fails leaves the
// sha as it was, so the check is still attempted and GitHub's answer is logged.
func (g *githubChecks) headCommit(ctx context.Context, run store.Run, owner, repo, sha, event string) string {
	if event != store.GitEventTag {
		return sha
	}
	commit, ok, err := g.app.TagCommit(ctx, owner, repo, sha)
	if err != nil {
		log.Printf("[checks] run %s: peel tag object %s on %s/%s: %v", run.ID, sha, owner, repo, err)
		return sha
	}
	if !ok {
		return sha
	}
	return commit
}

// githubCommitOf reads the repo owner, repo name, commit and event out of the
// run's persisted parameters, which is where the webhook put the delivery's own
// fields. It is the only place the commit can come from: the run row carries no
// repo of its own, and the trigger names a repo without saying which push this was.
func githubCommitOf(run store.Run) (owner, repo, sha, event string) {
	if len(run.Params) == 0 {
		return "", "", "", ""
	}
	var p map[string]string
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return "", "", "", ""
	}
	owner, repo, ok := strings.Cut(p[paramGitHubRepo], "/")
	if !ok {
		return "", "", "", ""
	}
	return owner, repo, p[paramGitHubSha], p[paramGitHubEvent]
}

// checkVerdict maps a terminal run phase onto a GitHub check-run conclusion and
// the line that heads the check's output panel. A phase store does not call
// terminal returns an empty conclusion and reports nothing.
//
// ERROR is action_required and not failure because Argo means something
// different by it: the workflow could not run, so the check is not a verdict on
// the commit and somebody has to go and look at the cluster. neutral and skipped
// would say that too, and both let a required check pass, which is worse than
// either colour of red.
func checkVerdict(phase string) (conclusion, title string) {
	switch {
	case strings.EqualFold(phase, "SUCCEEDED"):
		return "success", "Run succeeded"
	case strings.EqualFold(phase, "FAILED"):
		return "failure", "Run failed"
	case strings.EqualFold(phase, "ERROR"):
		return "action_required", "Run errored before it could finish"
	case strings.EqualFold(phase, store.PhaseSuperseded):
		return "cancelled", "Replaced by a newer push to the branch"
	}
	return "", ""
}

// checkSummary is the body under the verdict: the failing step and message the
// run already denormalised, then the link back. It always ends with a line
// because GitHub refuses an output whose summary is empty.
func checkSummary(run store.Run, link string) string {
	var b strings.Builder
	if run.RootCauseNode != "" {
		fmt.Fprintf(&b, "Failed step: %s\n\n", run.RootCauseNode)
	}
	if msg := failureDetail(run); msg != "" {
		fmt.Fprintf(&b, "%s\n\n", msg)
	}
	if link != "" {
		fmt.Fprintf(&b, "[View the run in Dagweave](%s)\n", link)
		return b.String()
	}
	fmt.Fprintf(&b, "Dagweave run %s\n", run.ID)
	return b.String()
}
