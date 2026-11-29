// The cap on concurrent GitHub account reads: a team at the cap waits one round trip,
// and the box bounds how many accounts are read at once whatever the request count.
// The answer is the same whatever order the goroutines ran in. Every case fans out
// through a real *ghapp.Client to the stand-in GitHub in git_repos_partial_test.go,
// since a double that answers instantly has nothing for two calls to overlap in.
// The last case covers the auth-off branch, which draws from the same pool.

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/ghapp"
)

// githubConcurrentRequests is the secondary rate limit's concurrency clause from
// GitHub's docs: no more than 100 concurrent requests.
const githubConcurrentRequests = 100

// setRepoFanoutSlots narrows the box's pool for one test, so ten accounts can be
// made to contend for slots without ten browsers open. The pool is ghapp's, since
// both fan-outs draw from it. Nothing in this package runs in parallel.
func setRepoFanoutSlots(t *testing.T, n int) {
	t.Helper()
	was := ghapp.RepoFanoutSlots
	ghapp.RepoFanoutSlots = make(chan struct{}, n)
	t.Cleanup(func() { ghapp.RepoFanoutSlots = was })
}

// fanoutClaimOrder is the accounts as GitHubInstallationsForOwner hands them back:
// newest claim first, so the last entry is the team's oldest connected account,
// the one a serial walk would drop.
func fanoutClaimOrder() (logins, repos []string) {
	for n := fanoutAccounts; n >= 1; n-- {
		_, login, repo := fanoutInstallation(n)
		logins = append(logins, login)
		repos = append(repos, repo)
	}
	return logins, repos
}

// repoListInOrder is GET /api/git/repos with the repositories left in the order
// the handler wrote them, which repoListAs sorts away. What a dropdown reads is
// this one.
func repoListInOrder(t *testing.T, w *fanoutWorld) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	w.srv.listGitRepos(rec, reqAs(http.MethodGet, "", "acme"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var got gitRepoListView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode repos: %v (%s)", err, rec.Body.String())
	}
	names := []string{}
	for _, rp := range got.Repos {
		names = append(names, rp.FullName)
	}
	return names
}

// TestATeamAtTheCapPaysOneRoundTripAndNotTen: ten accounts is ten requests to one
// host either way; what changes is whether they are made one after another.
func TestATeamAtTheCapPaysOneRoundTripAndNotTen(t *testing.T) {
	const (
		perAccount = 200 * time.Millisecond
		bound      = 4 * perAccount
	)
	if serial := fanoutAccounts * perAccount; serial <= bound {
		t.Fatalf("%d accounts at %v is %v serially, which already fits the %v this asserts: a load "+
			"that was never slow says nothing about having stopped being slow",
			fanoutAccounts, perAccount, serial, bound)
	}
	w := newFanoutWorld(t)
	slowAccounts(w.gh, fanoutAccounts, perAccount)

	start := time.Now()
	code, got, unreachable := w.repoList(t)
	elapsed := time.Since(start)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d after %v, want 200", code, elapsed)
	}
	if elapsed > bound {
		t.Errorf("the load took %v, want under %v: %d accounts at %v is one round trip when they are "+
			"asked together and %v when they are asked in turn, and the second is what the dropdown "+
			"was waiting for", elapsed, bound, fanoutAccounts, perAccount,
			time.Duration(fanoutAccounts)*perAccount)
	}
	if len(got) != fanoutAccounts {
		t.Errorf("the repo list = %v, want all %d: nothing here is broken and nothing here is slow "+
			"enough to run out of time", got, fanoutAccounts)
	}
	if len(unreachable) != 0 {
		t.Errorf("unreachable = %+v, want none", unreachable)
	}
	if w.gh.askedCount() != fanoutAccounts {
		t.Errorf("GitHub was asked about %d of %d accounts, want all of them: overlapping the calls is "+
			"not the same as skipping some", w.gh.askedCount(), fanoutAccounts)
	}
}

