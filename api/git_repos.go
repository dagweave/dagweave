package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/ghapp"
)

// gitAppTokenSource mints an installation access token scoped to a specific repo,
// or reports the repo is not App-accessible (ok=false). *ghapp.Client satisfies
// it in production; a test double injects fixed behaviour. It is the seam the
// publish handler prefers over a user's PAT.
type gitAppTokenSource interface {
	RepoInstallationToken(ctx context.Context, owner, name string) (token string, ok bool, err error)
}

// gitAppTokenSource returns the App install-token source, or nil when the GitHub
// App is unconfigured. It prefers the test-injected source, then the real client,
// returning an untyped nil so callers avoid the typed-nil interface trap.
func (s *Server) gitAppTokenSource() gitAppTokenSource {
	if s.githubAppToken != nil {
		return s.githubAppToken
	}
	if s.GitHubApp != nil {
		return s.GitHubApp
	}
	return nil
}

// splitOwnerRepo splits an "owner/name" full name into its parts, erroring on any
// other shape so the App path only engages for a well-formed repo.
func splitOwnerRepo(full string) (owner, name string, err error) {
	parts := strings.SplitN(strings.TrimSpace(full), "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", errors.New(`repo must be "owner/name"`)
	}
	return parts[0], parts[1], nil
}

// gitInstallURLSource answers "where do I send somebody to install the App, or to
// reconfigure the installation they already have?". *ghapp.Client satisfies it in
// production by asking GitHub; a test double injects a fixed URL.
type gitInstallURLSource interface {
	InstallURL(ctx context.Context) (string, error)
}

// gitInstallURLSource returns the install-link source, or nil when the GitHub App
// is unconfigured. Prefers the test seam, then the real client, returning an
// untyped nil so callers avoid the typed-nil interface trap.
func (s *Server) gitInstallURLSource() gitInstallURLSource {
	if s.githubInstallURL != nil {
		return s.githubInstallURL
	}
	if s.GitHubApp != nil {
		return s.GitHubApp
	}
	return nil
}

// gitStatusView is GET /api/git/status. It tells three states apart: no App
// configured, an App this team has claimed no installation of, and an App with a
// claimed installation behind it.
//
// accounts is the account logins this team has claimed, so the modal can name them
// and not just count them. installUrl is where the claim journey starts.
//
// canConnect is whether that journey can be finished, which is a different
// question from claimable: the App's user-to-server credentials may be unset. It
// is not folded into claimable, because a browser told only "not claimable" cannot
// tell a single-team deployment, where connecting is meaningless, from a
// half-configured one, where it is the whole problem.
type gitStatusView struct {
	Configured bool     `json:"configured"`
	Claimable  bool     `json:"claimable"`
	CanConnect bool     `json:"canConnect"`
	Accounts   []string `json:"accounts"`
	// Each account's installation id, so the settings screen can disconnect one.
	Installations []gitInstallationView `json:"installations"`
	InstallURL    string                `json:"installUrl,omitempty"`
}

type gitInstallationView struct {
	ID      int64  `json:"id"`
	Account string `json:"account"`
}

// gitStatus serves GET /api/git/status: whether the dagweave GitHub App is
// configured here, and whether this team has an installation of it.
// An unconfigured App, a store that will not answer and a GitHub that will not
// answer all degrade to an empty field, never an error. This is the endpoint a
// half-configured deployment gets diagnosed through, so it has to reply.
//
// Claimable is false on a single-team deployment: with one team there is nobody
// for an installation to belong to, and its github triggers keep firing.
func (s *Server) gitStatus(w http.ResponseWriter, r *http.Request) {
	view := gitStatusView{
		Configured:    s.gitRepoSource() != nil,
		Claimable:     s.multiTenant() && s.Installations != nil,
		CanConnect:    s.claimsCanFinish(),
		Accounts:      []string{},
		Installations: []gitInstallationView{},
	}
	if s.Installations != nil {
		if insts, err := s.Installations.GitHubInstallationsForOwner(s.ownerID(r)); err == nil {
			for _, inst := range insts {
				view.Accounts = append(view.Accounts, inst.AccountLogin)
				view.Installations = append(view.Installations, gitInstallationView{ID: inst.ID, Account: inst.AccountLogin})
			}
		}
	}
	// Only the teams that might act on it pay for the round trip to GitHub, and a link to a journey that dead-ends is not one.
	if view.Claimable && view.CanConnect {
		if src := s.gitInstallURLSource(); src != nil {
			if url, err := src.InstallURL(r.Context()); err == nil {
				view.InstallURL = url
			}
		}
	}
	writeJSON(w, http.StatusOK, view)
}

