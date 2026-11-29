// The cap on how many GitHub accounts one team may connect, and the repo list it bounds.
// Each test arranges maxClaimedInstallations accounts, since a cap tested below its own
// value is untested and the no-truncation assertion has to reach the number to mean
// anything.

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

// countingClaimSource is the claim seam that counts how many times GitHub was asked. A
// refusal cheaper than a round trip is part of what the cap buys, so the count is
// asserted.
type countingClaimSource struct {
	insts []ghapp.Installation
	calls int
}

func (c *countingClaimSource) UserInstallations(context.Context, string) ([]ghapp.Installation, error) {
	c.calls++
	return c.insts, nil
}

func (c *countingClaimSource) OAuthConfigured() bool { return true }

// countingRepoSource is a githubRepoSource that counts the per-installation round trips
// one repo-list load costs, which is the number the cap bounds. The lock is there because
// the load makes them concurrently.
type countingRepoSource struct {
	byInstallation map[int64][]ghapp.Repo
	mu             sync.Mutex
	calls          int
}

func (c *countingRepoSource) AccessibleRepos(context.Context) ([]ghapp.Repo, []ghapp.UnreachableInstallation, error) {
	out := []ghapp.Repo{}
	for _, repos := range c.byInstallation {
		out = append(out, repos...)
	}
	return out, nil, nil
}

func (c *countingRepoSource) Repositories(_ context.Context, id int64) ([]ghapp.Repo, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return c.byInstallation[id], nil
}

// callCount is the round trips since the counter was last reset.
func (c *countingRepoSource) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// reset zeroes the counter, so a case can count one load rather than every load
// the arrangement made getting there.
func (c *countingRepoSource) reset() {
	c.mu.Lock()
	c.calls = 0
	c.mu.Unlock()
}

// capInstallation is the nth installation on offer: its id, its account, and the
// one repository it reaches. The ids start well clear of the ones
// api/git_installations_test.go names, since both files share a package.
func capInstallation(n int) (id int64, account string, repo ghapp.Repo) {
	account = fmt.Sprintf("acct%02d", n)
	return int64(7000 + n), account, ghapp.Repo{Owner: account, Name: "tools", DefaultBranch: "main"}
}

// capWorld is an auth-on server whose GitHub App has more installations to offer than the
// cap allows anyone to hold. GitHub lists all of them for every caller, so nothing but the
// cap can refuse a claim.
type capWorld struct {
	srv    *Server
	st     *store.Memory
	claims *countingClaimSource
	repos  *countingRepoSource
}

func newCapWorld(t *testing.T) *capWorld {
	t.Helper()
	st := store.NewMemory()
	claims := &countingClaimSource{}
	repos := &countingRepoSource{byInstallation: map[int64][]ghapp.Repo{}}
	for n := 1; n <= maxClaimedInstallations+2; n++ {
		id, account, repo := capInstallation(n)
		claims.insts = append(claims.insts, ghapp.Installation{ID: id, Account: account})
		repos.byInstallation[id] = []ghapp.Repo{repo}
	}
	return &capWorld{
		srv: &Server{Store: st, Installations: st, Auth: &Auth{},
			githubClaims: claims, githubRepos: repos},
		st: st, claims: claims, repos: repos,
	}
}

// connect claims the nth installation as owner, returning the status and body.
func (w *capWorld) connect(t *testing.T, owner string, n int) (int, string) {
	t.Helper()
	id, _, _ := capInstallation(n)
	rec := httptest.NewRecorder()
	w.srv.claimInstallation(rec, reqAs(http.MethodPost,
		fmt.Sprintf(`{"installationId":%d,"code":"code-from-github"}`, id), owner))
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// fillToTheCap connects exactly maxClaimedInstallations accounts to owner.
func (w *capWorld) fillToTheCap(t *testing.T, owner string) {
	t.Helper()
	for n := 1; n <= maxClaimedInstallations; n++ {
		if code, body := w.connect(t, owner, n); code != http.StatusOK {
			t.Fatalf("connecting account %d of %d = %d %s, want 200: the cap is the ceiling, not the floor",
				n, maxClaimedInstallations, code, body)
		}
	}
}

// repoList is what GET /api/git/repos offers owner, as sorted full names.
func (w *capWorld) repoList(t *testing.T, owner string) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	w.srv.listGitRepos(rec, reqAs(http.MethodGet, "", owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/git/repos for %s = %d %s, want 200", owner, rec.Code, rec.Body.String())
	}
	var got gitRepoListView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode repos for %s: %v (%s)", owner, err, rec.Body.String())
	}
	names := []string{}
	for _, r := range got.Repos {
		names = append(names, r.FullName)
	}
	sort.Strings(names)
	return names
}

// wantedRepos is every repo a team holding the first n accounts should be offered.
func wantedRepos(n int) []string {
	out := []string{}
	for i := 1; i <= n; i++ {
		_, _, repo := capInstallation(i)
		out = append(out, repo.FullName())
	}
	sort.Strings(out)
	return out
}

