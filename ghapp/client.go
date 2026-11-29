package ghapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// InstallationToken returns a valid installation access token for the given
// installation, minting a fresh one via POST /app/installations/{id}/access_tokens
// (authenticated with the App JWT) and caching it until shortly before it
// expires. Concurrent callers may occasionally mint twice; both tokens are
// valid, so last-write-wins on the cache is harmless.
func (c *Client) InstallationToken(ctx context.Context, installationID int64) (string, error) {
	c.mu.Lock()
	if t, ok := c.tokens[installationID]; ok && c.now().Before(t.expires.Add(-tokenRefreshWindow)) {
		c.mu.Unlock()
		return t.token, nil
	}
	c.mu.Unlock()

	appJWT, err := c.appJWT(c.now())
	if err != nil {
		return "", err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	url := fmt.Sprintf("%s/app/installations/%d/access_tokens", c.baseURL, installationID)
	if err := c.do(ctx, http.MethodPost, url, appJWT, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", fmt.Errorf("ghapp: empty installation token for installation %d", installationID)
	}

	c.mu.Lock()
	c.tokens[installationID] = installToken{token: out.Token, expires: out.ExpiresAt}
	c.mu.Unlock()
	return out.Token, nil
}

// Installations lists every account the App is installed on, via
// GET /app/installations (authenticated with the App JWT). Results are
// paginated at 100/page, the same way Repositories is.
// Paging matters: this call is the whole width of the repo list, so stopping
// after one page would report the first hundred accounts as the App's whole
// reach, with nothing in the answer saying the list was cut.
func (c *Client) Installations(ctx context.Context) ([]Installation, error) {
	appJWT, err := c.appJWT(c.now())
	if err != nil {
		return nil, err
	}
	const perPage = 100
	out := []Installation{}
	for page := 1; ; page++ {
		var raw []struct {
			ID      int64 `json:"id"`
			Account struct {
				Login string `json:"login"`
			} `json:"account"`
		}
		url := fmt.Sprintf("%s/app/installations?per_page=%d&page=%d", c.baseURL, perPage, page)
		if err := c.do(ctx, http.MethodGet, url, appJWT, &raw); err != nil {
			return nil, err
		}
		for _, r := range raw {
			out = append(out, Installation{ID: r.ID, Account: r.Account.Login})
		}
		if len(raw) < perPage {
			break
		}
	}
	return out, nil
}

// InstallURL returns the URL that starts the install flow for this App: GET /app's
// html_url with /installations/new on the end. It is the one link that works for
// both kinds of visitor, because an account that already has the App installed
// lands on its configure page instead of a fresh install page.
//
// It is read from GitHub instead of configured, since a further env var would
// have to be right before anybody could claim anything, and the App JWT that
// answers this is already required for everything else here. The answer is fixed
// for the life of the App, so it is cached for the process.
func (c *Client) InstallURL(ctx context.Context) (string, error) {
	c.mu.Lock()
	cached := c.installURL
	c.mu.Unlock()
	if cached != "" {
		return cached, nil
	}

	appJWT, err := c.appJWT(c.now())
	if err != nil {
		return "", err
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	if err := c.do(ctx, http.MethodGet, c.baseURL+"/app", appJWT, &out); err != nil {
		return "", err
	}
	if out.HTMLURL == "" {
		return "", errors.New("ghapp: GET /app returned no html_url")
	}
	url := strings.TrimRight(out.HTMLURL, "/") + "/installations/new"

	c.mu.Lock()
	c.installURL = url
	c.mu.Unlock()
	return url, nil
}

// Repositories lists every repository the given installation can access, as
// owner/name, via GET /installation/repositories (authenticated with that
// installation's token). Results are paginated at 100/page.
func (c *Client) Repositories(ctx context.Context, installationID int64) ([]Repo, error) {
	token, err := c.InstallationToken(ctx, installationID)
	if err != nil {
		return nil, err
	}
	const perPage = 100
	var repos []Repo
	for page := 1; ; page++ {
		var out struct {
			TotalCount   int `json:"total_count"`
			Repositories []struct {
				Name  string `json:"name"`
				Owner struct {
					Login string `json:"login"`
				} `json:"owner"`
				DefaultBranch string `json:"default_branch"`
			} `json:"repositories"`
		}
		url := fmt.Sprintf("%s/installation/repositories?per_page=%d&page=%d", c.baseURL, perPage, page)
		if err := c.do(ctx, http.MethodGet, url, token, &out); err != nil {
			return nil, err
		}
		for _, r := range out.Repositories {
			repos = append(repos, Repo{Owner: r.Owner.Login, Name: r.Name, DefaultBranch: r.DefaultBranch})
		}
		if len(out.Repositories) < perPage {
			break
		}
	}
	return repos, nil
}

// UnreachableInstallation is one installation the fan-out asked about and could
// not read. Account is the login GET /app/installations already handed back, so
// there is always a name to report; Status is what GitHub answered with, which
// is what separates an App somebody uninstalled from a refusal worth waiting out.
//
// Status is zero when the caller's deadline arrived instead of an answer. GitHub
// said nothing about that installation because nobody got as far as asking it, so
// there is no status to carry, and a caller that runs the zero through its status
// classification tells somebody to wait out a rate limit that was never spent.
type UnreachableInstallation struct {
	Account string
	Status  int
}

// RepoFanoutConcurrency is how many accounts this process reads from GitHub at
// once. It is a property of the process, not of a request: ten goroutines a load
// is nothing, and ten times however many browsers are open is the number that
// has to be survivable, so the slots below are package-level and every repo-list
// load in the process draws from the same pool.
//
// The floor is api's maxClaimedInstallations. A team at the cap must be one round
// trip, or the concurrent fan-out makes the load no faster, so anything under ten
// brings back the serial walk in a smaller form. The assertion lives in api, since
// the cap does and ghapp cannot import it.
//
// The ceiling is GitHub's secondary rate limit, which allows no more than 100
// concurrent requests. GitHub does not say whether the counter hangs off the App or
// the installation, so the number is sized for the pessimistic reading, where every
// account in the process shares the hundred. Sixteen is a sixth of it. The local
// cost is small: one 202 KB repository page decodes in 1.08 ms against a 585 ms
// wait, so sixteen slots is about 3% of one core and 3.2 MB of body in flight.
//
// It lives here, not in api, because both fan-outs are ghapp calls and one pool
// serves both.
const RepoFanoutConcurrency = 16

// RepoFanoutSlots is that number as the thing a load takes one of per account.
// A var only so a test can narrow it.
var RepoFanoutSlots = make(chan struct{}, RepoFanoutConcurrency)

// AcquireRepoSlot takes one of the process's slots, or reports that the deadline got
// here first. The check in front of the select is needed because a select whose two
// cases are both ready picks at random, and the deadline having fired is not a
// coin toss.
func AcquireRepoSlot(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case RepoFanoutSlots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// ReleaseRepoSlot hands one back.
func ReleaseRepoSlot() { <-RepoFanoutSlots }

// LogRepoFanoutDeadline puts one line in the process's log for a repo-list load
// that came back short because its deadline arrived. branch is which fan-out
// ran, asked is the accounts it set out to read, answered is the accounts that
// handed back a repository page, and unread is the accounts nobody got an answer
// about.
//
// It is one function for both branches so they cannot come to word the same
// failure differently, and it is here because ghapp is the package both of them
// can see. Nothing is logged when the deadline did not cut anything, so a line in
// the log is the event, not a heartbeat to grep through.
func LogRepoFanoutDeadline(branch string, asked, answered, unread int) {
	if unread == 0 {
		return
	}
	log.Printf("git repos: the %s fan-out ran out of time with %d of %d accounts unread, %d answered",
		branch, unread, asked, answered)
}

// installationRead is one installation's answer, kept by position so the answer
// does not depend on what finished first.
//
// timedOut is ctx.Err() read the moment this installation's call came back,
// which is the only moment it means anything: after the join the context is done
// for everybody, including the installation GitHub refused in the first second.
type installationRead struct {
	repos    []Repo
	err      error
	timedOut bool
}

// readInstallations asks GitHub about every installation, at most
// RepoFanoutConcurrency of them at a time, and answers by position.
//
// The slots are taken here, in the order GET /app/installations named the
// accounts, instead of by the goroutines competing for them. That makes the
// installations a saturated pool did not get to a suffix of that order, not
// whichever goroutines the runtime happened to run, and a goroutine starts only
// once there is a slot for it to use. The order itself is GitHub's, unlike the
// claimed branch where it is the team's claim order.
//
// The installations left over when the deadline beats the queue are still named,
// since the answer is repositories plus named accounts adding up to the accounts
// there are.
func (c *Client) readInstallations(ctx context.Context, insts []Installation) []installationRead {
	reads := make([]installationRead, len(insts))
	var wg sync.WaitGroup
	started := 0
	for ; started < len(insts); started++ {
		if !AcquireRepoSlot(ctx) {
			break
		}
		n := started
		wg.Add(1)
		go func() {
			defer wg.Done()
			repos, err := c.Repositories(ctx, insts[n].ID)
			ReleaseRepoSlot()
			reads[n] = installationRead{repos: repos, err: err, timedOut: ctx.Err() != nil}
		}()
	}
	wg.Wait()
	for n := started; n < len(insts); n++ {
		reads[n] = installationRead{err: ctx.Err(), timedOut: true}
	}
	return reads
}

// AccessibleRepos lists every repository the App can access across all of its
// installations, as owner/name, deduplicated (a repo reachable through more than
// one installation appears once). It is the single call the repo-enumeration API
// makes: Installations() first, then Repositories() for each of them, at most
// RepoFanoutConcurrency of those at a time. Returns an empty slice (not an error)
// when the App has no installations.
//
// The installations are asked at once instead of one after another, so the whole
// repo list takes one round trip instead of one per account. What the deadline
// cuts is the accounts nobody reached, not the tail of a queue, and they come
// back named either way.
//
// One installation refusing is that installation's answer and not the App's: it
// is named in unreachable, on InstallationFault's rule, and the installations
// that answered keep their repositories. A failure that rule calls everybody's
// is still an error for everybody, since it would answer the same for the next
// installation in the walk.
//
// ctx expiring mid-walk lands the same way, with a zero Status: the installations
// already read keep their repositories and the rest are named. A caller that
// bounds the whole walk needs that, since a deadline is the one failure certain to
// arrive after some installations have answered, and returning the error throws
// every one of them away.
//
// The enumerating call is outside both rules whatever it fails with. A
// GET /app/installations that fails names no installation to attribute it to and
// leaves no repositories to keep, so there is nothing a partial answer could be
// made of, and that is as true of the deadline as of a status: a walk that never
// started is not an App that reaches nothing.
func (c *Client) AccessibleRepos(ctx context.Context) ([]Repo, []UnreachableInstallation, error) {
	insts, err := c.Installations(ctx)
	if err != nil {
		return nil, nil, err
	}
	reads := c.readInstallations(ctx, insts)
	seen := map[string]bool{}
	out := []Repo{}
	unreachable := []UnreachableInstallation{}
	unread := 0
	for i, inst := range insts {
		if reads[i].err != nil {
			// Only the read itself can tell a refusal that beat the deadline from one that did not.
			u := UnreachableInstallation{Account: inst.Account}
			if reads[i].timedOut {
				unread++
			} else {
				status, scoped := InstallationFault(reads[i].err)
				if !scoped {
					return nil, nil, reads[i].err
				}
				u.Status = status
			}
			unreachable = append(unreachable, u)
			continue
		}
		for _, r := range reads[i].repos {
			if seen[r.FullName()] {
				continue
			}
			seen[r.FullName()] = true
			out = append(out, r)
		}
	}
	LogRepoFanoutDeadline("auth-off", len(insts), len(insts)-len(unreachable), unread)
	return out, unreachable, nil
}

// RepoInstallationToken mints an installation access token scoped to owner/name,
// resolving that repo's installation via GET /repos/{owner}/{repo}/installation
// (App JWT). ok is false when the App is not installed on the repo (GitHub 404),
// so the caller can fall back to a user PAT; any other failure returns err.
// This is the credential source for Publish-via-app: the user never pastes a
// PAT for a repo the App can already reach.
func (c *Client) RepoInstallationToken(ctx context.Context, owner, name string) (token string, ok bool, err error) {
	appJWT, err := c.appJWT(c.now())
	if err != nil {
		return "", false, err
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	url := fmt.Sprintf("%s/repos/%s/%s/installation", c.baseURL, owner, name)
	if err := c.do(ctx, http.MethodGet, url, appJWT, &inst); err != nil {
		if statusOf(err) == http.StatusNotFound {
			return "", false, nil // App not installed on this repo: fall back to PAT
		}
		return "", false, err
	}
	tok, err := c.InstallationToken(ctx, inst.ID)
	if err != nil {
		return "", false, err
	}
	return tok, true, nil
}

// apiError carries a failed GitHub response's status so callers (e.g.
// RepoInstallationToken) can distinguish a 404 from other failures without
// parsing the message. Its Error() string is unchanged from the plain fmt form.
type apiError struct {
	method, url, status, body string
	statusCode                int
}

func (e *apiError) Error() string {
	return fmt.Sprintf("ghapp: %s %s: %s: %s", e.method, e.url, e.status, e.body)
}

// ErrNotFound matches, through errors.Is, any GitHub 404: a file, branch or repo that isn't there.
var ErrNotFound = errors.New("ghapp: not found")

func (e *apiError) Is(target error) bool {
	return target == ErrNotFound && e.statusCode == http.StatusNotFound
}

// InstallationFault reports whether err is GitHub's verdict on one installation
// rather than on dagweave, and the status it said so with. A 404 is the App no
// longer being installed on that account; a 403 or a 429 is that installation
// suspended or its own rate limit spent, which the installation owns because the
// primary budget hangs off the installation and not off the App.
//
// Everything else is false, because everything else would answer the same for
// every other installation: a transport error carries no status at all, a 5xx is
// GitHub, and a 401 on the token mint is our own App JWT being rejected. Calling
// that one account's problem is how a dead private key comes to look like nine
// healthy accounts and one broken one.
func InstallationFault(err error) (status int, ok bool) {
	switch st := statusOf(err); st {
	case http.StatusNotFound, http.StatusForbidden, http.StatusTooManyRequests:
		return st, true
	default:
		return 0, false
	}
}

// statusOf returns the HTTP status carried by an apiError, or 0 for any other error.
func statusOf(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.statusCode
	}
	return 0
}

// do issues an authenticated request to GitHub and decodes a JSON response into
// out (skip decoding when out is nil). bearer is either an App JWT or an
// installation token depending on the endpoint. Non-2xx is an *apiError; the
// bearer value never appears in the error.
func (c *Client) do(ctx context.Context, method, url, bearer string, out any) error {
	return c.doBody(ctx, method, url, bearer, nil, out)
}

// doBody is do with a JSON request body. Every endpoint here reads, so do keeps
// its bodyless signature and only the check-run POST reaches for this.
func (c *Client) doBody(ctx context.Context, method, url, bearer string, body, out any) error {
	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, payload)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &apiError{method: method, url: url, status: resp.Status, statusCode: resp.StatusCode, body: string(body)}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
