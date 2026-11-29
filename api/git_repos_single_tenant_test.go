// The same failure on a box with no installation rows of its own: auth off, so
// callerRepos takes ghapp.AccessibleRepos and every account login comes from
// GET /app/installations. That one call cannot be made partial, and most of this
// file holds the line between it and the walk it feeds. Every world fans out through
// a real *ghapp.Client to a stand-in GitHub, because the split is read off the status
// GitHub sent and a double returning errors.New classifies as global, passing every
// partial case by never reaching one.

package api

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

// appInstallationList stands in for GET /app/installations, which on an auth-off
// box is the only place the account logins come from. status makes GitHub refuse it
// and delay holds it open past the fan-out's budget, the two ways it fails with
// nothing to be partial about; calls counts how often it was asked, since a walk that
// never started is the proof of that. accounts is how many installations it names,
// which on this box is the whole width of the fan-out and is not bounded by anything
// of ours.
type appInstallationList struct {
	mu       sync.Mutex
	accounts int
	status   int
	delay    time.Duration
	calls    int
}

func (a *appInstallationList) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.calls++
	status, delay := a.status, a.delay
	a.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	if status != 0 {
		http.Error(w, `{"message":"no"}`, status)
		return
	}
	rows := make([]string, 0, a.accounts)
	for n := 1; n <= a.accounts; n++ {
		id, login, _ := fanoutInstallation(n)
		rows = append(rows, fmt.Sprintf(`{"id":%d,"account":{"login":%q}}`, id, login))
	}
	fmt.Fprintf(w, "[%s]", strings.Join(rows, ","))
}

func (a *appInstallationList) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

// singleTenantWorld is an auth-off server whose App is installed on fanoutAccounts
// accounts, all healthy until a test breaks one. The store holds no installation
// rows, so nothing here can pass by accidentally taking the auth-on branch, which on
// an empty store reaches no account at all.
type singleTenantWorld struct {
	srv       *Server
	st        *store.Memory
	gh        *githubBox
	list      *appInstallationList
	workflow  string
	connector string
}

func newSingleTenantWorld(t *testing.T) *singleTenantWorld {
	t.Helper()
	return newWideSingleTenantWorld(t, fanoutAccounts)
}

// newWideSingleTenantWorld is the same box with accounts installations rather than
// the cap's ten, a shape only this branch can be in: nothing here claims anything,
// so nothing is capped.
func newWideSingleTenantWorld(t *testing.T, accounts int) *singleTenantWorld {
	t.Helper()
	gh := newGithubBox()
	list := &appInstallationList{accounts: accounts}
	// The App-level list in front; the longer mint path falls through behind it.
	mux := http.NewServeMux()
	mux.Handle("GET /app/installations", list)
	mux.Handle("/", gh.handler())
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	key := fanoutKey()
	client, err := ghapp.New(ghapp.Config{
		AppID:      "4288517",
		PrivateKey: pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
		BaseURL:    ts.URL,
	})
	if err != nil {
		t.Fatalf("ghapp.New: %v", err)
	}

	st := store.NewMemory()
	// Auth nil is the arrangement: multiTenant() is false, so AccessibleRepos runs.
	s := &Server{
		Store: st, Connectors: st, Runs: st, Triggers: st, Installations: st,
		Audit: st, Dispatcher: NewDispatcher(), GitHubApp: client,
	}
	if s.multiTenant() {
		t.Fatal("this world is multi-tenant, so it exercises the fan-out the other file already covers")
	}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	return &singleTenantWorld{srv: s, st: st, gh: gh, list: list, workflow: wfID, connector: connID}
}

// repoList is what GET /api/git/repos answers a box with nobody signed in.
func (w *singleTenantWorld) repoList(t *testing.T) (int, []string, []unreachableAccount) {
	t.Helper()
	return repoListAs(t, w.srv, httptest.NewRequest(http.MethodGet, "/api/git/repos", nil))
}