// TestATeamAtTheCapIsOfferedEveryRepoItHolds is the no-truncation half. A team that has
// connected the full cap sees the union of all of them: the cap bounds how many accounts
// may be connected and never clips the list they produce.
func TestATeamAtTheCapIsOfferedEveryRepoItHolds(t *testing.T) {
	w := newCapWorld(t)
	w.fillToTheCap(t, "acme")

	w.repos.reset()
	got := w.repoList(t, "acme")
	want := wantedRepos(maxClaimedInstallations)
	if !slices.Equal(got, want) {
		t.Fatalf("the repo list at the cap = %v, want %v: a cap on accounts must not clip the repos they reach",
			got, want)
	}
	if got := w.repos.callCount(); got != maxClaimedInstallations {
		t.Errorf("one repo-list load cost %d GitHub round trips, want %d: the fan-out is one per connected account, and the cap is what bounds it",
			got, maxClaimedInstallations)
	}
}

// TestTheAccountPastTheCapIsRefusedBeforeGitHubIsAsked is the refusal. It is a 429 so the
// setup page can tell it from a 409, and it is settled from the stored rows, so it costs
// neither a round trip nor the single-use code.
func TestTheAccountPastTheCapIsRefusedBeforeGitHubIsAsked(t *testing.T) {
	w := newCapWorld(t)
	w.fillToTheCap(t, "acme")
	w.srv.Audit = w.st
	asked := w.claims.calls

	code, body := w.connect(t, "acme", maxClaimedInstallations+1)
	if code != http.StatusTooManyRequests {
		t.Fatalf("connecting account %d = %d %s, want 429", maxClaimedInstallations+1, code, body)
	}
	if !strings.Contains(body, fmt.Sprint(maxClaimedInstallations)) {
		t.Errorf("the refusal reads %s, and does not name the cap (%d): whoever reads it has to decide what to do instead",
			body, maxClaimedInstallations)
	}
	if w.claims.calls != asked {
		t.Errorf("the refused claim asked GitHub %d more time(s): a cap settled from our own rows must not spend a round trip or the single-use code",
			w.claims.calls-asked)
	}

	extra, _, extraRepo := capInstallation(maxClaimedInstallations + 1)
	if owner, err := w.st.GitHubInstallationOwner(extra); err == nil {
		t.Errorf("the refused installation is bound to %q anyway: a 429 that writes the row is not a refusal", owner)
	}
	got := w.repoList(t, "acme")
	if slices.Contains(got, extraRepo.FullName()) {
		t.Errorf("the repo list carries %s after the refusal: nothing refused may reach the dropdown", extraRepo.FullName())
	}
	if !slices.Equal(got, wantedRepos(maxClaimedInstallations)) {
		t.Errorf("the repo list after the refusal = %v, want the %d it already held unchanged",
			got, maxClaimedInstallations)
	}

	e := onlyEvent(t, w.st, "acme")
	if e.Outcome != store.AuditOutcomeDenied || e.Action != auditActionInstallationClaim {
		t.Errorf("audit event = %s/%s, want %s/%s", e.Action, e.Outcome,
			auditActionInstallationClaim, store.AuditOutcomeDenied)
	}
	if !strings.Contains(string(e.Details), "installation_cap") {
		t.Errorf("audit details = %s, want the reason the claim was denied: three refusals share this action and the trail has to tell them apart",
			e.Details)
	}
}

// TestAtTheCapATeamMayStillReconnectAnAccountItHolds is the reinstall path: a re-claim
// refreshes a row the team already has and adds no round trip to any repo-list load, so
// the cap has nothing to protect and must not bite.
func TestAtTheCapATeamMayStillReconnectAnAccountItHolds(t *testing.T) {
	w := newCapWorld(t)
	w.fillToTheCap(t, "acme")

	if code, body := w.connect(t, "acme", 1); code != http.StatusOK {
		t.Fatalf("reconnecting an account the team already holds, at the cap = %d %s, want 200: "+
			"a team that reinstalls the app must not be locked out by a cap it does not move", code, body)
	}
	first, _, _ := capInstallation(1)
	if owner, err := w.st.GitHubInstallationOwner(first); err != nil || owner != "acme" {
		t.Errorf("installation %d is owned by %q (%v), want acme", first, owner, err)
	}
	if got, want := w.repoList(t, "acme"), wantedRepos(maxClaimedInstallations); !slices.Equal(got, want) {
		t.Errorf("the repo list after a re-claim = %v, want %v", got, want)
	}
}

// TestTheCapCountsOnlyTheCallersOwnAccounts: the count is per team. Reading somebody
// else's would let one team at the cap shut every other team out of connecting anything.
func TestTheCapCountsOnlyTheCallersOwnAccounts(t *testing.T) {
	w := newCapWorld(t)
	w.fillToTheCap(t, "acme")

	if code, body := w.connect(t, "beta", maxClaimedInstallations+1); code != http.StatusOK {
		t.Fatalf("a team holding nothing connecting its first account = %d %s, want 200: "+
			"acme being at the cap is not a fact about beta", code, body)
	}
	id, _, repo := capInstallation(maxClaimedInstallations + 1)
	if owner, err := w.st.GitHubInstallationOwner(id); err != nil || owner != "beta" {
		t.Errorf("installation %d is owned by %q (%v), want beta", id, owner, err)
	}
	if got, want := w.repoList(t, "beta"), []string{repo.FullName()}; !slices.Equal(got, want) {
		t.Errorf("beta's repo list = %v, want %v", got, want)
	}
}
