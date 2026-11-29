package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/ghapp"
)

// fakeGitHub answers the App surface the watch reads, from tables a test sets.
type fakeGitHub struct {
	repos  []ghapp.Repo
	prs    map[string][]ghapp.PullRequest
	checks map[string][]ghapp.CheckRunState
	heads  map[string]ghapp.Commit
	err    error
}

func (f *fakeGitHub) AccessibleRepos(context.Context) ([]ghapp.Repo, []ghapp.UnreachableInstallation, error) {
	return f.repos, nil, f.err
}

func (f *fakeGitHub) OpenPullRequests(_ context.Context, owner, repo string) ([]ghapp.PullRequest, bool, error) {
	return f.prs[owner+"/"+repo], true, nil
}

func (f *fakeGitHub) CheckRunsFor(_ context.Context, owner, repo, ref string) ([]ghapp.CheckRunState, bool, error) {
	return f.checks[owner+"/"+repo+"@"+ref], true, nil
}

func (f *fakeGitHub) HeadCommit(_ context.Context, owner, repo, ref string) (ghapp.Commit, bool, error) {
	c, ok := f.heads[owner+"/"+repo+"@"+ref]
	return c, ok, nil
}

// fakeRunStarts is the run store's answer, keyed the way the real query returns it.
type fakeRunStarts map[string]time.Time

func (f fakeRunStarts) LatestGitHubRunStarts(time.Time) (map[string]time.Time, error) {
	return f, nil
}

// noticeMailer records what the watch decided to send.
type noticeMailer struct {
	sent []string
}

func (m *noticeMailer) SendOperatorNotice(_ context.Context, email, _, subject, body string) error {
	m.sent = append(m.sent, email+"\n"+subject+"\n"+body)
	return nil
}

var watchNow = time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return watchNow.Add(-d) }

// septemberEstate is three failures, as the watch sees them.
func septemberEstate() *fakeGitHub {
	return &fakeGitHub{
		repos: []ghapp.Repo{
			{Owner: "dagweave", Name: "dagweave", DefaultBranch: "main"},
			{Owner: "dagweave", Name: "landing", DefaultBranch: "main"},
		},
		prs: map[string][]ghapp.PullRequest{
			"dagweave/dagweave": {
				{Number: 6, Title: "update catalog digest", URL: "https://github.com/dagweave/dagweave/pull/6",
					Author: "renovate[bot]", AuthorBot: true, CreatedAt: ago(5 * 24 * time.Hour), HeadSHA: "a1b58fd"},
				{Number: 9, Title: "update non-major", URL: "https://github.com/dagweave/dagweave/pull/9",
					Author: "renovate[bot]", AuthorBot: true, CreatedAt: ago(3 * 24 * time.Hour), HeadSHA: "e196a7d"},
			},
		},
		checks: map[string][]ghapp.CheckRunState{
			"dagweave/dagweave@a1b58fd": {{Name: "dagweave / pull request gate", Status: "completed", Conclusion: "failure"}},
		},
		heads: map[string]ghapp.Commit{
			"dagweave/dagweave@e196a7d": {SHA: "e196a7d", CommittedAt: ago(40 * time.Hour)},
			"dagweave/dagweave@main":    {SHA: "b97f297", CommittedAt: ago(20 * time.Hour)},
			"dagweave/landing@main":     {SHA: "0fa11ed", CommittedAt: ago(30 * 24 * time.Hour)},
		},
	}
}

