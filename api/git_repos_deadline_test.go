// What bounds a repo-list load in total, rather than one leg of it. The fan-out over
// a team's connected accounts finishes inside its budget whatever GitHub is doing, and
// the accounts it did not reach come back named rather than dropped or blamed. Every
// case arranges maxClaimedInstallations accounts, and the ones about the total put some
// of them outside the budget: a deadline tested against a load that would have finished
// anyway is untested.

package api

import (
	"bytes"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// captureRepoFanoutLog points the standard logger at a buffer for one case, so the
// only trace a cut load leaves in the server log can be read from a test. log.Logger
// serialises its own writes, so the concurrent fan-out cannot tear the buffer. Nothing
// in this package runs in parallel.
func captureRepoFanoutLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

// setRepoFanoutBounds brings the two branches' deadlines down to something a test
// can sit through, separately, so a case can say which of them it expects to be
// spending. Nothing in this package runs in parallel.
func setRepoFanoutBounds(t *testing.T, claimed, ceiling time.Duration) {
	t.Helper()
	wasClaimed, wasCeiling := repoFanoutTimeout, repoFanoutCeiling
	repoFanoutTimeout, repoFanoutCeiling = claimed, ceiling
	t.Cleanup(func() { repoFanoutTimeout, repoFanoutCeiling = wasClaimed, wasCeiling })
}

// shortenRepoFanoutTimeout sets both to the same d, for cases about what a fan-out
// does when its budget runs out, not which budget it was.
func shortenRepoFanoutTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	setRepoFanoutBounds(t, d, d)
}

// The slow fan-out most cases below run: ten accounts that each take half a second,
// against a deadline that fits three of them. The claimed branch asks all accounts at
// once, so the cases about the total put accounts on both sides of the budget.
// deadlineTestSlowAccount is the far side: three deadlines, which no amount of
// overlapping fits inside one.
const (
	deadlineTestAccount     = 500 * time.Millisecond
	deadlineTestDeadline    = 1800 * time.Millisecond
	deadlineTestSlowAccount = 3 * deadlineTestDeadline
)

// slowAccounts makes each of the first n connected accounts take d to hand back its
// repository page: a GitHub answering slowly rather than refusing, which carries no
// status for ghapp.InstallationFault to read and is nobody's fault.
func slowAccounts(g *githubBox, n int, d time.Duration) {
	slowAccountsFrom(g, 1, n, d)
}

// slowAccountsFrom is the same for accounts first through last, so a load can have
// some accounts inside its budget and some outside it. A fan-out that asks them
// together is only cut where the accounts differ; one delay for all ten either fits
// or none of it does.
func slowAccountsFrom(g *githubBox, first, last int, d time.Duration) {
	for i := first; i <= last; i++ {
		id, _, _ := fanoutInstallation(i)
		g.delayRepos[id] = d
	}
}

// TestTheFanoutStopsAtItsDeadlineWithWhatItHasSoFar: the load runs under one
// deadline, and what it has when the deadline arrives is the answer. Without it,
// ten accounts at ghapp's 30-second per-call timeout would hold a connection for
// minutes.
//
// Half the accounts sit inside the budget and half sit three deadlines outside it.
// Ten accounts at one delay is a load the budget either covers or does not, with no
// partial answer to check.
func TestTheFanoutStopsAtItsDeadlineWithWhatItHasSoFar(t *testing.T) {
	const answering = fanoutAccounts / 2
	if deadlineTestAccount >= deadlineTestDeadline || deadlineTestSlowAccount <= deadlineTestDeadline {
		t.Fatalf("%v and %v want to straddle the %v budget: a load whose accounts are all on one side "+
			"of the deadline cannot come back part answered", deadlineTestAccount,
			deadlineTestSlowAccount, deadlineTestDeadline)
	}
	shortenRepoFanoutTimeout(t, deadlineTestDeadline)
	w := newFanoutWorld(t)
	slowAccounts(w.gh, answering, deadlineTestAccount)
	slowAccountsFrom(w.gh, answering+1, fanoutAccounts, deadlineTestSlowAccount)

	start := time.Now()
	code, got, unreachable := w.repoList(t)
	elapsed := time.Since(start)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d after %v, want 200: running out of time is not a reason to "+
			"throw away the accounts that answered inside it", code, elapsed)
	}
	if ceiling := 2 * deadlineTestDeadline; elapsed > ceiling {
		t.Errorf("the load took %v, want under %v: %d accounts still holding their page at %v each is "+
			"a connection held that long unless something bounds the load, and bounding each leg does "+
			"not bound the product", elapsed, ceiling, fanoutAccounts-answering, deadlineTestSlowAccount)
	}
	if len(got) != answering {
		t.Fatalf("the repo list = %v, want the %d accounts that answered inside the budget: a deadline "+
			"that keeps nothing is the 500 this replaced, and one that keeps everything did not fire",
			got, answering)
	}
	if len(got)+len(unreachable) != fanoutAccounts {
		t.Errorf("%d repositories and %d unreachable accounts, want %d between them: an account the "+
			"deadline arrived before is missing from the answer, not absent from the team",
			len(got), len(unreachable), fanoutAccounts)
	}
	for _, u := range unreachable {
		if u.Reason != reasonAccountTimedOut {
			t.Errorf("%s came back %q, want %q: GitHub never said anything about this account, so "+
				"telling somebody to reconnect it or to wait out its rate limit sends them after a "+
				"problem that is ours", u.Account, u.Reason, reasonAccountTimedOut)
		}
	}
	if w.gh.answeredCount() != answering {
		t.Errorf("%d of %d accounts handed back a page, want %d: the deadline stops the load waiting, "+
			"and a load that waited for all ten and then called half of them timed out is a relabelling "+
			"rather than a deadline", w.gh.answeredCount(), fanoutAccounts, answering)
	}
}

