// Renovate raises pull requests, and a dead CI can leave them open with nobody
// hearing. This looks once a
// day and leaves the answer at GET /api/admin/health/updates for an agent to act
// on, pings a dead man's switch so a watch that dies is itself noticed, and mails
// the operator only for what has sat a week or needs a person.
package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

const (
	updateWatchInterval = 24 * time.Hour
	// The three the issue names, and the one that turns a report into an email.
	stalePRAfter     = 72 * time.Hour
	uncheckedPRAfter = 6 * time.Hour
	quietRepoAfter   = 48 * time.Hour
	escalateAfter    = 7 * 24 * time.Hour
	// Far enough back that "never" and "long ago" are told apart.
	updateWatchLookback = 90 * 24 * time.Hour
	updateWatchTimeout  = 5 * time.Minute
	// updateRefreshEvery is the least gap between two reads of GitHub, whoever asked for them.
	updateRefreshEvery  = 5 * time.Minute
	updateWatchPingWait = 10 * time.Second
)

// StuckPR is one pull request that should have landed and has not.
type StuckPR struct {
	Repo         string     `json:"repo"`
	Number       int        `json:"number"`
	Title        string     `json:"title"`
	URL          string     `json:"url"`
	Author       string     `json:"author"`
	OpenedAt     time.Time  `json:"openedAt"`
	HeadSHA      string     `json:"headSHA"`
	HeadPushedAt *time.Time `json:"headPushedAt,omitempty"`
	Hours        int        `json:"hours"`
	Why          string     `json:"why"`
	Checks       []string   `json:"checks,omitempty"`
}

// QuietRepo is a repository of ours that has started no CI run lately.
type QuietRepo struct {
	Repo             string     `json:"repo"`
	LastRunStartedAt *time.Time `json:"lastRunStartedAt,omitempty"`
	Hours            int        `json:"hours"`
	HeadSHA          string     `json:"headSHA,omitempty"`
	HeadCommittedAt  *time.Time `json:"headCommittedAt,omitempty"`
	HeadChecked      bool       `json:"headChecked"`
	Why              string     `json:"why"`
}

// UpdateReport is what GET /api/admin/health/updates answers with.
type UpdateReport struct {
	CheckedAt time.Time `json:"checkedAt"`
	// False when any list below has something in it, or anything could not be read.
	OK                    bool        `json:"ok"`
	ReposRead             int         `json:"reposRead"`
	StalePullRequests     []StuckPR   `json:"stalePullRequests"`
	UncheckedPullRequests []StuckPR   `json:"uncheckedPullRequests"`
	QuietRepos            []QuietRepo `json:"quietRepos"`
	// What could not be read. A watch that read nothing must not look like an all-clear.
	Unreadable []string `json:"unreadable"`
	// The subset already mailed to the operator, by the same key the mail is deduped on.
	Escalated []string `json:"escalated"`
}

// Bad reports whether the report is worth a fail ping rather than a green one.
func (r UpdateReport) Bad() bool { return len(r.Unreadable) > 0 || r.ReposRead == 0 }

// String is the body posted to the dead man's switch, which is where somebody
// looking at a red check finds out what the last run actually saw.
func (r UpdateReport) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "checked %s over %d repo(s)\n", r.CheckedAt.UTC().Format(time.RFC3339), r.ReposRead)
	for _, p := range r.StalePullRequests {
		fmt.Fprintf(&b, "open %dh   %s#%d %s\n", p.Hours, p.Repo, p.Number, p.Why)
	}
	for _, p := range r.UncheckedPullRequests {
		fmt.Fprintf(&b, "unchecked %s#%d %s\n", p.Repo, p.Number, p.Why)
	}
	for _, q := range r.QuietRepos {
		fmt.Fprintf(&b, "quiet     %s %s\n", q.Repo, q.Why)
	}
	for _, u := range r.Unreadable {
		fmt.Fprintf(&b, "UNREAD    %s\n", u)
	}
	if r.OK {
		b.WriteString("nothing is stuck\n")
	}
	return b.String()
}

