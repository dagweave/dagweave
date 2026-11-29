// One account failing out of ten, and what the other nine are worth.
//
// Every world here fans out through a real *ghapp.Client to a stand-in GitHub,
// because the split these tests are about is read off the status GitHub answered
// with. A double returning errors.New("boom") classifies as global and passes the
// partial cases by never reaching them.

package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

// fanoutAccounts is how many GitHub accounts the team has connected: the cap, so
// that "one flaky account costs the other nine" is tested at the number a user can
// actually reach.
const fanoutAccounts = maxClaimedInstallations

// fanoutKey is the App private key, generated once because 2048-bit RSA is the
// slowest thing in this file and no test here varies anything that touches it.
var fanoutKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// fanoutInstallation is the nth connected account: its installation id, its
// login, and the one repository it reaches. The ids sit clear of the ones
// git_installations_test.go and git_installation_cap_test.go name, since all
// three share a package.
func fanoutInstallation(n int) (id int64, login string, repo string) {
	login = fmt.Sprintf("org%02d", n)
	return int64(9000 + n), login, login + "/tools"
}

// githubBox stands in for api.github.com over the two calls one repo-list load
// makes per account: the App-JWT token mint, and that installation's own
// repository page. Either can be told to answer a status instead, or to hang up
// with no status at all, which is the only way to produce the errors the
// classification actually reads.
type githubBox struct {
	mu sync.Mutex
	// mintStatus and reposStatus are the non-2xx GitHub answers, by installation.
	mintStatus  map[int64]int
	reposStatus map[int64]int
	// dropRepos hangs the repository page up mid-response: a transport failure
	// carrying no HTTP status, which is what a network fault looks like from here.
	dropRepos map[int64]bool
	// asked is every installation GitHub was contacted about, either way round.
	asked map[int64]bool
	// inFlight is the calls open right now and peak is the most there have ever
	// been at once, which is all a bound on the fan-out can be read off from outside.
	inFlight, peak int
	// delayRepos holds an installation's repository page open this long before
	// answering: the slow GitHub git_repos_deadline_test.go is about.
	delayRepos map[int64]time.Duration
	// answered counts the accounts that have handed back their repository page.
	answered int
}

func newGithubBox() *githubBox {
	return &githubBox{
		mintStatus: map[int64]int{}, reposStatus: map[int64]int{},
		dropRepos: map[int64]bool{}, asked: map[int64]bool{},
		delayRepos: map[int64]time.Duration{},
	}
}

// enter records that GitHub was contacted about id and that one more call is
// open; the returned func closes it. Both endpoints go through it, because a slot
// covers the token mint and the repository page together.
func (g *githubBox) enter(id int64) func() {
	g.mu.Lock()
	g.asked[id] = true
	g.inFlight++
	g.peak = max(g.peak, g.inFlight)
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.inFlight--
		g.mu.Unlock()
	}
}

func (g *githubBox) peakInFlight() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.peak
}

func (g *githubBox) askedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.asked)
}

func (g *githubBox) answeredCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.answered
}

// handler serves the two endpoints. The minted token carries the installation id
// so the repository page can tell whose token it is holding, exactly as a real
// installation token identifies its installation.
func (g *githubBox) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		defer g.enter(id)()
		g.mu.Lock()
		status := g.mintStatus[id]
		g.mu.Unlock()
		if status != 0 {
			http.Error(w, `{"message":"no"}`, status)
			return
		}
		fmt.Fprintf(w, `{"token":"tok-%d","expires_at":"2099-01-01T00:00:00Z"}`, id)
	})
	mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(strings.TrimPrefix(
			strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "tok-"), 10, 64)
		defer g.enter(id)()
		g.mu.Lock()
		status, drop, delay := g.reposStatus[id], g.dropRepos[id], g.delayRepos[id]
		g.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if drop {
			panic(http.ErrAbortHandler) // closes the connection without a response
		}
		if status != 0 {
			http.Error(w, `{"message":"no"}`, status)
			return
		}
		// Counted before the body goes out, so the next request cannot race it.
		g.mu.Lock()
		g.answered++
		g.mu.Unlock()
		_, login, _ := fanoutInstallation(int(id - 9000))
		fmt.Fprintf(w, `{"total_count":1,"repositories":[{"name":"tools","owner":{"login":%q},"default_branch":"main"}]}`, login)
	})
	return mux
}

// fanoutWorld is an auth-on server whose team has connected fanoutAccounts
// GitHub accounts, all of them healthy until a test breaks one.
type fanoutWorld struct {
	srv       *Server
	st        *store.Memory
	gh        *githubBox
	workflow  string
	connector string
}

