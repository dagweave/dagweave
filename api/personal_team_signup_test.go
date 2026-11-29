// Signup has to leave a teams row behind, so an account created between two
// boots has its personal team from its first request. Nothing here restarts
// anything or calls SeedTeams, because that gap is what these tests cover.
package api

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// assertPersonalTeam reads back the three writes a personal team is: the row
// itself, the owner membership, and the user's default team pointer.
func assertPersonalTeam(t *testing.T, as *auth.MemoryStore, u auth.User) {
	t.Helper()
	ctx := context.Background()
	tm, err := as.GetTeam(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetTeam(%s): %v, want the personal team the signup should have minted", u.ID, err)
	}
	if !tm.Personal || tm.Name != auth.PersonalTeamName(u.Email) {
		t.Fatalf("personal team = %+v, want a personal team named for the account", tm)
	}
	m, err := as.GetMembership(ctx, u.ID, u.ID)
	if err != nil || m.Role != auth.RoleOwner {
		t.Fatalf("membership = %+v (err %v), want the account owning its own team", m, err)
	}
	back, err := as.UserByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}
	if back.DefaultTeamID == nil || *back.DefaultTeamID != u.ID {
		t.Fatalf("default_team_id = %v, want %s", back.DefaultTeamID, u.ID)
	}
}

// signupServer is an auth-on server with teams on, whose accounts live in as.
func signupServer(as *auth.MemoryStore, gh OAuthProvider) *Server {
	return &Server{
		Store:        store.NewMemory(),
		Auth:         &Auth{Sessions: auth.NewSessions(as, 0), Store: as, GitHub: gh},
		TeamsEnabled: true,
	}
}

// A password signup has its personal team on its first request, before any boot
// runs SeedTeams.
func TestSignupMintsThePersonalTeamWithoutWaitingForABoot(t *testing.T) {
	as := auth.NewMemoryStore()
	s := signupServer(as, nil)

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "fresh@example.com", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup status %d, want 200", w.Code)
	}

	ctx := context.Background()
	u, err := as.UserByEmail(ctx, "fresh@example.com")
	if err != nil {
		t.Fatalf("UserByEmail after signup: %v", err)
	}
	assertPersonalTeam(t, as, u)
}

// TestGitHubSignInMintsThePersonalTeamToo covers the other half of the hole:
// LinkOrCreateOAuthUser creates accounts as well, and signup is not the only
// door onto the public internet.
func TestGitHubSignInMintsThePersonalTeamToo(t *testing.T) {
	as := auth.NewMemoryStore()
	srv := httptest.NewServer(signupServer(as, fakeOAuth{id: "gh-7", email: "octo@example.com"}).Handler())
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(srv.URL + "/api/auth/github")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	state := loc.Query().Get("state")
	resp.Body.Close()
	if state == "" {
		t.Fatal("no state in the redirect URL")
	}
	cb, err := client.Get(srv.URL + "/api/auth/github/callback?state=" + url.QueryEscape(state) + "&code=abc")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	cb.Body.Close()
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("callback status %d, want 302", cb.StatusCode)
	}

	ctx := context.Background()
	u, err := as.UserByIdentity(ctx, auth.ProviderGitHub, "gh-7")
	if err != nil {
		t.Fatalf("UserByIdentity after callback: %v", err)
	}
	assertPersonalTeam(t, as, u)
}

// TestSignupMintsNothingWithTeamsOff pins the flag. TEAMS_ENABLED off is the
// deployment where SeedTeams never runs either, so signup mints no team there.
func TestSignupMintsNothingWithTeamsOff(t *testing.T) {
	as := auth.NewMemoryStore()
	s := signupServer(as, nil)
	s.TeamsEnabled = false

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "teamless@example.com", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup status %d, want 200", w.Code)
	}
	ctx := context.Background()
	u, err := as.UserByEmail(ctx, "teamless@example.com")
	if err != nil {
		t.Fatalf("UserByEmail after signup: %v", err)
	}
	if _, err := as.GetTeam(ctx, u.ID); err != auth.ErrTeamNotFound {
		t.Fatalf("GetTeam with teams off: %v, want ErrTeamNotFound", err)
	}
}