// updateWatchGitHub is the App surface this reads, named so a test can answer it.
// A nil *ghapp.Client in here is not a nil interface, so the caller hands one over
// only when the App is configured.
type updateWatchGitHub interface {
	AccessibleRepos(ctx context.Context) ([]ghapp.Repo, []ghapp.UnreachableInstallation, error)
	OpenPullRequests(ctx context.Context, owner, repo string) ([]ghapp.PullRequest, bool, error)
	CheckRunsFor(ctx context.Context, owner, repo, ref string) ([]ghapp.CheckRunState, bool, error)
	HeadCommit(ctx context.Context, owner, repo, branch string) (ghapp.Commit, bool, error)
}

// updateWatchMailer is the half of mailer.Mailer this needs.
type updateWatchMailer interface {
	SendOperatorNotice(ctx context.Context, email, replyTo, subject, body string) error
}

// UpdateWatch answers one question a day: are dependency updates still landing?
type UpdateWatch struct {
	GitHub updateWatchGitHub
	// Owners are the GitHub accounts whose repositories are ours. The App also
	// reaches every user who installed it, and their pull requests are
	// not an operator's business, so an empty list watches nothing.
	Owners []string
	// Runs is our own rows. Nil leaves every repo's CI unjudged and not quiet.
	Runs      store.GitHubRunStarts
	Mailer    updateWatchMailer
	To        string
	AdminLink string
	PingURL   string
	HTTP      *http.Client
	Interval  time.Duration
	Now       func() time.Time

	mu   sync.RWMutex
	last UpdateReport
	// asked is when a refresh last started, so a slow or failed one still counts against the limit.
	asked  time.Time
	mailed map[string]bool
}

func (w *UpdateWatch) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// Run checks once at start and then on the interval, because a box that came up
// after a bad night should not wait a day to say so.
func (w *UpdateWatch) Run(ctx context.Context) {
	iv := w.Interval
	if iv <= 0 {
		iv = updateWatchInterval
	}
	w.tick(ctx)
	ticker := time.NewTicker(iv)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

// tick runs one check, keeps it for the endpoint, pings, and mails if it must.
func (w *UpdateWatch) tick(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, updateWatchTimeout)
	defer cancel()
	rp := w.check(ctx)
	escalated := w.escalations(rp)
	rp.Escalated = escalated
	w.mu.Lock()
	w.last = rp
	w.mu.Unlock()
	w.mail(ctx, rp, escalated)
	w.ping(ctx, rp)
}

// Refresh reads again now instead of waiting for the next tick, so a fix can be
// confirmed straight away. It refuses with the time left when the last read, by
// tick or refresh, is under updateRefreshEvery old: GitHub is not ours to hammer.
func (w *UpdateWatch) Refresh(ctx context.Context) (UpdateReport, time.Duration, bool) {
	w.mu.Lock()
	since := w.last.CheckedAt
	if w.asked.After(since) {
		since = w.asked
	}
	if wait := updateRefreshEvery - w.now().Sub(since); !since.IsZero() && wait > 0 {
		w.mu.Unlock()
		return UpdateReport{}, wait, false
	}
	w.asked = w.now()
	w.mu.Unlock()
	w.tick(ctx)
	rp, _ := w.Last()
	return rp, 0, true
}

// Last is the newest report, and false before the first check has finished.
func (w *UpdateWatch) Last() (UpdateReport, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.last, !w.last.CheckedAt.IsZero()
}