// createGithubTrigger binds the box's one workflow to repo.
func (w *singleTenantWorld) createGithubTrigger(t *testing.T, repo string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	body := githubTriggerBody(w.workflow, w.connector, repo)
	w.srv.createTrigger(rec, httptest.NewRequest(http.MethodPost, "/api/triggers", strings.NewReader(body)))
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// TestASingleTenantBoxKeepsTheInstallationsThatAnswered: two installations on one
// auth-off box, one of them uninstalled, must not mean no repo dropdown at all; with
// ten, nine survive the tenth. The logins come out of GET /app/installations, which
// answered before the walk began, so the installation that failed is as nameable as
// one of our own rows.
func TestASingleTenantBoxKeepsTheInstallationsThatAnswered(t *testing.T) {
	last, lastLogin, lastRepo := fanoutInstallation(fanoutAccounts)
	for _, tc := range []struct {
		name   string
		bust   func(g *githubBox)
		reason string
	}{
		{"the app was uninstalled between the list and the walk, so the token mint 404s", func(g *githubBox) {
			g.mintStatus[last] = http.StatusNotFound
		}, reasonAccountUninstalled},
		{"the installation is suspended, so its repository page 403s", func(g *githubBox) {
			g.reposStatus[last] = http.StatusForbidden
		}, reasonAccountRefused},
		{"the installation's rate limit is spent, so its repository page 429s", func(g *githubBox) {
			g.reposStatus[last] = http.StatusTooManyRequests
		}, reasonAccountRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newSingleTenantWorld(t)
			tc.bust(w.gh)

			code, got, unreachable := w.repoList(t)
			if code != http.StatusOK {
				t.Fatalf("GET /api/git/repos = %d with %d of %d installations answering, want 200: one "+
					"installation's failure is not the box's", code, fanoutAccounts-1, fanoutAccounts)
			}
			if want := fanoutRepos(fanoutAccounts - 1); !slices.Equal(got, want) {
				t.Errorf("the repo list = %v, want %v: the installations that answered keep their repositories",
					got, want)
			}
			if slices.Contains(got, lastRepo) {
				t.Errorf("the repo list carries %s from an installation that never answered", lastRepo)
			}
			if len(unreachable) != 1 || unreachable[0].Account != lastLogin {
				t.Fatalf("unreachable = %+v, want exactly %s: the login came back with the installation "+
					"list, so there is no excuse for a short list that cannot say what is missing",
					unreachable, lastLogin)
			}
			if unreachable[0].Reason != tc.reason {
				t.Errorf("unreachable[0].Reason = %q, want %q: reconnecting an account and waiting out a "+
					"refusal are different things to be told to do", unreachable[0].Reason, tc.reason)
			}
			if w.gh.askedCount() != fanoutAccounts {
				t.Errorf("GitHub was asked about %d installations, want %d: nine surviving proves nothing "+
					"unless all ten were tried", w.gh.askedCount(), fanoutAccounts)
			}
		})
	}
}

// TestASingleTenantFailureThatMightBeOursTakesTheWholeListDown: the same rule as on
// the auth-on branch. Nine installations answer and the tenth fails in a way that
// says nothing about the tenth (our App JWT rejected, or nothing on the wire at all),
// and serving the nine past it would report an outage as a box with fewer
// repositories than it has.
//
// The fault is armed on the tenth installation rather than on a count of answers,
// because the walk asks all ten at once and the count is zero when every one is
// armed against it. The join is what keeps the nine there to be thrown away, and the
// premise below checks that.
func TestASingleTenantFailureThatMightBeOursTakesTheWholeListDown(t *testing.T) {
	last, _, _ := fanoutInstallation(fanoutAccounts)
	for _, tc := range []struct {
		name string
		bust func(g *githubBox)
	}{
		{"the App JWT is rejected, which is our key and not their installation", func(g *githubBox) {
			g.mintStatus[last] = http.StatusUnauthorized
		}},
		{"nothing answers at all, which carries no status to read", func(g *githubBox) {
			g.dropRepos[last] = true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newSingleTenantWorld(t)
			tc.bust(w.gh)

			code, got, unreachable := w.repoList(t)
			if code != http.StatusInternalServerError {
				t.Fatalf("GET /api/git/repos = %d %v (unreachable %+v), want 500: a failure that would "+
					"answer the same for every installation is not one installation's, and serving the "+
					"rest of the list past it hides an outage behind a shorter dropdown",
					code, got, unreachable)
			}
			if w.gh.answeredCount() != fanoutAccounts-1 || w.gh.askedCount() != fanoutAccounts {
				t.Errorf("%d of %d installations answered and %d were asked, want %d and %d: a whole "+
					"failure proves nothing unless there were healthy installations for it to throw away",
					w.gh.answeredCount(), fanoutAccounts, w.gh.askedCount(), fanoutAccounts-1, fanoutAccounts)
			}
		})
	}
}

// TestTheInstallationListItselfIsNobodysAccountToBlame: here the logins arrive with
// the walk's own first call, unlike the auth-on path where they are ours and survive
// any answer GitHub gives. When that call fails there is no account to name and no
// repository to keep, so the three statuses InstallationFault reads as one
// installation's are nobody's here: GET /app/installations names no installation. It
// is a 500, and the walk never starts.
func TestTheInstallationListItselfIsNobodysAccountToBlame(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			w := newSingleTenantWorld(t)
			w.list.status = status

			code, got, unreachable := w.repoList(t)
			if code != http.StatusInternalServerError {
				t.Fatalf("GET /api/git/repos with GET /app/installations answering %d = %d %v "+
					"(unreachable %+v), want 500: a status that belongs to one installation when an "+
					"installation was asked belongs to nobody when the App was", status, code, got, unreachable)
			}
			if w.list.callCount() != 1 {
				t.Errorf("the installation list was asked %d times, want 1", w.list.callCount())
			}
			if w.gh.askedCount() != 0 {
				t.Errorf("GitHub was asked about %d installations after the list refused, want 0: there "+
					"was no partial answer on offer, because there was nothing to be partial about",
					w.gh.askedCount())
			}
		})
	}
}

