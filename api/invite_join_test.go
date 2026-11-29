// The invite page's own way in: the emailed link makes the account in one step,
// the owner's copy of the link cannot, and GitHub lands back on the invite.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
)

// twoLinkInvite puts a pending editor invite for email on team acme and returns the owner's token and the emailed one.
func twoLinkInvite(t *testing.T, as *auth.MemoryStore, email string) (owners, mailed string) {
	t.Helper()
	ctx := context.Background()
	if _, err := as.GetTeam(ctx, "acme"); err != nil {
		if err := as.CreateTeam(ctx, auth.Team{ID: "acme", Name: "Acme"}); err != nil {
			t.Fatalf("CreateTeam: %v", err)
		}
	}
	owners, _ = auth.NewInviteToken()
	mailed, _ = auth.NewInviteToken()
	if _, err := as.CreateInvite(ctx, auth.TeamInvite{TeamID: "acme", Email: email, Role: authz.RoleEditor,
		TokenHash: auth.HashToken(owners), MailTokenHash: auth.HashToken(mailed), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	return owners, mailed
}

func lookup(t *testing.T, s *Server, token string) inviteLookupView {
	t.Helper()
	w := do(t, s, http.MethodPost, "/api/invites/lookup", `{"token":"`+token+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("lookup: %d %s", w.Code, w.Body)
	}
	var v inviteLookupView
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	return v
}

// The emailed link is proof of the mailbox, so a password there is all it takes to
// get in; the invitee needs no prior account to sign in with.
func TestTheEmailedInviteLinkMakesTheAccountAndJoinsInOneStep(t *testing.T) {
	s, as, _, _ := letInServer(t)
	ctx := context.Background()
	owners, mailed := twoLinkInvite(t, as, "mate@example.com")
	if err := as.CreateGroup(ctx, auth.Group{ID: "squad", TeamID: "acme", Name: "squad", Source: auth.GroupSourceManual}); err != nil {
		t.Fatal(err)
	}
	inv, _ := as.InviteByHash(ctx, auth.HashToken(mailed))
	if err := as.AddInviteToGroup(ctx, inv.ID, "squad", time.Now()); err != nil {
		t.Fatal(err)
	}

	if v := lookup(t, s, mailed); v.Email != "mate@example.com" || v.TeamName != "Acme" || v.Account || !v.Direct {
		t.Fatalf("lookup on the emailed link = %+v, want mate@example.com on Acme, no account, direct", v)
	}
	if v := lookup(t, s, owners); v.Direct {
		t.Fatal("the owner's link reads as direct, so the page would let whoever holds it choose the password")
	}
	if w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+owners+`","password":"correct-horse"}`, nil); w.Code != http.StatusForbidden {
		t.Fatalf("a password on the owner's link answered %d, want 403", w.Code)
	}
	if _, err := as.UserByEmail(ctx, "mate@example.com"); err == nil {
		t.Fatal("the refused owner's link left an account behind")
	}
	if w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+mailed+`","password":"short"}`, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("a short password answered %d, want 400", w.Code)
	}

	w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+mailed+`","password":"correct-horse"}`, nil)
	session := sessionCookieFrom(w)
	if w.Code != http.StatusOK || session == nil {
		t.Fatalf("joining from the emailed link: %d %s, session %v; want 200 and a session", w.Code, w.Body, session != nil)
	}
	u, err := as.UserByEmail(ctx, "mate@example.com")
	if err != nil || !u.EmailVerified || u.PasswordHash == "" {
		t.Fatalf("account = %+v (%v), want verified with a password", u, err)
	}
	if m, err := as.GetMembership(ctx, "acme", u.ID); err != nil || m.Role != authz.RoleEditor {
		t.Fatalf("membership = %+v (%v), want editor on acme", m, err)
	}
	if ids, _ := as.GroupIDsForUser(ctx, "acme", u.ID); len(ids) != 1 || ids[0] != "squad" {
		t.Fatalf("groups = %v, want [squad]", ids)
	}
	var teams struct {
		ActiveTeamID string `json:"activeTeamId"`
	}
	_ = json.Unmarshal(do(t, s, http.MethodGet, "/api/teams", "", session).Body.Bytes(), &teams)
	if teams.ActiveTeamID != "acme" {
		t.Fatalf("the new session lands on %q, want acme: they joined a team and found themselves somewhere else", teams.ActiveTeamID)
	}
	if l := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"mate@example.com","password":"correct-horse"}`, nil); l.Code != http.StatusOK {
		t.Fatalf("the password set on the invite page does not sign in: %d %s", l.Code, l.Body)
	}
	if w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+mailed+`","password":"correct-horse"}`, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("the spent link answered %d, want 400", w.Code)
	}
}