// check reads GitHub and our own rows and decides nothing else.
func (w *UpdateWatch) check(ctx context.Context) UpdateReport {
	now := w.now()
	rp := UpdateReport{
		CheckedAt:             now,
		StalePullRequests:     []StuckPR{},
		UncheckedPullRequests: []StuckPR{},
		QuietRepos:            []QuietRepo{},
		Unreadable:            []string{},
	}
	if w.GitHub == nil {
		rp.Unreadable = append(rp.Unreadable, "the GitHub App is not configured, so no repository of ours was read")
		return rp
	}
	if len(w.Owners) == 0 {
		rp.Unreadable = append(rp.Unreadable, "no owner is configured as ours, so there is no repository this may report on")
		return rp
	}
	repos, unreachable, err := w.GitHub.AccessibleRepos(ctx)
	if err != nil {
		rp.Unreadable = append(rp.Unreadable, "listing our repositories: "+err.Error())
		return rp
	}
	for _, u := range unreachable {
		rp.Unreadable = append(rp.Unreadable, fmt.Sprintf("installation %s answered %d, so its repositories went unread", u.Account, u.Status))
	}

	// nil means unjudged. An empty map would read as every repo having never run.
	var starts map[string]time.Time
	if w.Runs == nil {
		rp.Unreadable = append(rp.Unreadable, "no run store, so no repository's CI could be judged")
	} else if starts, err = w.Runs.LatestGitHubRunStarts(now.Add(-updateWatchLookback)); err != nil {
		rp.Unreadable = append(rp.Unreadable, "reading our own run rows: "+err.Error())
		starts = nil
	}

	for _, repo := range repos {
		if !w.ours(repo.Owner) {
			continue
		}
		full := repo.FullName()
		prs, ok, err := w.GitHub.OpenPullRequests(ctx, repo.Owner, repo.Name)
		if err != nil {
			rp.Unreadable = append(rp.Unreadable, "pull requests of "+full+": "+err.Error())
			continue
		}
		if !ok {
			continue
		}
		rp.ReposRead++
		for _, pr := range prs {
			w.judgePR(ctx, &rp, repo, pr, now)
		}
		if starts != nil {
			w.judgeRepo(ctx, &rp, repo, starts[full], now)
		}
	}
	rp.OK = len(rp.StalePullRequests) == 0 && len(rp.UncheckedPullRequests) == 0 &&
		len(rp.QuietRepos) == 0 && len(rp.Unreadable) == 0
	return rp
}

// ours reports whether a repository owner is one of ours.
func (w *UpdateWatch) ours(owner string) bool {
	for _, o := range w.Owners {
		if strings.EqualFold(o, owner) {
			return true
		}
	}
	return false
}

// judgePR applies the two pull-request rules to one open pull request.
func (w *UpdateWatch) judgePR(ctx context.Context, rp *UpdateReport, repo ghapp.Repo, pr ghapp.PullRequest, now time.Time) {
	if pr.Draft {
		return
	}
	full := repo.FullName()
	stuck := StuckPR{
		Repo: full, Number: pr.Number, Title: pr.Title, URL: pr.URL,
		Author: pr.Author, OpenedAt: pr.CreatedAt, HeadSHA: pr.HeadSHA,
		Hours: int(now.Sub(pr.CreatedAt) / time.Hour),
	}

	checks, ok, err := w.GitHub.CheckRunsFor(ctx, repo.Owner, repo.Name, pr.HeadSHA)
	if err != nil {
		rp.Unreadable = append(rp.Unreadable, fmt.Sprintf("checks on %s#%d: %v", full, pr.Number, err))
		return
	}
	for _, c := range checks {
		verdict := c.Conclusion
		if verdict == "" {
			verdict = c.Status
		}
		stuck.Checks = append(stuck.Checks, c.Name+": "+verdict)
	}

	if ok && len(checks) == 0 {
		pushed, found, err := w.GitHub.HeadCommit(ctx, repo.Owner, repo.Name, pr.HeadSHA)
		if err != nil {
			rp.Unreadable = append(rp.Unreadable, fmt.Sprintf("head commit of %s#%d: %v", full, pr.Number, err))
		} else if found {
			stuck.HeadPushedAt = &pushed.CommittedAt
			if age := now.Sub(pushed.CommittedAt); age >= uncheckedPRAfter {
				unchecked := stuck
				unchecked.Hours = int(age / time.Hour)
				unchecked.Why = fmt.Sprintf("its head commit was pushed %dh ago and no check has reported on it", unchecked.Hours)
				rp.UncheckedPullRequests = append(rp.UncheckedPullRequests, unchecked)
			}
		}
	}

	if renovateAuthored(pr.Author) && now.Sub(pr.CreatedAt) >= stalePRAfter {
		stuck.Why = fmt.Sprintf("Renovate opened it %dh ago and it has not merged: %s", stuck.Hours, whyNotMerged(stuck.Checks))
		rp.StalePullRequests = append(rp.StalePullRequests, stuck)
	}
}

