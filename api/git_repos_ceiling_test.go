// What bounds the fan-out on the auth-off branch, where the account count is GitHub's. A
// claimed fan-out spends repoFanoutTimeout, the cap times a measured price, which means
// something because the cap bounds that walk. An auth-off one spends repoFanoutCeiling,
// how long the load may hold a connection, the only question with an answer when the width
// comes from elsewhere. The cases run wider than the cap, which no other file here can,
// and each asserts its own premise first: a load that fits the budget it outgrew says
// nothing.

package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/dagweave/dagweave/ghapp"
)

// The measured cost of one account. cold is the medians of the repository page and of the
// token mint in front of it, which is what the first load of the hour pays on each
// account; warm is the page alone, which every later load pays; slowest is the slowest
// sample of each.
const (
	coldMeasuredAccount    = 655*time.Millisecond + 222*time.Millisecond
	warmMeasuredAccount    = 655 * time.Millisecond
	slowestMeasuredAccount = 709*time.Millisecond + 254*time.Millisecond
)

// The two things above the loop that act on their own if it takes too long.
// balancerIdleTimeout is a common load balancer idle timeout; ghappCallTimeout is
// httpTimeout in ghapp/ghapp.go, written out here because this file needs the number.
const (
	balancerIdleTimeout = 50 * time.Second
	ghappCallTimeout    = 30 * time.Second
)

// wideFanoutAccounts is an auth-off server with three times the cap installed on it, as a
// GitHub org admin could arrange. Only the auth-off branch can be in this shape: nothing
// is claimed there, so nothing is capped.
const wideFanoutAccounts = 30

// TestTheCeilingIsNotTheCapsArithmeticAndIsBoundedByWhatWouldActFirst is where the number
// comes from. The branch's account count is GitHub's, so the ceiling cannot be an account
// count times a price; it sits under both of the things that would otherwise end the load
// first.
func TestTheCeilingIsNotTheCapsArithmeticAndIsBoundedByWhatWouldActFirst(t *testing.T) {
	if repoFanoutCeiling <= repoFanoutTimeout {
		t.Errorf("repoFanoutCeiling = %v and repoFanoutTimeout = %v, want the ceiling to be the larger: "+
			"the branch with a cap in front of it walks at most %d accounts and the branch without one "+
			"walks whatever GitHub returns, so giving the second no more than the first is the bug this "+
			"is about with a new name", repoFanoutCeiling, repoFanoutTimeout, maxClaimedInstallations)
	}
	if repoFanoutCeiling >= ghappCallTimeout {
		t.Errorf("repoFanoutCeiling = %v, want under ghapp's %v per-call timeout: past that a first "+
			"account that hangs is cut by the http client instead, which returns an error with no status "+
			"on it, and a statusless error is the whole-list 500 rather than one account named",
			repoFanoutCeiling, ghappCallTimeout)
	}
	if repoFanoutCeiling >= balancerIdleTimeout {
		t.Errorf("repoFanoutCeiling = %v, want under the balancer's %v: past that the balancer decides "+
			"and the caller gets its 504 instead of our list, with none of the accounts named",
			repoFanoutCeiling, balancerIdleTimeout)
	}
}

// TestTheCeilingCoversTheLoadsTheCapsBudgetTruncated: the cap's 18 s budget bought about
// twenty cold accounts and about twenty-seven warm, so an auth-off server past twenty
// would be short on the first load of every hour and one past twenty-seven on every load.
// Both loads fit the ceiling, and each case fails its own premise if its width was one the
// cap's budget already covered.
//
// The widths are serial ones and the fan-out is concurrent, so this records where the
// ceiling sits against a serial walk, not a load anybody pays. It stays because 25 s is
// what an installation deep enough to page gets, and anyone lowering it to the cap's 18
// needs these two widths.
func TestTheCeilingCoversTheLoadsTheCapsBudgetTruncated(t *testing.T) {
	for _, tc := range []struct {
		accounts int
		each     time.Duration
		when     string
	}{
		{21, coldMeasuredAccount, "the first load of the hour, when every account's token is minted"},
		{wideFanoutAccounts, warmMeasuredAccount, "every load after the first, with the hour's tokens cached"},
	} {
		cost := time.Duration(tc.accounts) * tc.each
		if cost <= repoFanoutTimeout {
			t.Fatalf("%d accounts at %v is %v, which repoFanoutTimeout's %v already covered: a width the "+
				"old budget did not truncate says nothing about the one that replaced it",
				tc.accounts, tc.each, cost, repoFanoutTimeout)
		}
		if cost >= repoFanoutCeiling {
			t.Errorf("%d accounts at %v is %v and the ceiling is %v, so on %s the list is short and says "+
				"so: an auth-off box has nothing between it and the number of accounts GitHub names, and "+
				"the ceiling is the whole of what it gets", tc.accounts, tc.each, cost, repoFanoutCeiling,
				tc.when)
		}
	}
}