// TestAFanoutThatFitsInsideItsDeadlineIsNotCutShort is the control for the case
// above. Ten healthy accounts well inside the budget hand back ten repositories and
// name nobody, so a deadline that fires on a healthy load cannot pass here.
func TestAFanoutThatFitsInsideItsDeadlineIsNotCutShort(t *testing.T) {
	shortenRepoFanoutTimeout(t, deadlineTestDeadline)
	w := newFanoutWorld(t)
	slowAccounts(w.gh, fanoutAccounts, deadlineTestDeadline/(4*fanoutAccounts))

	code, got, unreachable := w.repoList(t)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d, want 200", code)
	}
	if len(got) != fanoutAccounts {
		t.Errorf("the repo list = %v, want all %d: this load spends a quarter of its budget and "+
			"nothing about it is broken", got, fanoutAccounts)
	}
	if len(unreachable) != 0 {
		t.Errorf("unreachable = %+v, want none: every account answered, and naming one anyway puts a "+
			"sentence about a missing account on a screen with nothing missing from it", unreachable)
	}
}

// TestTheFanoutDeadlineSitsBetweenTheMeasurementAndTheBalancer asserts the bounds on
// the deadline, so moving the constant cannot pass unnoticed. The floor is what a
// healthy team at the cap really costs; the ceiling is the first thing above us that
// would answer 504 rather than wait for our partial list.
func TestTheFanoutDeadlineSitsBetweenTheMeasurementAndTheBalancer(t *testing.T) {
	floor := maxClaimedInstallations * slowestMeasuredAccount
	if repoFanoutTimeout <= floor {
		t.Errorf("repoFanoutTimeout = %v, want more than %v: %d accounts at the slowest round trip "+
			"we measured is what a team at the cap pays on a cold process, and a deadline under "+
			"that truncates a list with nothing wrong with it and blames the accounts it dropped",
			repoFanoutTimeout, floor, maxClaimedInstallations)
	}
	if repoFanoutTimeout >= balancerIdleTimeout {
		t.Errorf("repoFanoutTimeout = %v, want under the balancer's %v: past that the balancer decides "+
			"and the caller gets its 504 instead of our list, with none of the accounts named",
			repoFanoutTimeout, balancerIdleTimeout)
	}
}

// TestTheTriggerGateDoesNotBlameTheCallerForOurOwnDeadline: a repo whose account the
// deadline arrived before is missing from the list for a reason unrelated to the
// caller. The gate still fails closed, with no trigger, but answers 503 (try again)
// rather than 403.
//
// One account is slow rather than ten, so the answer holds one account that certainly
// went unread and nine that certainly did not.
func TestTheTriggerGateDoesNotBlameTheCallerForOurOwnDeadline(t *testing.T) {
	shortenRepoFanoutTimeout(t, deadlineTestDeadline)
	w := newFanoutWorld(t)
	last, lastLogin, lastRepo := fanoutInstallation(fanoutAccounts)
	w.gh.delayRepos[last] = 2 * deadlineTestDeadline
	code, body := w.createGithubTrigger(t, lastRepo)

	if code == http.StatusOK {
		t.Fatalf("binding %s succeeded from a list the deadline cut before reaching it: a repo no "+
			"account showed us must not become a trigger because we ran out of time looking", lastRepo)
	}
	if code != http.StatusServiceUnavailable {
		t.Errorf("binding %s from a list our deadline cut = %d %s, want 503: the caller is being asked "+
			"to try again, not told the repo is not theirs", lastRepo, code, body)
	}
	if !strings.Contains(body, lastLogin) {
		t.Errorf("the refusal reads %s and never names %s, so nobody reading it can tell which account "+
			"went unread", body, lastLogin)
	}
}