func TestTheWatchFindsThePullRequestsThatStoppedLandingAndTheReposThatWentQuiet(t *testing.T) {
	w := &UpdateWatch{
		GitHub: septemberEstate(),
		Owners: []string{"dagweave"},
		Runs: fakeRunStarts{
			"dagweave/dagweave": ago(2 * time.Hour),
			"dagweave/landing":  ago(30 * 24 * time.Hour),
		},
		Now: func() time.Time { return watchNow },
	}
	rp := w.check(context.Background())

	if rp.OK {
		t.Fatal("ok = true with three things stuck")
	}
	if len(rp.Unreadable) != 0 {
		t.Fatalf("unreadable = %v, want none", rp.Unreadable)
	}
	if len(rp.StalePullRequests) != 2 {
		t.Fatalf("stale = %+v, want both Renovate pull requests", rp.StalePullRequests)
	}
	if got := rp.StalePullRequests[0].Why; !strings.Contains(got, "red") {
		t.Errorf("PR 6 why = %q, want it to say the gate is red", got)
	}
	if got := rp.StalePullRequests[1].Why; !strings.Contains(got, "no check has reported") {
		t.Errorf("PR 9 why = %q, want it to say nothing reported", got)
	}
	if len(rp.UncheckedPullRequests) != 1 || rp.UncheckedPullRequests[0].Number != 9 {
		t.Fatalf("unchecked = %+v, want only PR 9", rp.UncheckedPullRequests)
	}
	if got := rp.UncheckedPullRequests[0].Hours; got != 40 {
		t.Errorf("unchecked hours = %d, want 40 since its head was pushed", got)
	}
	if len(rp.QuietRepos) != 1 || rp.QuietRepos[0].Repo != "dagweave/landing" {
		t.Fatalf("quiet = %+v, want only landing", rp.QuietRepos)
	}
	if rp.QuietRepos[0].HeadChecked {
		t.Error("landing's head reads as checked, and nothing checked it")
	}
}

func TestTheWatchSaysNothingWhenEveryUpdateIsLanding(t *testing.T) {
	gh := septemberEstate()
	gh.prs = map[string][]ghapp.PullRequest{}
	w := &UpdateWatch{
		GitHub: gh,
		Owners: []string{"dagweave"},
		Runs: fakeRunStarts{
			"dagweave/dagweave": ago(2 * time.Hour),
			"dagweave/landing":  ago(3 * time.Hour),
		},
		Now: func() time.Time { return watchNow },
	}
	rp := w.check(context.Background())
	if !rp.OK {
		t.Fatalf("ok = false with nothing stuck: %+v", rp)
	}
	if rp.Bad() {
		t.Error("a clean report pings /fail")
	}
	mail := &noticeMailer{}
	w.Mailer, w.To = mail, "ops@example.com"
	w.mail(context.Background(), rp, w.escalations(rp))
	if len(mail.sent) != 0 {
		t.Fatalf("it mailed %d notices with nothing wrong", len(mail.sent))
	}
}

func TestOnlyAWeekOldStallReachesTheOperatorAndOnlyOnce(t *testing.T) {
	gh := septemberEstate()
	gh.prs["dagweave/dagweave"][0].CreatedAt = ago(9 * 24 * time.Hour)
	w := &UpdateWatch{
		GitHub:    gh,
		Owners:    []string{"dagweave"},
		Runs:      fakeRunStarts{"dagweave/dagweave": ago(2 * time.Hour), "dagweave/landing": ago(time.Hour)},
		Now:       func() time.Time { return watchNow },
		Mailer:    &noticeMailer{},
		To:        "ops@example.com",
		AdminLink: "https://app.dagweave.com/api/admin/health/updates",
	}
	mail := w.Mailer.(*noticeMailer)

	rp := w.check(context.Background())
	esc := w.escalations(rp)
	if len(esc) != 1 || esc[0] != "dagweave/dagweave#6" {
		t.Fatalf("escalated = %v, want only the nine-day-old pull request", esc)
	}
	w.mail(context.Background(), rp, esc)
	if len(mail.sent) != 1 {
		t.Fatalf("sent %d notices, want one", len(mail.sent))
	}
	got := mail.sent[0]
	for _, want := range []string{
		"ops@example.com",
		"stuck for over a week",
		"dagweave/dagweave#6 update catalog digest",
		"open 9 days",
		"https://github.com/dagweave/dagweave/pull/6",
		"merge what should merge",
		"https://app.dagweave.com/api/admin/health/updates",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the notice does not say %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "#9") {
		t.Errorf("the notice carries PR 9, which is three days old and not the operator's problem:\n%s", got)
	}

	w.mail(context.Background(), w.check(context.Background()), esc)
	if len(mail.sent) != 1 {
		t.Fatalf("sent %d notices, want the same stall mailed once", len(mail.sent))
	}
}