// TestAnAuthOffBoxWiderThanTheCapKeepsEveryAccount: thirty installations that together
// cost more than a ten-account budget allows and less than the ceiling. With the cap's
// budget the load would return a third of the list with twenty accounts named as unread,
// every time.
//
// One account costs more than the whole claimed budget, so the arrangement is not thirty
// cheap accounts adding up past it. The installations are asked concurrently, so a load of
// any width costs about one account's round trip, and a budget it outgrows has to be one a
// single round trip already outgrows.
func TestAnAuthOffBoxWiderThanTheCapKeepsEveryAccount(t *testing.T) {
	const (
		perAccount = 700 * time.Millisecond
		claimed    = 500 * time.Millisecond
		ceiling    = 4 * time.Second
	)
	if perAccount <= claimed {
		t.Fatalf("one account at %v fits inside the %v budget this is meant to have outgrown: the "+
			"installations are asked together, so a load the old budget covered anyway proves nothing",
			perAccount, claimed)
	}
	setRepoFanoutBounds(t, claimed, ceiling)
	w := newWideSingleTenantWorld(t, wideFanoutAccounts)
	slowAccounts(w.gh, wideFanoutAccounts, perAccount)

	code, got, unreachable := w.repoList(t)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d, want 200", code)
	}
	if len(got) != wideFanoutAccounts {
		t.Errorf("the repo list = %d repositories, want all %d: the accounts are GitHub's to count and "+
			"the cap counts rows this box does not write, so a budget sized off the cap leaves this list "+
			"short of accounts nothing was wrong with", len(got), wideFanoutAccounts)
	}
	if len(unreachable) != 0 {
		t.Errorf("unreachable = %+v, want none: every installation answered, and naming one anyway puts a "+
			"sentence about an account we ran out of time on beside a list nothing is missing from",
			unreachable)
	}
	if w.gh.askedCount() != wideFanoutAccounts {
		t.Errorf("GitHub was asked about %d of %d installations, want all of them",
			w.gh.askedCount(), wideFanoutAccounts)
	}
}