func newFanoutWorld(t *testing.T) *fanoutWorld {
	t.Helper()
	gh := newGithubBox()
	ts := httptest.NewServer(gh.handler())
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
	s := &Server{
		Store: st, Connectors: st, Runs: st, Triggers: st, Installations: st,
		Audit: st, Dispatcher: NewDispatcher(), GitHubApp: client, Auth: &Auth{},
	}
	// A minute apart, so which account is the team's oldest is the fixture's to say.
	claimed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for n := 1; n <= fanoutAccounts; n++ {
		id, login, _ := fanoutInstallation(n)
		if err := st.ClaimGitHubInstallation(store.GitHubInstallation{
			ID: id, OwnerID: "acme", AccountLogin: login, ClaimedBy: "acme",
			ClaimedAt: claimed.Add(time.Duration(n) * time.Minute)}); err != nil {
			t.Fatalf("ClaimGitHubInstallation(%d): %v", id, err)
		}
	}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	connID, _ := enrolledOwnedConnector(t, st, "acme")
	wfID, err := st.Create(ir, "hello-world", "", "acme")
	if err != nil {
		t.Fatal(err)
	}
	return &fanoutWorld{srv: s, st: st, gh: gh, workflow: wfID, connector: connID}
}

// repoListAs runs GET /api/git/repos as r: the status, the repositories as
// sorted full names, and the accounts it says it could not read. Both fan-out
// worlds read the answer through here, since the shape they disagree about is
// how the list was gathered and not how it comes back.
func repoListAs(t *testing.T, s *Server, r *http.Request) (int, []string, []unreachableAccount) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.listGitRepos(rec, r)
	if rec.Code != http.StatusOK {
		return rec.Code, nil, nil
	}
	var got gitRepoListView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode repos: %v (%s)", err, rec.Body.String())
	}
	names := []string{}
	for _, rp := range got.Repos {
		names = append(names, rp.FullName)
	}
	sort.Strings(names)
	return rec.Code, names, got.Unreachable
}

// githubTriggerBody is the create body that binds workflow to repo on a push.
func githubTriggerBody(workflow, connector, repo string) string {
	return fmt.Sprintf(`{"workflowId":%q,"connectorId":%q,"namespace":"argo","type":"github",`+
		`"enabled":true,"gitRepo":%q,"gitBranch":"main","gitEvent":"push"}`, workflow, connector, repo)
}

// repoList is what GET /api/git/repos answers acme.
func (w *fanoutWorld) repoList(t *testing.T) (int, []string, []unreachableAccount) {
	t.Helper()
	return repoListAs(t, w.srv, reqAs(http.MethodGet, "", "acme"))
}

