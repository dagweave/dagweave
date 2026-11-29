// The connect journey on a deployment whose GitHub App has no user-to-server
// credentials, driven the way a browser drives it. The other claim tests wire a
// source that can exchange a code, so none of them reach this refusal.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

const gitClaimInstallURL = "https://github.com/apps/dagweave/installations/new"

// gitClaimServer is a multi-tenant server with the App wired, an admin who may bind
// the team to an account, and a code GitHub honours. halfSetUp withholds only the
// pair the code exchange is authenticated with.
func gitClaimServer(t *testing.T, halfSetUp bool) (*Server, string) {
	t.Helper()
	ctx := context.Background()
	as := auth.NewMemoryStore()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if err := as.CreateUser(ctx, auth.User{ID: "alice", Email: "alice@test"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: "alice", Role: auth.RoleAdmin}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	st := store.NewMemory()
	s := &Server{
		Store: st, Audit: st, Installations: st,
		Auth:  &Auth{Store: as, Sessions: auth.NewSessions(as, 0)},
		Authz: BuildEmbeddedChecker(as, true, st), TeamsEnabled: true,
		githubRepos:      fakeRepoSource{},
		githubInstallURL: fakeInstallURL(gitClaimInstallURL),
		githubClaims: fakeClaimSource{
			byCode:  map[string][]ghapp.Installation{"acme-code": {{ID: victimInstallation, Account: "acme"}}},
			noOAuth: halfSetUp,
		},
	}
	return s, pinnedSession(t, s, as, auth.User{ID: "alice"})
}

// claimThroughTheMount posts the two things GitHub's redirect carries.
func claimThroughTheMount(s *Server, session string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"installationId":%d,"code":"acme-code"}`, victimInstallation)
	return throughTheMount(s, httptest.NewRequest(http.MethodPost,
		"/api/git/installations/claim", strings.NewReader(body)), session)
}

// gitStatusThroughTheMount reads what the settings modal reads.
func gitStatusThroughTheMount(t *testing.T, s *Server, session string) gitStatusView {
	t.Helper()
	w := throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/git/status", nil), session)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/git/status = %d, want 200: this is the endpoint a half-configured box is diagnosed through", w.Code)
	}
	var view gitStatusView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	return view
}

// TestClaimWithoutTheOAuthPairIsNotABadGateway covers the refusal a user meets
// after granting access on GitHub's side. A 502 naming two environment variables
// would blame GitHub for a half-finished App registration and give the user
// nothing to act on.
func TestClaimWithoutTheOAuthPairIsNotABadGateway(t *testing.T) {
	s, session := gitClaimServer(t, true)

	w := claimThroughTheMount(s, session)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("claim with the pair unset = %d, want 503; GitHub did its half and the caller cannot change the answer: %s",
			w.Code, w.Body.String())
	}
	for _, leak := range []string{"GITHUB_APP_CLIENT", "ghapp:", "client_secret"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("the refusal names %q, and the person reading it cannot set one: %s", leak, w.Body.String())
		}
	}
	if owner, err := s.Installations.GitHubInstallationOwner(victimInstallation); err == nil {
		t.Errorf("the refused claim bound the installation to %q anyway", owner)
	}

	// The same request with both halves set, so the guard refuses only the half-configured case.
	whole, wholeSession := gitClaimServer(t, false)
	if w := claimThroughTheMount(whole, wholeSession); w.Code != http.StatusOK {
		t.Fatalf("claim with the pair set = %d, want 200: %s", w.Code, w.Body.String())
	}
}

// TestGitStatusWithholdsTheLinkNobodyCanFinish checks the link is not offered.
// The button that sends somebody to GitHub is drawn off this answer, so a server
// that cannot finish a claim must not start one.
func TestGitStatusWithholdsTheLinkNobodyCanFinish(t *testing.T) {
	half, session := gitClaimServer(t, true)
	got := gitStatusThroughTheMount(t, half, session)
	if !got.Configured {
		t.Error("configured = false: the App is wired here, and only the last step of the claim is not")
	}
	if !got.Claimable {
		t.Error("claimable = false: this box binds installations to teams, and the browser needs that told apart " +
			"from a single-tenant one, which reads an unclaimed team as connected")
	}
	if got.CanConnect {
		t.Error("canConnect = true with no pair to exchange a code with, so the modal draws a link that dead-ends")
	}
	if got.InstallURL != "" {
		t.Errorf("installUrl = %q, want empty: it is the link to the journey that cannot be finished", got.InstallURL)
	}

	whole, wholeSession := gitClaimServer(t, false)
	ok := gitStatusThroughTheMount(t, whole, wholeSession)
	if !ok.CanConnect || ok.InstallURL != gitClaimInstallURL {
		t.Errorf("with both halves set canConnect=%v installUrl=%q, want true and %q",
			ok.CanConnect, ok.InstallURL, gitClaimInstallURL)
	}
}