// TestTheBoxReadsNoMoreAccountsAtOnceThanItHasSlotsFor: the product of accounts
// per load and loads in flight has to be bounded, not either term alone. Three loads
// at once want thirty accounts read together and the box allows
// ghapp.RepoFanoutConcurrency, so the peak has to land over one load's worth and
// under the bound. Over, or the pool is per request and the product is unbounded;
// under, or nothing bounds it.
func TestTheBoxReadsNoMoreAccountsAtOnceThanItHasSlotsFor(t *testing.T) {
	const (
		browsers   = 3
		perAccount = 150 * time.Millisecond
	)
	demand := browsers * fanoutAccounts
	if demand <= ghapp.RepoFanoutConcurrency {
		t.Fatalf("%d loads of %d accounts is %d wanting a slot at once, which fits inside the %d there "+
			"are: a bound tested by a load that never reaches it is a bound nobody tested",
			browsers, fanoutAccounts, demand, ghapp.RepoFanoutConcurrency)
	}
	w := newFanoutWorld(t)
	slowAccounts(w.gh, fanoutAccounts, perAccount)

	codes := make([]int, browsers)
	var wg sync.WaitGroup
	for i := range browsers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			w.srv.listGitRepos(rec, reqAs(http.MethodGet, "", "acme"))
			codes[i] = rec.Code
		}()
	}
	wg.Wait()

	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("browser %d got %d, want 200", i+1, code)
		}
	}
	peak := w.gh.peakInFlight()
	if peak > ghapp.RepoFanoutConcurrency {
		t.Errorf("GitHub was holding %d of our calls at once, want at most %d: the accounts a request "+
			"walks are bounded by the cap and the requests are bounded by nothing, so a pool that is "+
			"not the box's is not a bound", peak, ghapp.RepoFanoutConcurrency)
	}
	if peak <= fanoutAccounts {
		t.Errorf("GitHub never held more than %d of our calls at once with %d wanting a slot, want more "+
			"than one load's %d: a pool handed out per request bounds a request and leaves the box to "+
			"whatever is open against it", peak, demand, fanoutAccounts)
	}
}

// TestTheConcurrencyBoundIsAboveTheCapAndWellUnderGitHubs asserts the bound, so
// moving the constant cannot pass unnoticed. The floor is the cap: a team at it must
// be one round trip. The ceiling is GitHub's concurrency clause, quartered, because
// app instances share the App's allowance and the repo fan-out is not the only thing
// on an instance that calls GitHub.
func TestTheConcurrencyBoundIsAboveTheCapAndWellUnderGitHubs(t *testing.T) {
	if ghapp.RepoFanoutConcurrency < maxClaimedInstallations {
		t.Errorf("ghapp.RepoFanoutConcurrency = %d, want at least the cap's %d: a team at the cap that "+
			"cannot have all its accounts read together pays a second round trip for the accounts that "+
			"did not fit, which is the walk this replaced in a smaller size",
			ghapp.RepoFanoutConcurrency, maxClaimedInstallations)
	}
	if share := githubConcurrentRequests / 4; ghapp.RepoFanoutConcurrency > share {
		t.Errorf("ghapp.RepoFanoutConcurrency = %d, want at most %d: GitHub allows %d concurrent "+
			"requests and will not say whether it counts them per App or per installation, two "+
			"instances share whatever it is at stage 5, and a repo fan-out at the whole number leaves "+
			"nothing for the token mints and the enumerating call beside it",
			ghapp.RepoFanoutConcurrency, share, githubConcurrentRequests)
	}
	if cap(ghapp.RepoFanoutSlots) != ghapp.RepoFanoutConcurrency {
		t.Errorf("the pool holds %d slots and the bound says %d: the number that is argued about and "+
			"the number that is enforced have to be the same one",
			cap(ghapp.RepoFanoutSlots), ghapp.RepoFanoutConcurrency)
	}
}