// githubRepoSource enumerates repositories the dagweave GitHub App can reach:
// AccessibleRepos across every installation, Repositories within one.
// *ghapp.Client satisfies it in production; a test double injects a fixed set.
// Only the single-team (auth-off) path may use AccessibleRepos: with auth on,
// every other installation belongs to somebody else.
type githubRepoSource interface {
	AccessibleRepos(ctx context.Context) ([]ghapp.Repo, []ghapp.UnreachableInstallation, error)
	Repositories(ctx context.Context, installationID int64) ([]ghapp.Repo, error)
}

// gitRepoView is one row of GET /api/git/repos: the shape the (later) Publish
// repo dropdown consumes. defaultBranch is omitted when GitHub did not report one.
type gitRepoView struct {
	Owner         string `json:"owner"`
	Name          string `json:"name"`
	FullName      string `json:"fullName"`
	DefaultBranch string `json:"defaultBranch,omitempty"`
}

// The three things said about an account we cannot read, two of them by GitHub
// and one by our own clock. They are separate because the reader does something
// different about each: an uninstalled App is fixed by reconnecting the account,
// a refusal is fixed by waiting, and an account the deadline arrived before was
// never asked anything.
const (
	reasonAccountUninstalled = "uninstalled"
	reasonAccountRefused     = "refused"
	reasonAccountTimedOut    = "timeout"
)

// repoFanoutPerAccount is what one connected account may cost inside a repo-list
// load. 1.8 s is twice the 0.877 s a cold account measured (the token mint plus
// the repository page), and the doubling is the margin for a slower network path.
const repoFanoutPerAccount = 1800 * time.Millisecond

// repoFanoutTimeout bounds the fan-out over a team's claimed accounts: cap times
// budget, so that moving the cap moves the deadline with it. 18 s clears a healthy
// load at the cap with nearly twice the measured worst case to spare, answers
// inside a typical load balancer's 50 s idle timeout so the caller gets our partial
// list and not its 504, and is under ghapp's 30 s per-call timeout, so it binds
// at one connected account and not only at ten.
//
// It is a width times a price, and it may only be spent where a width of ours is
// what is being walked. That is the multi-team branch and nothing else: the cap
// bounds the rows the store hands back, so the arithmetic is about the load in
// front of it.
//
// The accounts are read concurrently, so the product is no longer what the load
// costs, but it still bounds something. Ten accounts at once is one round trip; one
// account paging at a hundred repositories a page is ten round trips in a row and
// is unbounded on its own. So 18 s is about 28 pages of the deepest installation
// and not ten accounts in a queue, and it still moves with the cap.
// A var only so a test can sit through it.
var repoFanoutTimeout = maxClaimedInstallations * repoFanoutPerAccount

// repoFanoutCeiling bounds the fan-out over whatever GET /app/installations
// returns, which is the auth-off branch and the one place a load's width is not
// ours. There is no account count to multiply here: the cap governs claimed rows
// and that branch claims none, so the number of accounts is GitHub's, arrives with
// the walk's own first call, and can reach a hundred before the enumerating call
// stops asking. A budget derived from that is a budget the input decides, so this
// one is derived from what we are willing to spend instead.
//
// 25 s, from the two things above the loop that will act on their own if it takes
// longer. It is five seconds under ghapp's 30 s per-call timeout, so a first
// account that hangs is cut by this and named in unreachable and does not come
// back statusless and take the whole list down with it; and it is half the
// balancer's 50 s idle window, so the caller gets our partial list and not its
// 504. Whatever GitHub names, the connection is held for 25 seconds and not for
// as long as the accounts add up to.
// A var only so a test can sit through it.
var repoFanoutCeiling = 25 * time.Second

// reasonForStatus turns what GitHub answered about one account into what the
// reader can do about it. Both fan-outs go through here so a single-team
// deployment and a multi-team one cannot word the same failure differently.
func reasonForStatus(status int) string {
	if status == http.StatusNotFound {
		return reasonAccountUninstalled
	}
	return reasonAccountRefused
}

// unreachableAccount is one connected account the fan-out could not read, always
// named from something that answered: our own installation rows with auth on,
// GET /app/installations with auth off. It rides beside the repositories that
// did answer so that four screens can say which account is missing instead of
// presenting a short list as the whole set.
type unreachableAccount struct {
	Account string `json:"account"`
	Reason  string `json:"reason"`
}

// gitRepoListView is GET /api/git/repos. It is an object and not a bare array
// because a list one account short and a list nobody is missing from are different
// answers, and an array has nowhere to say which this is.
type gitRepoListView struct {
	Repos       []gitRepoView        `json:"repos"`
	Unreachable []unreachableAccount `json:"unreachable"`
}