// createGithubTrigger binds acme's workflow to repo, returning status and body.
func (w *fanoutWorld) createGithubTrigger(t *testing.T, repo string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	w.srv.createTrigger(rec, reqAs(http.MethodPost, githubTriggerBody(w.workflow, w.connector, repo), "acme"))
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// fanoutRepos is every repository the first n accounts reach, sorted.
func fanoutRepos(n int) []string {
	out := []string{}
	for i := 1; i <= n; i++ {
		_, _, repo := fanoutInstallation(i)
		out = append(out, repo)
	}
	sort.Strings(out)
	return out
}

// TestTheNineAccountsThatAnsweredSurviveTheOneThatDidNot is the partial answer.
// Each case breaks the last account the way GitHub actually breaks one, and the
// other nine keep their repositories: an uninstalled or throttled account is a fact
// about that account, and failing the whole list for it would report it to the user
// as a fact about their GitHub.
func TestTheNineAccountsThatAnsweredSurviveTheOneThatDidNot(t *testing.T) {
	last, lastLogin, lastRepo := fanoutInstallation(fanoutAccounts)
	for _, tc := range []struct {
		name   string
		bust   func(g *githubBox)
		reason string
	}{
		{"the app was uninstalled, so the token mint 404s", func(g *githubBox) {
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
			w := newFanoutWorld(t)
			tc.bust(w.gh)

			code, got, unreachable := w.repoList(t)
			if code != http.StatusOK {
				t.Fatalf("GET /api/git/repos = %d with %d of %d accounts answering, want 200: "+
					"one account's failure is not the team's", code, fanoutAccounts-1, fanoutAccounts)
			}
			if want := fanoutRepos(fanoutAccounts - 1); !slices.Equal(got, want) {
				t.Errorf("the repo list = %v, want %v: the accounts that answered keep their repositories",
					got, want)
			}
			if slices.Contains(got, lastRepo) {
				t.Errorf("the repo list carries %s from an account that never answered", lastRepo)
			}
			if len(unreachable) != 1 || unreachable[0].Account != lastLogin {
				t.Fatalf("unreachable = %+v, want exactly %s: a list one account short that does not "+
					"say so is the empty list with extra steps", unreachable, lastLogin)
			}
			if unreachable[0].Reason != tc.reason {
				t.Errorf("unreachable[0].Reason = %q, want %q: reconnecting an account and waiting out a "+
					"refusal are different things to be told to do", unreachable[0].Reason, tc.reason)
			}
			if w.gh.askedCount() != fanoutAccounts {
				t.Errorf("GitHub was asked about %d accounts, want %d: nine surviving proves nothing "+
					"unless all ten were tried", w.gh.askedCount(), fanoutAccounts)
			}
		})
	}
}

// TestAFailureThatMightBeOursTakesTheWholeListDown is the other half. Nine accounts
// are healthy and answer, and the tenth fails in a way that says nothing about the
// tenth: our own App JWT rejected, or no answer at all. Degrading past either turns
// an outage into a user with fewer repositories than they have, so it is still a 500.
//
// The fault is armed on the tenth account rather than on a count of answers, because
// the claimed fan-out asks all ten at once and the count is zero when every one is
// armed against it. The load waits for every account before it decides anything,
// and the premise below checks that.
func TestAFailureThatMightBeOursTakesTheWholeListDown(t *testing.T) {
	last, _, _ := fanoutInstallation(fanoutAccounts)
	for _, tc := range []struct {
		name string
		bust func(g *githubBox)
	}{
		{"the App JWT is rejected, which is our key and not their account", func(g *githubBox) {
			g.mintStatus[last] = http.StatusUnauthorized
		}},
		{"nothing answers at all, which carries no status to read", func(g *githubBox) {
			g.dropRepos[last] = true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newFanoutWorld(t)
			tc.bust(w.gh)

			code, got, unreachable := w.repoList(t)
			if code != http.StatusInternalServerError {
				t.Fatalf("GET /api/git/repos = %d %v (unreachable %+v), want 500: a failure that would "+
					"answer the same for every account is not one account's, and serving the rest of the "+
					"list past it hides an outage behind a shorter dropdown", code, got, unreachable)
			}
			if w.gh.answeredCount() != fanoutAccounts-1 || w.gh.askedCount() != fanoutAccounts {
				t.Errorf("%d of %d accounts answered and %d were asked, want %d and %d: a whole failure "+
					"proves nothing unless there were healthy accounts for it to throw away",
					w.gh.answeredCount(), fanoutAccounts, w.gh.askedCount(), fanoutAccounts-1, fanoutAccounts)
			}
		})
	}
}

// TestEveryAccountUnreachableIsNotTheSameAsNoRepositories: when nothing answers for
// a per-account reason, the answer is still an answer: an empty list that names all
// ten accounts. If the secondary rate limit turns out to be the App's rather than
// the installation's, every account is refused at once and this is what the user
// gets, which points at the real fault instead of "you have no repositories".
func TestEveryAccountUnreachableIsNotTheSameAsNoRepositories(t *testing.T) {
	w := newFanoutWorld(t)
	for n := 1; n <= fanoutAccounts; n++ {
		id, _, _ := fanoutInstallation(n)
		w.gh.reposStatus[id] = http.StatusTooManyRequests
	}

	code, got, unreachable := w.repoList(t)
	if code != http.StatusOK {
		t.Fatalf("GET /api/git/repos with every account refused = %d, want 200 carrying the reason", code)
	}
	if len(got) != 0 {
		t.Errorf("the repo list = %v, want empty: nothing answered", got)
	}
	if len(unreachable) != fanoutAccounts {
		t.Fatalf("unreachable = %+v, want all %d accounts: an empty list with nothing beside it is the "+
			"sentence 'you have no repositories', which nobody established", unreachable, fanoutAccounts)
	}
}

// TestATriggerOnARepoAnAnsweringAccountNamedIsStillCreated is the gate's yes side.
// A hit in a short list is complete evidence: an account that answered named this
// repository, and no account that stayed silent can unname it. Refusing here would
// make one throttled account a lockout on nine working ones.
func TestATriggerOnARepoAnAnsweringAccountNamedIsStillCreated(t *testing.T) {
	w := newFanoutWorld(t)
	last, _, _ := fanoutInstallation(fanoutAccounts)
	w.gh.mintStatus[last] = http.StatusNotFound
	_, _, firstRepo := fanoutInstallation(1)

	if code, body := w.createGithubTrigger(t, firstRepo); code != http.StatusOK {
		t.Fatalf("binding %s while another account is unreachable = %d %s, want 200: the account that "+
			"holds it answered", firstRepo, code, body)
	}
}

// TestTheTriggerGateThatCouldNotLookDoesNotBlameTheCaller is the gate's no side. It
// still fails closed: the receiver fires on full_name across every owner, so a
// trigger bound to a repo nobody showed us is the hole this gate exists for. What
// changes is the answer: 503 naming the account that did not answer, not a 403
// saying the repo is not in your installed repositories, which names the wrong
// guard. And no audit row, because nothing crossed a boundary: we never looked.
func TestTheTriggerGateThatCouldNotLookDoesNotBlameTheCaller(t *testing.T) {
	w := newFanoutWorld(t)
	last, lastLogin, lastRepo := fanoutInstallation(fanoutAccounts)
	w.gh.mintStatus[last] = http.StatusNotFound

	code, body := w.createGithubTrigger(t, lastRepo)
	if code == http.StatusOK {
		t.Fatalf("binding %s succeeded from a list that never contained it: a repo no account showed us "+
			"must not become a trigger, whatever the reason we could not see it", lastRepo)
	}
	if code != http.StatusServiceUnavailable {
		t.Errorf("binding %s from an incomplete list = %d %s, want 503: the caller is being asked to "+
			"retry, not told they were wrong", lastRepo, code, body)
	}
	if !strings.Contains(body, lastLogin) {
		t.Errorf("the refusal reads %s and never names %s: whoever reads it has to know which account "+
			"went missing before they can do anything about it", body, lastLogin)
	}
	if strings.Contains(body, "not in your installed repositories") {
		t.Errorf("the refusal reads %s, which is the answer for a repo the team does not have; this one "+
			"was never looked for in %s", body, lastLogin)
	}
	if ev, err := w.st.ListAudit(store.AuditFilter{OwnerID: "acme"}); err != nil {
		t.Fatalf("ListAudit: %v", err)
	} else if len(ev) != 0 {
		t.Errorf("the gate filed %d refusal row(s) (%+v), want none: %s is a boundary nobody crossed, "+
			"because nobody checked", len(ev), ev, reasonRepoNotInCallerInstallations)
	}
}

// TestARepoNoAccountNamedIsStillRefused is the control for the two above: with all
// ten accounts answering, a repository none of them reaches is refused as usual, 403
// and audited. A gate that answers 503 to everything is not a gate.
func TestARepoNoAccountNamedIsStillRefused(t *testing.T) {
	w := newFanoutWorld(t)

	code, body := w.createGithubTrigger(t, "somebody-else/private")
	if code != http.StatusForbidden {
		t.Fatalf("binding a repo no connected account reaches, with all %d answering = %d %s, want 403",
			fanoutAccounts, code, body)
	}
	e := onlyEvent(t, w.st, "acme")
	if !strings.Contains(string(e.Details), reasonRepoNotInCallerInstallations) {
		t.Errorf("audit details = %s, want %s", e.Details, reasonRepoNotInCallerInstallations)
	}
}

// repoWriteChecker grants every capability the create path needs and decides
// repo:write from repoWrite, so the only gate that can refuse is the repo one.
// fakeRepoChecker refuses trigger:create, which would stop the request before the
// thing under test.
type repoWriteChecker struct {
	fakeRepoChecker
	repoWrite map[string]bool
}

func (c repoWriteChecker) Can(_ context.Context, _ authz.Subject, act authz.Action, obj authz.Object) (bool, error) {
	if act == authz.ActionRepoWrite {
		return c.repoWrite[obj.ID], nil
	}
	return true, nil
}

// TestAnRBACRefusalIsNotBlamedOnAnUnreachableAccount: with RBAC on, a repo an
// account did show us and the caller may not write to is an authz refusal, and
// naming an unreachable account for it would be the same wrong-guard mistake one
// layer over. The unreachable account is arranged and is not the reason.
func TestAnRBACRefusalIsNotBlamedOnAnUnreachableAccount(t *testing.T) {
	w := newFanoutWorld(t)
	last, lastLogin, _ := fanoutInstallation(fanoutAccounts)
	w.gh.mintStatus[last] = http.StatusNotFound
	_, _, firstRepo := fanoutInstallation(1)

	w.srv.Authz = repoWriteChecker{repoWrite: map[string]bool{firstRepo: true}}
	if code, body := w.createGithubTrigger(t, firstRepo); code != http.StatusOK {
		t.Fatalf("binding %s with repo:write granted = %d %s, want 200: a refusal proves nothing "+
			"if the same call is refused when it should not be", firstRepo, code, body)
	}

	w.srv.Authz = repoWriteChecker{repoWrite: map[string]bool{}}
	code, body := w.createGithubTrigger(t, firstRepo)
	if code != http.StatusForbidden {
		t.Fatalf("binding %s the caller may not write to = %d %s, want 403: the account holding it "+
			"answered, so nothing about this refusal is transient", firstRepo, code, body)
	}
	if strings.Contains(body, lastLogin) {
		t.Errorf("the refusal reads %s and blames %s, which answered for nothing in this decision",
			body, lastLogin)
	}
}