func TestAWatchThatCouldNotReadGitHubPingsFailAndTellsTheOperator(t *testing.T) {
	var got struct {
		path string
		body string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.path, got.body = r.URL.Path, string(b)
	}))
	defer srv.Close()

	mail := &noticeMailer{}
	w := &UpdateWatch{
		GitHub:  &fakeGitHub{err: context.DeadlineExceeded},
		Owners:  []string{"dagweave"},
		Runs:    fakeRunStarts{},
		Now:     func() time.Time { return watchNow },
		PingURL: srv.URL + "/ping/abc",
		Mailer:  mail,
		To:      "ops@example.com",
	}
	w.tick(context.Background())

	if got.path != "/ping/abc/fail" {
		t.Fatalf("pinged %q, want the fail URL", got.path)
	}
	if !strings.Contains(got.body, "UNREAD") {
		t.Errorf("the ping body does not say what went unread:\n%s", got.body)
	}
	if len(mail.sent) != 1 || !strings.Contains(mail.sent[0], "could read no repository") {
		t.Fatalf("a blind watch did not reach the operator: %v", mail.sent)
	}
}

func TestAGoodRunPingsTheBaseURL(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { path = r.URL.Path }))
	defer srv.Close()
	gh := septemberEstate()
	gh.prs = map[string][]ghapp.PullRequest{}
	w := &UpdateWatch{
		GitHub:  gh,
		Owners:  []string{"dagweave"},
		Runs:    fakeRunStarts{"dagweave/dagweave": ago(time.Hour), "dagweave/landing": ago(time.Hour)},
		Now:     func() time.Time { return watchNow },
		PingURL: srv.URL + "/ping/abc",
	}
	w.tick(context.Background())
	if path != "/ping/abc" {
		t.Fatalf("pinged %q, want the base URL", path)
	}
	if _, ok := w.Last(); !ok {
		t.Error("the endpoint has no report after a tick")
	}
}

func TestTheHealthEndpointServesTheLastCheckToASuperadminAlone(t *testing.T) {
	gh := septemberEstate()
	w := &UpdateWatch{
		GitHub: gh,
		Owners: []string{"dagweave"},
		Runs:   fakeRunStarts{"dagweave/dagweave": ago(time.Hour), "dagweave/landing": ago(time.Hour)},
		Now:    func() time.Time { return watchNow },
	}
	s, as := adminServer(t)
	s.Updates = w

	res := getUpdateHealth(t, s, as, "admin@test")
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d before the first check, want 503", res.Code)
	}
	w.tick(context.Background())

	if plain := getUpdateHealth(t, s, as, "alice@test"); plain.Code != http.StatusNotFound {
		t.Fatalf("a non-superadmin got %d, want the route to 404 for them", plain.Code)
	}
	res = getUpdateHealth(t, s, as, "admin@test")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", res.Code, res.Body.String())
	}
	var rp UpdateReport
	if err := json.Unmarshal(res.Body.Bytes(), &rp); err != nil {
		t.Fatalf("the endpoint did not answer with a report: %v", err)
	}
	if len(rp.StalePullRequests) != 2 || rp.CheckedAt.IsZero() {
		t.Fatalf("the endpoint served %+v", rp)
	}
}

// getUpdateHealth asks the endpoint as one user, the way getStats does.
func getUpdateHealth(t *testing.T, s *Server, as *auth.MemoryStore, email string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/admin/health/updates", nil)
	u, err := as.UserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("lookup %s: %v", email, err)
	}
	token, err := s.Auth.Sessions.Issue(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("issue session: %v", err)
	}
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// A user who installed the App is not somebody whose pull requests belong in an operator's report, and the App reaches every one of them.
func TestTheWatchReportsNothingAboutARepositoryThatIsNotOurs(t *testing.T) {
	gh := septemberEstate()
	gh.repos = append(gh.repos, ghapp.Repo{Owner: "a-customer", Name: "their-pipelines", DefaultBranch: "main"})
	gh.prs["a-customer/their-pipelines"] = []ghapp.PullRequest{{
		Number: 1, Title: "something of theirs", URL: "https://github.com/a-customer/their-pipelines/pull/1",
		Author: "renovate[bot]", AuthorBot: true, CreatedAt: ago(30 * 24 * time.Hour), HeadSHA: "deadbee",
	}}
	w := &UpdateWatch{
		GitHub: gh,
		Owners: []string{"dagweave"},
		Runs:   fakeRunStarts{"dagweave/dagweave": ago(time.Hour), "dagweave/landing": ago(time.Hour)},
		Now:    func() time.Time { return watchNow },
	}
	rp := w.check(context.Background())
	if rp.ReposRead != 2 {
		t.Fatalf("reposRead = %d, want the two of ours", rp.ReposRead)
	}
	for _, p := range rp.StalePullRequests {
		if p.Repo == "a-customer/their-pipelines" {
			t.Fatalf("a user's pull request reached the report: %+v", p)
		}
	}
}