// gitRepoSource returns the App-repo enumerator, or nil when the GitHub App is
// unconfigured. It prefers the test-injected source, then the real client;
// returning an untyped nil (never a typed-nil *ghapp.Client) so callers can
// nil-check without a typed-nil interface trap.
func (s *Server) gitRepoSource() githubRepoSource {
	if s.githubRepos != nil {
		return s.githubRepos
	}
	if s.GitHubApp != nil {
		return s.GitHubApp
	}
	return nil
}

// listGitRepos serves GET /api/git/repos: the repositories the caller may publish
// to. It (a) enumerates the repos reachable through the caller's own claimed
// installations (empty when the App is unconfigured, never a 500), then (b) when
// RBAC is enabled, keeps only the ones the caller may write to (repo:write),
// honouring both coarse team roles and explicit per-repo grants. RBAC off returns
// that list unfiltered.
//
// An account that did not answer is named in unreachable and not dropped.
// The 500 is kept for the failures that are ours or GitHub's whole: those really
// do mean nothing is known, and a browser that renders them as an empty list is
// telling the user a fact about their GitHub that nobody established.
func (s *Server) listGitRepos(w http.ResponseWriter, r *http.Request) {
	repos, unreachable, err := s.callerRepos(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	if s.Authz != nil {
		filtered, err := s.writableRepos(r, repos)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		repos = filtered
	}

	view := gitRepoListView{
		Repos:       make([]gitRepoView, 0, len(repos)),
		Unreachable: unreachable,
	}
	if view.Unreachable == nil {
		view.Unreachable = []unreachableAccount{}
	}
	for _, rp := range repos {
		view.Repos = append(view.Repos, gitRepoView{
			Owner:         rp.Owner,
			Name:          rp.Name,
			FullName:      rp.FullName(),
			DefaultBranch: rp.DefaultBranch,
		})
	}
	writeJSON(w, http.StatusOK, view)
}

// callerRepos enumerates the repositories the caller may bind to: the union of
// what the GitHub App can reach through the installations the caller's team has
// claimed. Computing it in one place keeps the repo dropdown and the
// github-trigger gate from disagreeing about the set.
//
// A single-team deployment takes the App's whole reach, since there is nobody
// else for a repo to belong to. Everywhere else an unclaimed installation
// contributes nothing to anyone, so a team that has claimed none sees none.
//
// One account failing is that account's answer and not the team's: it is named
// in unreachable and the ones that answered are kept, because a suspended or
// uninstalled account is a fact about it alone. A failure that is ours or
// GitHub's whole (ghapp.InstallationFault says which) is still an error for
// everybody, since degrading past a rejected App JWT would report an outage as
// a user with no repositories. Both branches follow that rule.
//
// Both branches ask their accounts at once, at most ghapp.RepoFanoutConcurrency
// of them across the whole process, so a team at the cap pays one round trip and
// not ten. It also settles which account a deadline drops. The bound is never
// below the cap, so every claimed account is asked on every load, and nothing
// falls off for sitting last in an arbitrary ordering. What falls off is an
// account that did not answer.
//
// The auth-off half of that is inside ghapp.AccessibleRepos and shares the one
// pool, since the two branches never run in the same deployment and a second
// pool would bound a branch and not the process.
//
// Each branch runs under a deadline of its own, and they are different numbers
// because only one of them is walking a width we set. ghapp's timeout is per call
// and bounds neither the loop nor one lap of it (an installation paging at a
// hundred repositories a page is unbounded on its own), so the loop needs its own
// either way. An account the deadline arrives before is named in unreachable like
// any other account we could not read.
//
// With auth on the accounts are the rows the team claimed and the cap bounds how
// many there can be, so repoFanoutTimeout is ten of them at the measured price.
// With auth off nothing of ours bounds them, so what applies is repoFanoutCeiling:
// how long the load may hold a connection, which has an answer whatever GitHub
// returns.
//
// Both branches survive the deadline too. The single-team one gets there through
// ghapp, which keeps the installations it read and hands back a zero status for
// the ones the clock beat, because by the time the walk has returned every
// account looks timed out from here. What still fails whole there is
// GET /app/installations: a walk that never started knows of no accounts, and
// serving that as nobody-is-missing is a worse lie than the 500.
//
// A load either deadline cut leaves a line in the process log naming the branch
// and the count, because everything else it leaves is a sentence in somebody's
// browser and an auth-off deployment has nobody for that browser to tell. The
// auth-off branch writes its own from inside ghapp, where the account count is.
func (s *Server) callerRepos(r *http.Request) ([]ghapp.Repo, []unreachableAccount, error) {
	src := s.gitRepoSource()
	if src == nil {
		return nil, nil, nil
	}
	if !s.multiTenant() {
		ctx, cancel := context.WithTimeout(r.Context(), repoFanoutCeiling)
		defer cancel()
		repos, unreached, err := src.AccessibleRepos(ctx)
		if err != nil {
			return nil, nil, err
		}
		unreachable := make([]unreachableAccount, 0, len(unreached))
		for _, u := range unreached {
			// A status is the proof GitHub answered; by now ctx is done for everybody.
			reason := reasonAccountTimedOut
			if u.Status != 0 {
				reason = reasonForStatus(u.Status)
			}
			unreachable = append(unreachable, unreachableAccount{Account: u.Account, Reason: reason})
		}
		return repos, unreachable, nil
	}
	if s.Installations == nil {
		return nil, nil, nil
	}
	insts, err := s.Installations.GitHubInstallationsForOwner(s.ownerID(r))
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), repoFanoutTimeout)
	defer cancel()
	ids := make([]int64, len(insts))
	for i, inst := range insts {
		ids[i] = inst.ID
	}
	reads := readAccounts(ctx, src, ids)
	seen := map[string]bool{}
	out := []ghapp.Repo{}
	unreachable := []unreachableAccount{}
	unread := 0
	for i, inst := range insts {
		if reads[i].err != nil {
			reason := reasonAccountTimedOut
			if reads[i].timedOut {
				unread++
			} else {
				status, scoped := ghapp.InstallationFault(reads[i].err)
				if !scoped {
					return nil, nil, reads[i].err
				}
				reason = reasonForStatus(status)
			}
			unreachable = append(unreachable, unreachableAccount{Account: inst.AccountLogin, Reason: reason})
			continue
		}
		for _, rp := range reads[i].repos {
			if seen[rp.FullName()] {
				continue
			}
			seen[rp.FullName()] = true
			out = append(out, rp)
		}
	}
	ghapp.LogRepoFanoutDeadline("claimed", len(insts), len(insts)-len(unreachable), unread)
	return out, unreachable, nil
}