// TestNoAccountFallsOffTheEndForBeingTheOldestClaim: the store hands installations
// back newest claim first, so a serial walk under a slow GitHub dropped the team's
// oldest account on every load. The bound is never below the cap, so every claimed
// account is asked on every load and position decides nothing. The premise is that
// a serial walk of this load would not have finished.
func TestNoAccountFallsOffTheEndForBeingTheOldestClaim(t *testing.T) {
	const (
		perAccount = 200 * time.Millisecond
		deadline   = 900 * time.Millisecond
	)
	if serial := fanoutAccounts * perAccount; serial <= deadline {
		t.Fatalf("%d accounts at %v is %v serially, which fits the %v deadline: an account that was "+
			"never dropped cannot show that it has stopped being dropped",
			fanoutAccounts, perAccount, serial, deadline)
	}
	shortenRepoFanoutTimeout(t, deadline)
	w := newFanoutWorld(t)
	slowAccounts(w.gh, fanoutAccounts, perAccount)

	code, got, unreachable := w.repoList(t)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d, want 200", code)
	}
	if len(unreachable) != 0 {
		t.Errorf("unreachable = %+v, want none: every account was asked at the same moment and every "+
			"one of them answered", unreachable)
	}
	_, oldest, oldestRepo := fanoutInstallation(1)
	if !slices.Contains(got, oldestRepo) {
		t.Errorf("the repo list = %v and is missing %s: %s is the team's oldest claim, which is last in "+
			"the store's ordering and was the account a slow load reliably ran out of time before",
			got, oldestRepo, oldest)
	}
}

// TestTheAccountsASaturatedBoxDropsAreTheOldestClaimsEveryTime: when the box has
// fewer slots than the load wants, some accounts are not asked, and which ones must
// not depend on goroutine scheduling. Admission is in the store's order, so the
// oldest claims are dropped, which is the right end: a user coming back to find a
// repository they just granted has a recent claim.
func TestTheAccountsASaturatedBoxDropsAreTheOldestClaimsEveryTime(t *testing.T) {
	const (
		slots      = 2
		perAccount = 200 * time.Millisecond
		deadline   = 500 * time.Millisecond
		runs       = 5
	)
	if rounds := (fanoutAccounts / slots) * perAccount; rounds <= deadline {
		t.Fatalf("%d accounts through %d slots at %v is %v, which fits the %v deadline: a load nothing "+
			"is dropped from cannot say which end it would have been dropped from",
			fanoutAccounts, slots, perAccount, rounds, deadline)
	}
	setRepoFanoutSlots(t, slots)
	shortenRepoFanoutTimeout(t, deadline)
	logins, _ := fanoutClaimOrder()

	var first []string
	for run := 1; run <= runs; run++ {
		w := newFanoutWorld(t)
		slowAccounts(w.gh, fanoutAccounts, perAccount)

		code, got, unreachable := w.repoList(t)
		if code != http.StatusOK {
			t.Fatalf("run %d: GET /api/git/repos = %d, want 200", run, code)
		}
		if len(got)+len(unreachable) != fanoutAccounts {
			t.Fatalf("run %d: %d repositories and %d unreachable accounts, want %d between them: an "+
				"account that never got a slot is missing from the answer, not absent from the team",
				run, len(got), len(unreachable), fanoutAccounts)
		}
		dropped := []string{}
		for _, u := range unreachable {
			dropped = append(dropped, u.Account)
		}
		sort.Strings(dropped)

		if run == 1 {
			if len(dropped) == 0 || len(dropped) == fanoutAccounts {
				t.Fatalf("%d of %d accounts dropped, want some but not all: with everything or nothing "+
					"dropped there is no end to have chosen", len(dropped), fanoutAccounts)
			}
			if w.gh.askedCount() >= fanoutAccounts {
				t.Fatalf("GitHub was asked about all %d accounts, want fewer: the accounts this case is "+
					"about are the ones still queued when the deadline arrived, and if every one of them "+
					"got a slot there were none", fanoutAccounts)
			}
			first = dropped
			want := append([]string(nil), logins[fanoutAccounts-len(dropped):]...)
			sort.Strings(want)
			if !slices.Equal(dropped, want) {
				t.Errorf("the box dropped %v, want the %d oldest claims %v: the accounts that got a slot "+
					"are the ones the store named first, and the ones that did not are the tail of that "+
					"ordering rather than whoever lost a race", dropped, len(dropped), want)
			}
			continue
		}
		if !slices.Equal(dropped, first) {
			t.Errorf("run %d dropped %v and run 1 dropped %v: which accounts a saturated box leaves "+
				"unread is decided by admission order, and an answer that moves run to run is worse "+
				"than one that is wrong the same way twice", run, dropped, first)
		}
	}
}