// TestTheSingleTenantTriggerGateAsksTheSameQuestion: the gate reads the same list,
// so an auth-off box gets the same asymmetry once the list can be short. A hit is
// complete evidence, since an installation that answered named the repo. A miss is
// not: it is the 503 that asks for a retry and says which account went quiet.
func TestTheSingleTenantTriggerGateAsksTheSameQuestion(t *testing.T) {
	last, lastLogin, lastRepo := fanoutInstallation(fanoutAccounts)
	_, _, firstRepo := fanoutInstallation(1)

	w := newSingleTenantWorld(t)
	w.gh.mintStatus[last] = http.StatusNotFound

	if code, body := w.createGithubTrigger(t, firstRepo); code != http.StatusOK {
		t.Fatalf("binding %s while %s is unreachable = %d %s, want 200: the installation that holds it "+
			"answered, and no installation that stayed silent can unname it", firstRepo, lastLogin, code, body)
	}

	code, body := w.createGithubTrigger(t, lastRepo)
	if code == http.StatusOK {
		t.Fatalf("binding %s succeeded from a list that never contained it: the receiver fires on "+
			"full_name across every owner, so a repo nobody showed us must not become a trigger", lastRepo)
	}
	if code != http.StatusServiceUnavailable {
		t.Errorf("binding %s from an incomplete list = %d %s, want 503: the caller is being asked to "+
			"retry, not told they were wrong", lastRepo, code, body)
	}
	if !strings.Contains(body, lastLogin) {
		t.Errorf("the refusal reads %s and never names %s: whoever reads it has to know which account "+
			"went missing before they can do anything about it", body, lastLogin)
	}
}

// TestASingleTenantRepoNoInstallationNamedIsStillRefused is the control for the test
// above: with all ten installations answering, a repo none of them reaches is refused
// as usual. A gate that answers 503 to everything is not a gate.
func TestASingleTenantRepoNoInstallationNamedIsStillRefused(t *testing.T) {
	w := newSingleTenantWorld(t)

	code, body := w.createGithubTrigger(t, "somebody-else/private")
	if code != http.StatusForbidden {
		t.Fatalf("binding a repo no installation reaches, with all %d answering = %d %s, want 403",
			fanoutAccounts, code, body)
	}
	if !strings.Contains(body, "not in your installed repositories") {
		t.Errorf("the refusal reads %s, want the out-of-scope wording: every installation answered, so "+
			"nothing about this is transient", body)
	}
}

// TestASingleTenantDeadlineKeepsTheInstallationsThatAnswered: AccessibleRepos has no
// way to say "I read three of them", so a cut call would come back as an error with
// no status, InstallationFault would answer false, and the three would go out with it.
//
// Half the installations sit inside the budget and half sit three budgets outside it,
// so the accounts under test really do answer before the clock arrives and really are
// there to be thrown away. A load that would have finished inside its deadline proves
// nothing, and ten installations at one delay is a load the budget either covers or
// does not.
func TestASingleTenantDeadlineKeepsTheInstallationsThatAnswered(t *testing.T) {
	const answering = fanoutAccounts / 2
	if deadlineTestAccount >= deadlineTestDeadline || deadlineTestSlowAccount <= deadlineTestDeadline {
		t.Fatalf("%v and %v want to straddle the %v budget: a load whose installations are all on one "+
			"side of the deadline cannot come back part answered", deadlineTestAccount,
			deadlineTestSlowAccount, deadlineTestDeadline)
	}
	shortenRepoFanoutTimeout(t, deadlineTestDeadline)
	w := newSingleTenantWorld(t)
	slowAccounts(w.gh, answering, deadlineTestAccount)
	slowAccountsFrom(w.gh, answering+1, fanoutAccounts, deadlineTestSlowAccount)

	start := time.Now()
	code, got, unreachable := w.repoList(t)
	elapsed := time.Since(start)

	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d after %v, want 200: the installations that answered inside "+
			"the budget are the answer, and a deadline that discards them is the whole-list failure "+
			"this box has had since the deadline shipped", code, elapsed)
	}
	if ceiling := 2 * deadlineTestDeadline; elapsed > ceiling {
		t.Errorf("the load took %v, want under %v: %d installations still holding their page at %v each "+
			"is a connection held that long unless the walk stops when the budget does", elapsed, ceiling,
			fanoutAccounts-answering, deadlineTestSlowAccount)
	}
	if len(got) != answering {
		t.Fatalf("the repo list = %v, want the %d installations that answered inside the budget: keeping "+
			"nothing is the 500 this replaces, and keeping everything means the deadline never fired",
			got, answering)
	}
	if len(got)+len(unreachable) != fanoutAccounts {
		t.Errorf("%d repositories and %d unreachable installations, want %d between them: an "+
			"installation the deadline arrived before is missing from the answer, not absent from "+
			"the box", len(got), len(unreachable), fanoutAccounts)
	}
	for _, u := range unreachable {
		if u.Reason != reasonAccountTimedOut {
			t.Errorf("%s came back %q, want %q: GET /app/installations named this account and then "+
				"nobody asked GitHub anything about it, so there is no refusal to wait out and no "+
				"App to reconnect", u.Account, u.Reason, reasonAccountTimedOut)
		}
	}
	if w.gh.answeredCount() != answering {
		t.Errorf("%d of %d installations handed back a page, want %d: the deadline stops the load "+
			"waiting, and a load that waited for all ten and then called half of them timed out is a "+
			"relabelling rather than a deadline", w.gh.answeredCount(), fanoutAccounts, answering)
	}
}