// judgeRepo applies the run rule: a repo whose CI started nothing lately.
func (w *UpdateWatch) judgeRepo(ctx context.Context, rp *UpdateReport, repo ghapp.Repo, last time.Time, now time.Time) {
	if !last.IsZero() && now.Sub(last) < quietRepoAfter {
		return
	}
	// A repo that has never run anything was never gated: .github, a fixture repo
	// and a static site are not stalls, and reporting them buries the real ones.
	if last.IsZero() {
		return
	}
	q := QuietRepo{Repo: repo.FullName()}
	{
		q.LastRunStartedAt = &last
		q.Hours = int(now.Sub(last) / time.Hour)
		q.Why = fmt.Sprintf("no CI run has started for it in %dh", q.Hours)
	}
	branch := repo.DefaultBranch
	if branch == "" {
		branch = "main"
	}
	head, found, err := w.GitHub.HeadCommit(ctx, repo.Owner, repo.Name, branch)
	if err != nil {
		rp.Unreadable = append(rp.Unreadable, "head of "+repo.FullName()+": "+err.Error())
	} else if found {
		q.HeadSHA = head.SHA
		q.HeadCommittedAt = &head.CommittedAt
		checks, ok, err := w.GitHub.CheckRunsFor(ctx, repo.Owner, repo.Name, head.SHA)
		if err != nil {
			rp.Unreadable = append(rp.Unreadable, "checks on the head of "+repo.FullName()+": "+err.Error())
		} else if ok {
			q.HeadChecked = len(checks) > 0
		}
		if !q.HeadChecked {
			q.Why += ", and nothing has checked its head commit"
		}
	}
	rp.QuietRepos = append(rp.QuietRepos, q)
}

// renovateAuthored reports whether the App that opened this is Renovate.
func renovateAuthored(login string) bool {
	return strings.HasPrefix(strings.ToLower(login), "renovate")
}

// whyNotMerged turns the checks on a head commit into the half-sentence a reader needs.
func whyNotMerged(checks []string) string {
	if len(checks) == 0 {
		return "no check has reported on its head commit"
	}
	for _, c := range checks {
		if strings.HasSuffix(c, ": failure") || strings.HasSuffix(c, ": action_required") ||
			strings.HasSuffix(c, ": timed_out") || strings.HasSuffix(c, ": cancelled") {
			return "its gate is red (" + strings.Join(checks, "; ") + ")"
		}
	}
	return "its checks are " + strings.Join(checks, "; ")
}

// escalations names what has sat long enough, or gone wrong badly enough, to be
// a person's problem rather than the scheduled agent's.
func (w *UpdateWatch) escalations(rp UpdateReport) []string {
	var out []string
	for _, p := range rp.StalePullRequests {
		if time.Duration(p.Hours)*time.Hour >= escalateAfter {
			out = append(out, fmt.Sprintf("%s#%d", p.Repo, p.Number))
		}
	}
	for _, p := range rp.UncheckedPullRequests {
		if time.Duration(p.Hours)*time.Hour >= escalateAfter {
			out = append(out, fmt.Sprintf("unchecked %s#%d", p.Repo, p.Number))
		}
	}
	for _, q := range rp.QuietRepos {
		if !q.HeadChecked && (q.Hours < 0 || time.Duration(q.Hours)*time.Hour >= escalateAfter) {
			out = append(out, "quiet "+q.Repo)
		}
	}
	if rp.ReposRead == 0 {
		out = append(out, "the watch could read no repository of ours")
	}
	sort.Strings(out)
	return out
}

// mail sends at most one notice per change of the escalated set, so a week-old
// pull request is reported once rather than every morning until somebody acts.
func (w *UpdateWatch) mail(ctx context.Context, rp UpdateReport, escalated []string) {
	if len(escalated) == 0 || w.Mailer == nil || w.To == "" {
		return
	}
	w.mu.Lock()
	unchanged := len(w.mailed) == len(escalated)
	if unchanged {
		for _, k := range escalated {
			if !w.mailed[k] {
				unchanged = false
				break
			}
		}
	}
	if unchanged {
		w.mu.Unlock()
		return
	}
	w.mailed = map[string]bool{}
	for _, k := range escalated {
		w.mailed[k] = true
	}
	w.mu.Unlock()

	subject, body := stuckNotice(rp, escalated, w.AdminLink)
	if err := w.Mailer.SendOperatorNotice(ctx, w.To, "", subject, body); err != nil {
		log.Printf("update watch: the operator notice did not send: %v", err)
	}
}