// TestAnAccountGitHubRefusedIsNotRelabelledByTheJoin: the deadline guard sits
// inside the worker. Reading ctx.Err() after the calls join would find the context
// done for everybody, including the account GitHub refused in the first second.
func TestAnAccountGitHubRefusedIsNotRelabelledByTheJoin(t *testing.T) {
	shortenRepoFanoutTimeout(t, deadlineTestDeadline)
	w := newFanoutWorld(t)
	refused, refusedLogin, _ := fanoutInstallation(1)
	w.gh.reposStatus[refused] = http.StatusForbidden
	slowAccountsFrom(w.gh, 2, fanoutAccounts, deadlineTestSlowAccount)

	code, got, unreachable := w.repoList(t)
	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d, want 200: a suspended account and a deadline are both "+
			"survivable one at a time, so they are survivable together", code)
	}

	reason := map[string]string{}
	for _, u := range unreachable {
		reason[u.Account] = u.Reason
	}
	if reason[refusedLogin] != reasonAccountRefused {
		t.Errorf("%s answered 403 before the budget was half spent and came back %q, want %q: GitHub "+
			"refused this one, and telling somebody we ran out of time reading it sends them to wait "+
			"out a clock instead of to look at a suspension",
			refusedLogin, reason[refusedLogin], reasonAccountRefused)
	}
	cut := 0
	for account, got := range reason {
		if account == refusedLogin {
			continue
		}
		if got != reasonAccountTimedOut {
			t.Errorf("%s was cut by the deadline and came back %q, want %q", account, got,
				reasonAccountTimedOut)
		}
		cut++
	}
	if cut == 0 {
		t.Fatalf("no account was cut by the deadline (repos %v, unreachable %+v), so the reasons never "+
			"had to be told apart and this case asserts nothing", got, unreachable)
	}
}

// TestTheRepoListReadsInClaimOrderHoweverTheAnswersArrive: the dropdown order is
// the store's. Every account answers at a different moment and the fastest is the
// oldest claim, so collecting repositories as they arrive would reverse the list
// and vary it with load.
func TestTheRepoListReadsInClaimOrderHoweverTheAnswersArrive(t *testing.T) {
	const step = 15 * time.Millisecond
	w := newFanoutWorld(t)
	for n := 1; n <= fanoutAccounts; n++ {
		slowAccountsFrom(w.gh, n, n, time.Duration(n)*step)
	}
	_, want := fanoutClaimOrder()
	newest, _, newestRepo := fanoutInstallation(fanoutAccounts)
	if want[0] != newestRepo {
		t.Fatalf("the claim order starts %s and the slowest account holds %s: the arrangement only "+
			"means something if the account the store names first is the one that answers last",
			want[0], newestRepo)
	}
	if w.gh.delayRepos[newest] != time.Duration(fanoutAccounts)*step {
		t.Fatalf("%s answers after %v, want %v", newestRepo, w.gh.delayRepos[newest],
			time.Duration(fanoutAccounts)*step)
	}

	got := repoListInOrder(t, w)

	if !slices.Equal(got, want) {
		t.Errorf("the repo list reads %v, want %v: the answer is assembled in the order the accounts "+
			"were named and not in the order GitHub got round to them, or the dropdown reshuffles "+
			"itself every time somebody opens it", got, want)
	}
}