// TestAnAuthOffFanoutStopsAtTheCeilingHoweverManyAccountsGitHubNames is the other half,
// the one that would pass by doing nothing. GET /app/installations does not page, so the
// width can reach a hundred before anything of ours is consulted; a budget that grew with
// it would leave an unbounded input in front of a deadline, and a load nobody cuts holds a
// connection as long as GitHub takes. Forty installations against a ceiling that fits a
// quarter of them give half of the list with the rest named.
//
// Half the installations sit inside the ceiling and half three ceilings outside it. Calls
// overlap, so forty accounts at one delay would be a load the ceiling either covers or
// does not, with no partial answer to check. The forty do not fit the pool, so the tail
// never gets a slot and must be named too.
func TestAnAuthOffFanoutStopsAtTheCeilingHoweverManyAccountsGitHubNames(t *testing.T) {
	const (
		accounts   = 40
		answering  = accounts / 2
		quick      = 50 * time.Millisecond
		claimed    = 5 * time.Second
		ceiling    = 700 * time.Millisecond
		perAccount = 3 * ceiling
	)
	if quick >= ceiling || perAccount <= ceiling {
		t.Fatalf("accounts at %v and %v want to straddle the %v ceiling: a load whose installations are "+
			"all on one side of it cannot come back part answered", quick, perAccount, ceiling)
	}
	if accounts <= ghapp.RepoFanoutConcurrency {
		t.Fatalf("%d installations fit the box's %d slots, so none of them is left queued: the accounts "+
			"this case is about include the ones nobody ever got to",
			accounts, ghapp.RepoFanoutConcurrency)
	}
	setRepoFanoutBounds(t, claimed, ceiling)
	w := newWideSingleTenantWorld(t, accounts)
	slowAccounts(w.gh, answering, quick)
	slowAccountsFrom(w.gh, answering+1, accounts, perAccount)

	start := time.Now()
	code, got, unreachable := w.repoList(t)
	elapsed := time.Since(start)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d after %v, want 200: running out of time is not a reason to "+
			"throw away the installations that answered inside it", code, elapsed)
	}
	if bound := 2 * ceiling; elapsed > bound {
		t.Errorf("the load took %v, want under %v: %d installations still holding their page at %v each "+
			"is a connection held that long unless the ceiling stops the walk, and the number of "+
			"installations is GitHub's", elapsed, bound, accounts-answering, perAccount)
	}
	if len(got) != answering {
		t.Errorf("the repo list = %d repositories, want the %d that answered inside the ceiling",
			len(got), answering)
	}
	if len(got) == 0 || len(got) >= accounts {
		t.Fatalf("the repo list = %d repositories, want some but not all %d: keeping nothing is a 500, "+
			"and keeping everything means nothing bounded a width nothing of ours "+
			"bounds", len(got), accounts)
	}
	if len(got)+len(unreachable) != accounts {
		t.Errorf("%d repositories and %d unreachable installations, want %d between them: an installation "+
			"the ceiling arrived before is missing from the answer, not absent from the box",
			len(got), len(unreachable), accounts)
	}
	for _, u := range unreachable {
		if u.Reason != reasonAccountTimedOut {
			t.Errorf("%s came back %q, want %q: nobody asked GitHub anything about this installation, so "+
				"there is no refusal to wait out and no App to reconnect", u.Account, u.Reason,
				reasonAccountTimedOut)
		}
	}
}

// TestTheClaimedFanoutStillSpendsTheCapsBudgetAndNotTheCeiling is the control the three
// above need. The claimed branch walks rows the cap bounds, so its deadline derives from
// the cap and it must not start spending the other: accounts that fit the ceiling and not
// the cap's budget come back short.
//
// Half the accounts sit between the two numbers and half under both, because the claimed
// fan-out asks them at once: a load where every account costs the same is one both budgets
// agree about, and could not say which was spent.
func TestTheClaimedFanoutStillSpendsTheCapsBudgetAndNotTheCeiling(t *testing.T) {
	const (
		quick      = 50 * time.Millisecond
		perAccount = 1500 * time.Millisecond
		claimed    = 500 * time.Millisecond
		ceiling    = 4 * time.Second
		answering  = fanoutAccounts / 2
	)
	if quick >= claimed || perAccount <= claimed || perAccount >= ceiling {
		t.Fatalf("accounts at %v and %v want to straddle the %v budget and both sit under the %v "+
			"ceiling: only a load the two numbers disagree about can say which of them was spent",
			quick, perAccount, claimed, ceiling)
	}
	setRepoFanoutBounds(t, claimed, ceiling)
	w := newFanoutWorld(t)
	slowAccounts(w.gh, answering, quick)
	slowAccountsFrom(w.gh, answering+1, fanoutAccounts, perAccount)

	code, got, unreachable := w.repoList(t)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d, want 200", code)
	}
	if len(got) != answering {
		t.Fatalf("the repo list = %v, want the %d accounts under both numbers: a team's claimed accounts "+
			"are bounded by the cap, so their fan-out is bounded by the cap's arithmetic, and handing it "+
			"the ceiling instead gives a ten-account load a budget sized for a width nobody set",
			got, answering)
	}
	if len(got)+len(unreachable) != fanoutAccounts {
		t.Errorf("%d repositories and %d unreachable accounts, want %d between them",
			len(got), len(unreachable), fanoutAccounts)
	}
}