// stuckNotice words the one email this sends, in the register of the ask notice.
func stuckNotice(rp UpdateReport, escalated []string, link string) (subject, body string) {
	stuck := map[string]bool{}
	for _, k := range escalated {
		stuck[k] = true
	}
	var b strings.Builder
	b.WriteString("Dependency updates have stopped landing somewhere, and this has been true for over a week, " +
		"so it is past what the daily check can sort out on its own.\n\n")
	n := 0
	// A pull request that is both old and unchecked is one problem, and its stale line already says so.
	said := map[string]bool{}
	for _, p := range rp.StalePullRequests {
		key := fmt.Sprintf("%s#%d", p.Repo, p.Number)
		if !stuck[key] {
			continue
		}
		n++
		said[key] = true
		fmt.Fprintf(&b, "%s#%d %s\n  open %d days, %s\n  %s\n\n",
			p.Repo, p.Number, p.Title, p.Hours/24, p.Why, p.URL)
	}
	for _, p := range rp.UncheckedPullRequests {
		key := fmt.Sprintf("%s#%d", p.Repo, p.Number)
		if !stuck["unchecked "+key] || said[key] {
			continue
		}
		n++
		said[key] = true
		fmt.Fprintf(&b, "%s#%d %s\n  %s\n  %s\n\n", p.Repo, p.Number, p.Title, p.Why, p.URL)
	}
	for _, q := range rp.QuietRepos {
		if !stuck["quiet "+q.Repo] {
			continue
		}
		n++
		fmt.Fprintf(&b, "%s\n  %s\n  https://github.com/%s/commits\n\n", q.Repo, q.Why, q.Repo)
	}
	if stuck["the watch could read no repository of ours"] {
		n++
		b.WriteString("The check itself could read no repository of ours, which is the App's key or its " +
			"installations, and nobody but you can put that right.\n\n")
		for _, u := range rp.Unreadable {
			fmt.Fprintf(&b, "  %s\n", u)
		}
		b.WriteString("\n")
	}
	b.WriteString("What to do: merge what should merge, close what should not, and re-run the gate on " +
		"anything that never got one. If a gate is red on its own merits, the update needs work rather than a re-run.\n")
	if link != "" {
		fmt.Fprintf(&b, "\nThe whole of what the check found, which is more than this:\n%s\n", link)
	}
	subject = fmt.Sprintf("%d dependency update(s) have been stuck for over a week", n)
	if n == 1 {
		subject = "A dependency update has been stuck for over a week"
	}
	return subject, b.String()
}

// ping tells healthchecks the watch ran. A bad run posts to /fail, because a
// watch that cannot read GitHub and one that has died are the same silence.
func (w *UpdateWatch) ping(ctx context.Context, rp UpdateReport) {
	base := strings.TrimRight(strings.TrimSpace(w.PingURL), "/")
	if base == "" {
		return
	}
	u := base
	if rp.Bad() {
		u += "/fail"
	}
	ctx, cancel := context.WithTimeout(ctx, updateWatchPingWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(rp.String()))
	if err != nil {
		log.Printf("update watch: ping: %v", err)
		return
	}
	req.Header.Set("Content-Type", "text/plain")
	client := w.HTTP
	if client == nil {
		client = &http.Client{Timeout: updateWatchPingWait}
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("update watch: ping: %v", err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode/100 != 2 {
		log.Printf("update watch: ping %s: %s", u, resp.Status)
	}
}

// adminUpdateHealth is GET /api/admin/health/updates, which is what a scheduled
// agent reads. It serves the last check rather than making one, because a
// request that fans out over GitHub is a request anybody could use to do so.
func (s *Server) adminUpdateHealth(w http.ResponseWriter, r *http.Request) {
	if s.Updates == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("the update watch is not running on this deployment"))
		return
	}
	rp, ok := s.Updates.Last()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, errors.New("the first update check has not finished yet"))
		return
	}
	writeJSON(w, http.StatusOK, rp)
}

// adminUpdateRefresh is POST /api/admin/health/updates/refresh: the same report
// as the GET, read afresh. checkedAt says when, so a cached answer cannot pass for it.
func (s *Server) adminUpdateRefresh(w http.ResponseWriter, r *http.Request) {
	if s.Updates == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("the update watch is not running on this deployment"))
		return
	}
	rp, wait, ok := s.Updates.Refresh(r.Context())
	if !ok {
		secs := int(wait.Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, fmt.Errorf("the updates were read less than %d minutes ago; try again in %d seconds, or read the last answer with GET", int(updateRefreshEvery.Minutes()), secs))
		return
	}
	writeJSON(w, http.StatusOK, rp)
}