// An address somebody already signs in with is sent to sign in, and its password is left alone.
func TestAnInviteForAnAddressWithAnAccountAsksForASignIn(t *testing.T) {
	s, as, _, _ := letInServer(t)
	seedUser(t, as, "known@example.com", "the-old-one")
	_, mailed := twoLinkInvite(t, as, "known@example.com")

	if v := lookup(t, s, mailed); !v.Account {
		t.Fatalf("lookup = %+v, want account", v)
	}
	if w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+mailed+`","password":"a-new-one-here"}`, nil); w.Code != http.StatusConflict {
		t.Fatalf("a password for an existing account answered %d, want 409", w.Code)
	}
	u, _ := as.UserByEmail(context.Background(), "known@example.com")
	if ok, _ := auth.Verify(u.PasswordHash, "the-old-one"); !ok {
		t.Fatal("the invite page replaced the password on an account that already had one")
	}
}

// A superadmin's let-in leaves an account nobody has signed into; the emailed invite link finishes it.
func TestTheEmailedLinkFinishesALetInAccount(t *testing.T) {
	s, as, _, _ := letInServer(t)
	if err := as.CreateUser(context.Background(), auth.User{ID: "pending", Email: "partner@example.com"}); err != nil {
		t.Fatal(err)
	}
	_, mailed := twoLinkInvite(t, as, "partner@example.com")
	if v := lookup(t, s, mailed); v.Account {
		t.Fatal("an account nobody can sign into reads as one to sign into")
	}
	w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+mailed+`","password":"correct-horse"}`, nil)
	if w.Code != http.StatusOK || sessionCookieFrom(w) == nil {
		t.Fatalf("finishing the let-in account: %d %s", w.Code, w.Body)
	}
	u, _ := as.UserByID(context.Background(), "pending")
	if !u.EmailVerified || u.PasswordHash == "" {
		t.Fatalf("account = %+v, want the same row verified with a password", u)
	}
}

// With verification off nothing proves any address, so either link joins directly; self-hosters keep a working flow.
func TestWithVerificationOffTheOwnersLinkJoinsDirectly(t *testing.T) {
	s, as, _, _ := letInServer(t)
	s.Auth.EmailVerification = false
	owners, _ := twoLinkInvite(t, as, "mate@example.com")
	if v := lookup(t, s, owners); !v.Direct {
		t.Fatal("verification off, and the owner's link still is not direct")
	}
	if w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+owners+`","password":"correct-horse"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("joining with verification off: %d %s", w.Code, w.Body)
	}
}

// A team that signs in with Google alone gets no password through its invite.
func TestAnSSOEnforcedTeamTakesNoPasswordFromItsInvite(t *testing.T) {
	s, as, _, _ := letInServer(t)
	_, mailed := twoLinkInvite(t, as, "mate@example.com")
	if err := as.SaveSSOConnection(context.Background(), auth.SSOConnection{TeamID: "acme", Provider: "google", HDDomain: "acme.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := as.VerifySSOConnection(context.Background(), "acme", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := as.SetSSOEnforced(context.Background(), "acme", true); err != nil {
		t.Fatal(err)
	}
	if w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+mailed+`","password":"correct-horse"}`, nil); w.Code != http.StatusForbidden {
		t.Fatalf("a password into an enforced team answered %d, want 403", w.Code)
	}
}

// inviteSocialSignIn runs a GitHub round trip that started on the invite page.
func inviteSocialSignIn(t *testing.T, s *Server, invite string) *http.Response {
	t.Helper()
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(srv.URL + "/api/auth/github?invite=" + url.QueryEscape(invite))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	resp.Body.Close()
	cb, err := client.Get(srv.URL + "/api/auth/github/callback?state=" + url.QueryEscape(loc.Query().Get("state")) + "&code=abc")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	cb.Body.Close()
	return cb
}

// Closed signup makes no account on a social sign-in, except for the address an
// invite is waiting on, which the provider has just proved. Either way the browser
// lands back on the invite, which accepts it.
func TestGitHubFromTheInvitePageMakesTheInvitedAccountAndLandsOnTheInvite(t *testing.T) {
	s, as, _, _ := letInServer(t)
	owners, _ := twoLinkInvite(t, as, "mate@example.com")

	s.Auth.GitHub = fakeOAuth{id: "gh-other", email: "someone-else@example.com"}
	if cb := inviteSocialSignIn(t, s, owners); cb.StatusCode != http.StatusForbidden {
		t.Fatalf("a GitHub address the invite is not for answered %d, want 403", cb.StatusCode)
	}

	s.Auth.GitHub = fakeOAuth{id: "gh-mate", email: "mate@example.com"}
	cb := inviteSocialSignIn(t, s, owners)
	if cb.StatusCode != http.StatusFound || !setsSession(cb) {
		t.Fatalf("the invited address: %d with session %v, want 302 and a session", cb.StatusCode, setsSession(cb))
	}
	if got, want := cb.Header.Get("Location"), "/invite?token="+url.QueryEscape(owners); got != want {
		t.Fatalf("landed on %q, want %q", got, want)
	}
	if _, err := as.UserByEmail(context.Background(), "mate@example.com"); err != nil {
		t.Fatalf("no account for the invited address after GitHub: %v", err)
	}
}