// TestASingleTenantDeadlineDoesNotRelabelAnInstallationGitHubRefused is why the
// split is made inside ghapp and not at the call site. By the time the walk hands
// back, the context is done for everybody, so a call site that reads ctx.Err() would
// call the suspended installation timed out along with the ones nobody asked. The
// status GitHub really sent is what survives the walk, and a zero means nobody asked.
//
// The first installation 403s at once and the other nine are slow enough that no
// amount of overlapping fits them inside the budget, so both kinds of failure are in
// one answer and the deadline certainly fired.
func TestASingleTenantDeadlineDoesNotRelabelAnInstallationGitHubRefused(t *testing.T) {
	shortenRepoFanoutTimeout(t, deadlineTestDeadline)
	w := newSingleTenantWorld(t)
	first, firstLogin, _ := fanoutInstallation(1)
	w.gh.reposStatus[first] = http.StatusForbidden
	slowAccountsFrom(w.gh, 2, fanoutAccounts, deadlineTestSlowAccount)

	code, got, unreachable := w.repoList(t)
	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos = %d, want 200: a suspended installation and a deadline are "+
			"both survivable one at a time, so they are survivable together", code)
	}

	reason := map[string]string{}
	for _, u := range unreachable {
		reason[u.Account] = u.Reason
	}
	if reason[firstLogin] != reasonAccountRefused {
		t.Errorf("%s answered 403 before the budget was half spent and came back %q, want %q: "+
			"GitHub refused this one, and telling somebody we ran out of time reading it sends them "+
			"to wait out a clock instead of to look at a suspension", firstLogin,
			reason[firstLogin], reasonAccountRefused)
	}
	cut := 0
	for account, got := range reason {
		if account == firstLogin {
			continue
		}
		if got != reasonAccountTimedOut {
			t.Errorf("%s was cut by the deadline and came back %q, want %q", account, got,
				reasonAccountTimedOut)
		}
		cut++
	}
	if cut == 0 {
		t.Fatalf("no installation was cut by the deadline (repos %v, unreachable %+v), so the "+
			"reasons never had to be told apart and this case asserts nothing", got, unreachable)
	}
}

// TestTheInstallationListTheDeadlineCutIsStillNobodysToBePartialAbout: partial means
// the installations that answered keep their repositories. When GET
// /app/installations is what ran out of time, none did, and there is not even a list
// of names to report them missing from. Answering 200 with no repositories and nobody
// unreachable would read as "this App is installed nowhere", which is worse than the
// 500.
func TestTheInstallationListTheDeadlineCutIsStillNobodysToBePartialAbout(t *testing.T) {
	shortenRepoFanoutTimeout(t, deadlineTestDeadline)
	w := newSingleTenantWorld(t)
	// Held until the client gives up, never until a timer: a box that stalls past
	// both the budget and a short delay wakes them together, and a handler that
	// then answers 200 is a race this case is not about.
	w.list.delay = time.Hour

	code, got, unreachable := w.repoList(t)
	if code != http.StatusInternalServerError {
		t.Fatalf("GET /api/git/repos with GET /app/installations held past the budget = %d %v "+
			"(unreachable %+v), want 500: nothing was read and nobody was named, so this is zero "+
			"accounts reported as zero problems", code, got, unreachable)
	}
	if w.list.callCount() != 1 {
		t.Errorf("the installation list was asked %d times, want 1", w.list.callCount())
	}
	if w.gh.askedCount() != 0 {
		t.Errorf("GitHub was asked about %d installations after the list ran out of time, want 0: "+
			"the walk has nothing to walk", w.gh.askedCount())
	}
}