// accountRead is one connected account's answer, kept by position so the answer
// does not depend on what finished first.
//
// timedOut is ctx.Err() read the moment this account's call came back, which is
// the only moment it means anything: after the join the context is done for
// everybody, including the account GitHub refused in the first second, so a
// reduce that consults the clock calls a suspension a timeout and sends somebody
// to wait one out. ghapp's walk makes the same split for the same reason.
type accountRead struct {
	repos    []ghapp.Repo
	err      error
	timedOut bool
}

// readAccounts asks GitHub about every installation, at most
// ghapp.RepoFanoutConcurrency of them at a time, and answers by position. The
// pool is ghapp's because the other fan-out is inside ghapp, and one pool between
// them is what makes the limit the process's and not a branch's.
//
// The slots are taken here, in the order the accounts came in, and not by the
// goroutines competing for them. That makes the accounts a saturated process did
// not get to a suffix of that order and not whichever goroutines the runtime
// happened to run, and it is why a goroutine is started only once there is a slot
// for it to use.
//
// The accounts left over when the deadline beats the queue are still named, since
// the answer is repositories plus named accounts adding up to the accounts there
// are.
func readAccounts(ctx context.Context, src githubRepoSource, ids []int64) []accountRead {
	reads := make([]accountRead, len(ids))
	var wg sync.WaitGroup
	started := 0
	for ; started < len(ids); started++ {
		if !ghapp.AcquireRepoSlot(ctx) {
			break
		}
		n := started
		wg.Add(1)
		go func() {
			defer wg.Done()
			repos, err := src.Repositories(ctx, ids[n])
			ghapp.ReleaseRepoSlot()
			reads[n] = accountRead{repos: repos, err: err, timedOut: ctx.Err() != nil}
		}()
	}
	wg.Wait()
	for n := started; n < len(ids); n++ {
		reads[n] = accountRead{err: ctx.Err(), timedOut: true}
	}
	return reads
}

// writableRepos filters repos to those the request's subject may publish to,
// asking the checker Can(subject, repo:write, {repo, "owner/name"}) per repo.
// Can is used and not ListObjects because the App-accessible repos are
// GitHub state, not rows in the tuple store: a coarse team editor holds no
// explicit repo tuple yet must still see the team's repos, and Can folds the
// coarse-role path and the explicit-grant path into one decision. Only reached
// when RBAC is enabled (s.Authz != nil).
func (s *Server) writableRepos(r *http.Request, repos []ghapp.Repo) ([]ghapp.Repo, error) {
	sub := authz.Subject{}
	if u, ok := userFromContext(r.Context()); ok {
		sub.UserID = u.ID
	}
	out := make([]ghapp.Repo, 0, len(repos))
	for _, rp := range repos {
		ok, err := s.Authz.Can(r.Context(), sub, authz.ActionRepoWrite, authz.Object{Type: "repo", ID: rp.FullName()})
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, rp)
		}
	}
	return out, nil
}