// TestAWideAuthOffBoxReadsItsInstallationsAtOnce is the same case on the auth-off
// branch. The cap governs claimed rows and an auth-off box claims none, so a load
// walks whatever GET /app/installations names. Thirty installations through one
// pool is two rounds rather than thirty.
func TestAWideAuthOffBoxReadsItsInstallationsAtOnce(t *testing.T) {
	const (
		perAccount = 200 * time.Millisecond
		bound      = 4 * perAccount
	)
	if serial := wideFanoutAccounts * perAccount; serial <= bound {
		t.Fatalf("%d installations at %v is %v one after another, which already fits the %v this "+
			"asserts: a load that was never slow says nothing about having stopped being slow",
			wideFanoutAccounts, perAccount, serial, bound)
	}
	w := newWideSingleTenantWorld(t, wideFanoutAccounts)
	slowAccounts(w.gh, wideFanoutAccounts, perAccount)

	start := time.Now()
	code, got, unreachable := w.repoList(t)
	elapsed := time.Since(start)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d after %v, want 200", code, elapsed)
	}
	if elapsed > bound {
		t.Errorf("the load took %v, want under %v: %d installations at %v is two rounds of the box's %d "+
			"slots when they are asked together and %v when they are asked in turn, and the second is "+
			"what the 25 second ceiling was sized against", elapsed, bound, wideFanoutAccounts,
			perAccount, ghapp.RepoFanoutConcurrency, time.Duration(wideFanoutAccounts)*perAccount)
	}
	if len(got) != wideFanoutAccounts {
		t.Errorf("the repo list = %d repositories, want all %d: nothing here is broken and nothing here "+
			"is slow enough to run out of time", len(got), wideFanoutAccounts)
	}
	if len(unreachable) != 0 {
		t.Errorf("unreachable = %+v, want none", unreachable)
	}
	if w.gh.askedCount() != wideFanoutAccounts {
		t.Errorf("GitHub was asked about %d of %d installations, want all of them: overlapping the calls "+
			"is not the same as skipping some", w.gh.askedCount(), wideFanoutAccounts)
	}
}

// TestTheAuthOffFanoutDrawsFromTheSamePoolAsTheClaimedOne: the two branches never
// run on the same box, so a pool each would pass every other case in this file. The
// pool is the box's. With thirty installations against a narrowed pool the peak has
// to stop at the pool; a second pool inside ghapp would let all thirty through.
func TestTheAuthOffFanoutDrawsFromTheSamePoolAsTheClaimedOne(t *testing.T) {
	const slots = 4
	if wideFanoutAccounts <= slots {
		t.Fatalf("%d installations fit %d slots: a bound tested by a load that never reaches it is a "+
			"bound nobody tested", wideFanoutAccounts, slots)
	}
	setRepoFanoutSlots(t, slots)
	w := newWideSingleTenantWorld(t, wideFanoutAccounts)
	slowAccounts(w.gh, wideFanoutAccounts, 20*time.Millisecond)

	code, got, _ := w.repoList(t)
	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d, want 200", code)
	}
	if len(got) != wideFanoutAccounts {
		t.Fatalf("the repo list = %d repositories, want all %d: this load fits its budget several times "+
			"over and a queue is not a truncation", len(got), wideFanoutAccounts)
	}
	if peak := w.gh.peakInFlight(); peak > slots {
		t.Errorf("GitHub was holding %d of our calls at once with the box's pool narrowed to %d: the "+
			"auth-off fan-out is reading from a pool of its own, which bounds a branch instead of the "+
			"box that runs it", peak, slots)
	}
}