// TestADeadlineThatCutTheLoadSaysSoInTheBoxsOwnLog: the browser gets
// gitAccountNotice.ts's sentence about a short list, so the server log has to record
// it too, or a load three accounts short reads the same from outside as a box with
// three accounts installed. On an auth-off box that is the steady state past about
// twenty-eight accounts.
//
// Both branches are covered so one wording serves both: a line that says "claimed" on
// one and something else on the other is two things to grep for.
func TestADeadlineThatCutTheLoadSaysSoInTheBoxsOwnLog(t *testing.T) {
	const (
		answering = fanoutAccounts / 2
		unread    = fanoutAccounts - answering
	)
	for _, tc := range []struct {
		branch string
		world  func(t *testing.T) (*githubBox, func(t *testing.T) (int, []string, []unreachableAccount))
	}{
		{"claimed", func(t *testing.T) (*githubBox, func(*testing.T) (int, []string, []unreachableAccount)) {
			w := newFanoutWorld(t)
			return w.gh, w.repoList
		}},
		{"auth-off", func(t *testing.T) (*githubBox, func(*testing.T) (int, []string, []unreachableAccount)) {
			w := newSingleTenantWorld(t)
			return w.gh, w.repoList
		}},
	} {
		t.Run(tc.branch, func(t *testing.T) {
			shortenRepoFanoutTimeout(t, deadlineTestDeadline)
			logged := captureRepoFanoutLog(t)
			gh, repoList := tc.world(t)
			slowAccounts(gh, answering, deadlineTestAccount)
			slowAccountsFrom(gh, answering+1, fanoutAccounts, deadlineTestSlowAccount)

			code, got, unreachable := repoList(t)
			if code != http.StatusOK {
				t.Fatalf("GET /api/git/repos = %d, want 200", code)
			}
			if len(got) != answering || len(unreachable) != unread {
				t.Fatalf("%d repositories and %d unreachable accounts, want %d and %d: this case is "+
					"about what a cut load records, so it has to be one", len(got), len(unreachable),
					answering, unread)
			}

			line := logged.String()
			if line == "" {
				t.Fatalf("%d of %d accounts went unread and the box logged nothing: a load that came "+
					"back short and a box with fewer accounts installed look the same from outside, and "+
					"the auth-off one has no telemetry, no accounts table and nobody to tell",
					unread, fanoutAccounts)
			}
			for _, want := range []string{tc.branch, "ran out of time"} {
				if !strings.Contains(line, want) {
					t.Errorf("the log reads %q and never says %q: whoever reads it has to know which "+
						"fan-out this was before the number means anything", strings.TrimSpace(line), want)
				}
			}
			for _, want := range []string{
				strconv.Itoa(unread) + " of " + strconv.Itoa(fanoutAccounts),
				strconv.Itoa(answering) + " answered",
			} {
				if !strings.Contains(line, want) {
					t.Errorf("the log reads %q and never says %q: a line that says the deadline fired "+
						"without saying how much of the list it took is not the measurement",
						strings.TrimSpace(line), want)
				}
			}
		})
	}
}

// TestAFanoutNothingWasCutFromLogsNothing is the control for the case above. Every
// account answers well inside the budget, so there is no event, and a line written
// anyway would bury the real ones.
func TestAFanoutNothingWasCutFromLogsNothing(t *testing.T) {
	shortenRepoFanoutTimeout(t, deadlineTestDeadline)
	logged := captureRepoFanoutLog(t)
	w := newFanoutWorld(t)
	slowAccounts(w.gh, fanoutAccounts, deadlineTestDeadline/(4*fanoutAccounts))

	code, got, unreachable := w.repoList(t)
	if code != http.StatusOK || len(got) != fanoutAccounts || len(unreachable) != 0 {
		t.Fatalf("GET /api/git/repos = %d with %d repositories and %+v unreachable, want a whole list: "+
			"a control that was itself cut controls nothing", code, len(got), unreachable)
	}
	if line := logged.String(); line != "" {
		t.Errorf("a load with nothing wrong with it logged %q, want silence: the line is the event, and "+
			"one written on every load is a heartbeat to grep past", strings.TrimSpace(line))
	}
}