// With nobody named as the operator's own, the App reaches only other users' repos, so it watches nothing.
func TestTheWatchWithNoOwnerConfiguredReadsNothingRatherThanEverything(t *testing.T) {
	w := &UpdateWatch{GitHub: septemberEstate(), Runs: fakeRunStarts{}, Now: func() time.Time { return watchNow }}
	rp := w.check(context.Background())
	if rp.ReposRead != 0 || len(rp.StalePullRequests) != 0 {
		t.Fatalf("it read %d repo(s) with no owner configured: %+v", rp.ReposRead, rp)
	}
	if len(rp.Unreadable) != 1 || !strings.Contains(rp.Unreadable[0], "no owner") {
		t.Fatalf("unreadable = %v, want it to say why", rp.Unreadable)
	}
}

// After a fix, the report has to be askable again without waiting for the next
// daily tick, but not so often that the endpoint becomes a way to hammer GitHub.
func TestASuperadminCanAskTheWatchToLookAgainButNotOften(t *testing.T) {
	gh := septemberEstate()
	now := watchNow
	w := &UpdateWatch{
		GitHub: gh,
		Owners: []string{"dagweave"},
		Runs:   fakeRunStarts{"dagweave/dagweave": ago(time.Hour), "dagweave/landing": ago(time.Hour)},
		Now:    func() time.Time { return now },
	}
	s, as := adminServer(t)
	s.Updates = w
	post := func(email string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/admin/health/updates/refresh", nil)
		r.Header.Set(csrfHeader, "1")
		u, err := as.UserByEmail(context.Background(), email)
		if err != nil {
			t.Fatal(err)
		}
		token, err := s.Auth.Sessions.Issue(context.Background(), u.ID)
		if err != nil {
			t.Fatal(err)
		}
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, r)
		return rec
	}

	w.tick(context.Background())
	if plain := post("alice@test"); plain.Code != http.StatusNotFound {
		t.Fatalf("a non-superadmin got %d from the refresh, want 404", plain.Code)
	}

	// The four pull requests get fixed. The tick has not come round, so the report still names them.
	gh.prs = map[string][]ghapp.PullRequest{}
	now = now.Add(time.Minute)
	res := post("admin@test")
	if res.Code != http.StatusTooManyRequests || res.Header().Get("Retry-After") == "" {
		t.Fatalf("a refresh a minute after the last read got %d (Retry-After %q), want 429 with a wait", res.Code, res.Header().Get("Retry-After"))
	}
	if rp, _ := w.Last(); len(rp.StalePullRequests) != 2 {
		t.Fatalf("a refused refresh changed the report: %+v", rp)
	}

	now = now.Add(updateRefreshEvery)
	res = post("admin@test")
	if res.Code != http.StatusOK {
		t.Fatalf("a refresh past the limit got %d: %s", res.Code, res.Body.String())
	}
	var rp UpdateReport
	if err := json.Unmarshal(res.Body.Bytes(), &rp); err != nil {
		t.Fatal(err)
	}
	if len(rp.StalePullRequests) != 0 || !rp.CheckedAt.Equal(now) {
		t.Fatalf("the refresh served %+v, want a read taken at %v with no stale pull requests", rp, now)
	}
	if again := post("admin@test"); again.Code != http.StatusTooManyRequests {
		t.Fatalf("a second refresh straight after got %d, want 429", again.Code)
	}
}
