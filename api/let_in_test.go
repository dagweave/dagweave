// Closed signup and the two ways in that replace it.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// letInServer is the production shape: signup closed, verification and teams on,
// one verified superadmin, and a trail to read.
func letInServer(t *testing.T) (*Server, *auth.MemoryStore, *capturingMailer, *store.Memory) {
	t.Helper()
	as := auth.NewMemoryStore()
	ms := store.NewMemory()
	mm := &capturingMailer{}
	mkAdminUser(t, as, "admin@test")
	s := &Server{
		Store: ms,
		Audit: ms,
		Auth: &Auth{
			Sessions:          auth.NewSessions(as, 0),
			Store:             as,
			SignupClosed:      true,
			EmailVerification: true,
			Tokens:            as,
			Mailer:            mm,
			BaseURL:           "https://app.test",
			AdminEmails:       map[string]bool{"admin@test": true},
		},
		TeamsEnabled: true,
	}
	return s, as, mm, ms
}

func letIn(t *testing.T, s *Server, as *auth.MemoryStore, body string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, s, http.MethodPost, "/api/admin/accounts", body, issueCookie(t, s, as, "admin@test"))
}

// spendLink posts a mailed link's token the way the /verify page does.
func spendLink(t *testing.T, s *Server, link string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, s, http.MethodPost, "/api/auth/verify", `{"token":"`+tokenIn(t, link)+`"}`, nil)
}

func TestClosedSignupHasNoSignupRoute(t *testing.T) {
	for _, closed := range []bool{true, false} {
		s, _, _, _ := letInServer(t)
		s.Auth.SignupClosed = closed

		w := do(t, s, http.MethodPost, "/api/auth/signup", `{"email":"stranger@example.com","password":"correct-horse"}`, nil)
		if closed && w.Code != http.StatusNotFound {
			t.Errorf("closed: signup answered %d, want 404", w.Code)
		}
		if !closed && w.Code != http.StatusOK {
			t.Errorf("open: signup answered %d, want 200", w.Code)
		}

		var cfg map[string]any
		if err := json.Unmarshal(do(t, s, http.MethodGet, "/api/config", "", nil).Body.Bytes(), &cfg); err != nil {
			t.Fatalf("config: %v", err)
		}
		if cfg["signupOpen"] != !closed {
			t.Errorf("closed=%v: config signupOpen = %v, want %v", closed, cfg["signupOpen"], !closed)
		}
	}
}

// socialSignIn runs a GitHub round trip against a fake provider and returns the callback's reply.
func socialSignIn(t *testing.T, s *Server) *http.Response {
	t.Helper()
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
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
	resp.Body.Close()
	cb, err := client.Get(srv.URL + "/api/auth/github/callback?state=" + url.QueryEscape(loc.Query().Get("state")) + "&code=abc")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	cb.Body.Close()
	return cb
}

func setsSession(resp *http.Response) bool {
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return true
		}
	}
	return false
}

func TestClosedSignupRefusesASocialSignInNobodyLetIn(t *testing.T) {
	s, as, _, _ := letInServer(t)
	s.Auth.GitHub = fakeOAuth{id: "gh-stranger", email: "stranger@example.com"}

	cb := socialSignIn(t, s)
	if cb.StatusCode != http.StatusForbidden {
		t.Fatalf("unknown address: callback answered %d, want 403", cb.StatusCode)
	}
	if setsSession(cb) {
		t.Error("unknown address: the refusal still set a session cookie")
	}
	if _, err := as.UserByEmail(context.Background(), "stranger@example.com"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Errorf("unknown address: UserByEmail err = %v, want ErrUserNotFound, because a refusal must not leave an account behind", err)
	}
}

func TestClosedSignupStillSignsInAnAccountSomebodyHas(t *testing.T) {
	s, as, _, _ := letInServer(t)
	seedUser(t, as, "partner@example.com", "correct-horse")
	s.Auth.GitHub = fakeOAuth{id: "gh-partner", email: "partner@example.com"}

	cb := socialSignIn(t, s)
	if cb.StatusCode != http.StatusFound || !setsSession(cb) {
		t.Fatalf("known address: callback answered %d with session %v, want 302 and a session", cb.StatusCode, setsSession(cb))
	}
	u, err := as.UserByIdentity(context.Background(), auth.ProviderGitHub, "gh-partner")
	if err != nil || u.Email != "partner@example.com" {
		t.Errorf("identity lookup = %+v, %v, want the GitHub identity linked onto partner@example.com", u, err)
	}
}

func TestLetInMakesTheAccountAndMailsALinkThatSignsIn(t *testing.T) {
	s, as, mm, ms := letInServer(t)
	ctx := context.Background()

	w := letIn(t, s, as, `{"email":" Partner@Example.com "}`)
	if w.Code != http.StatusOK {
		t.Fatalf("let in: %d %s", w.Code, w.Body)
	}
	var got letInResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.Created || got.Email != "partner@example.com" || got.TeamName != "Example" {
		t.Errorf("response = %+v, want a created account for partner@example.com, in a team called Example", got)
	}

	u, err := as.UserByEmail(ctx, "partner@example.com")
	if err != nil {
		t.Fatalf("no account after the let-in: %v", err)
	}
	if u.EmailVerified || u.PasswordHash != "" {
		t.Errorf("account = verified %v, password set %v; want neither until the link is used", u.EmailVerified, u.PasswordHash != "")
	}
	if tm, err := as.GetTeam(ctx, u.ID); err != nil || tm.Name != "Example" || !tm.Personal {
		t.Errorf("first team = %+v, %v, want a personal team called Example", tm, err)
	}
	if m, err := as.GetMembership(ctx, u.ID, u.ID); err != nil || m.Role != auth.RoleOwner {
		t.Errorf("membership = %+v, %v, want the account owning its personal team", m, err)
	}
	events, err := ms.ListAudit(store.AuditFilter{OwnerID: u.ID, Action: auditActionAdminLetIn})
	if err != nil || len(events) != 1 || events[0].ActorEmail != "admin@test" {
		t.Errorf("let-in audit = %+v, %v, want one row naming admin@test", events, err)
	}

	if !strings.HasPrefix(mm.signInLink, "https://app.test/verify?token=") {
		t.Fatalf("mailed link = %q, want the /verify landing", mm.signInLink)
	}
	v := spendLink(t, s, mm.signInLink)
	if v.Code != http.StatusOK || sessionCookieFrom(v) == nil {
		t.Fatalf("spending the link: %d %s, session %v; want 200 and a session", v.Code, v.Body, sessionCookieFrom(v) != nil)
	}
	if again := spendLink(t, s, mm.signInLink); again.Code != http.StatusBadRequest {
		t.Errorf("spending the link twice answered %d, want 400", again.Code)
	}

	if w := letIn(t, s, as, `{"email":"partner@example.com"}`); w.Code != http.StatusConflict {
		t.Errorf("letting a signed-in account in again answered %d, want 409", w.Code)
	}
}

func TestLetInNamesTheFirstTeam(t *testing.T) {
	s, as, _, _ := letInServer(t)
	w := letIn(t, s, as, `{"email":"ana@acme.test","teamName":" Acme Industries "}`)
	var got letInResponse
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != http.StatusOK || got.TeamName != "Acme Industries" {
		t.Fatalf("let in with a name: %d %s", w.Code, w.Body)
	}
	if tm, _ := as.GetTeam(context.Background(), got.UserID); tm.Name != "Acme Industries" {
		t.Errorf("team name = %q, want the one typed", tm.Name)
	}

	// A second let-in does not rename: that belongs to team settings.
	w = letIn(t, s, as, `{"email":"ana@acme.test","teamName":"Something Else"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.TeamName != "Acme Industries" {
		t.Errorf("second let-in reported team %q, want the name it already had", got.TeamName)
	}
}

func TestDefaultTeamName(t *testing.T) {
	for email, want := range map[string]string{
		"ana@acme.test":          "Acme",
		"jmeridth@gmail.com":     "jmeridth",
		"someone@eng.acme.co.uk": "Acme",
		"person@protonmail.com":  "person",
		"ceo@example-company.io": "Example-company",
		"x@ünicode.de":           "Ünicode",
	} {
		if got := defaultTeamName(email); got != want {
			t.Errorf("defaultTeamName(%q) = %q, want %q", email, got, want)
		}
	}
}

func TestLetInAgainReplacesTheLink(t *testing.T) {
	s, as, mm, _ := letInServer(t)

	if w := letIn(t, s, as, `{"email":"late@example.com"}`); w.Code != http.StatusOK {
		t.Fatalf("first let in: %d %s", w.Code, w.Body)
	}
	first := mm.signInLink

	w := letIn(t, s, as, `{"email":"late@example.com"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("second let in: %d %s", w.Code, w.Body)
	}
	var got letInResponse
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.Created {
		t.Error("the second let-in reported a new account")
	}
	if mm.signInLink == first {
		t.Fatal("the second let-in mailed the same link")
	}
	if v := spendLink(t, s, first); v.Code != http.StatusBadRequest {
		t.Errorf("the superseded link answered %d, want 400", v.Code)
	}
	if v := spendLink(t, s, mm.signInLink); v.Code != http.StatusOK {
		t.Errorf("the fresh link answered %d, want 200", v.Code)
	}
}

func TestLetInRefusesWhatItCannotDo(t *testing.T) {
	s, as, mm, _ := letInServer(t)
	seedUser(t, as, "has-password@example.com", "correct-horse")

	cases := []struct {
		name, body string
		want       int
	}{
		{"not an address", `{"email":"Someone <a@example.com>"}`, http.StatusBadRequest},
		{"an account with a password", `{"email":"has-password@example.com"}`, http.StatusConflict},
	}
	for _, c := range cases {
		if w := letIn(t, s, as, c.body); w.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, w.Code, w.Body, c.want)
		}
	}
	if mm.signInLink != "" {
		t.Errorf("a refused let-in mailed %q", mm.signInLink)
	}

	if w := do(t, s, http.MethodPost, "/api/admin/accounts", `{"email":"a@example.com"}`, nil); w.Code != http.StatusNotFound {
		t.Errorf("anonymous let-in answered %d, want the superadmin gate's 404", w.Code)
	}

	s.Auth.EmailVerification = false
	if w := letIn(t, s, as, `{"email":"a@example.com"}`); w.Code != http.StatusNotImplemented {
		t.Errorf("verification off: %d, want 501", w.Code)
	}
}

func TestInviteSignupLetsTheInvitedAddressIn(t *testing.T) {
	s, as, mm, _ := letInServer(t)
	ctx := context.Background()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	token, err := auth.NewInviteToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := as.CreateInvite(ctx, auth.TeamInvite{TeamID: "acme", Email: "mate@example.com", Role: authz.RoleEditor,
		TokenHash: auth.HashToken(token), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}

	if w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"not-the-token"}`, nil); w.Code != http.StatusBadRequest {
		t.Errorf("a bad token answered %d, want 400", w.Code)
	}
	w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+token+`"}`, nil)
	if w.Code != http.StatusOK || sessionCookieFrom(w) != nil {
		t.Fatalf("invite signup: %d, session %v; want 200 and no session", w.Code, sessionCookieFrom(w) != nil)
	}
	u, err := as.UserByEmail(ctx, "mate@example.com")
	if err != nil {
		t.Fatalf("no account for the invited address: %v", err)
	}
	if !strings.Contains(mm.signInLink, "&invite="+url.QueryEscape(token)) {
		t.Errorf("mailed link %q does not carry the invite back", mm.signInLink)
	}

	v := spendLink(t, s, mm.signInLink)
	session := sessionCookieFrom(v)
	if v.Code != http.StatusOK || session == nil {
		t.Fatalf("spending the invite's sign-in link: %d, want 200 and a session", v.Code)
	}
	if a := do(t, s, http.MethodPost, "/api/invites/accept", `{"token":"`+token+`"}`, session); a.Code != http.StatusOK {
		t.Fatalf("accepting the invite once signed in: %d %s", a.Code, a.Body)
	}
	if m, err := as.GetMembership(ctx, "acme", u.ID); err != nil || m.Role != authz.RoleEditor {
		t.Errorf("membership = %+v, %v, want an editor on the team", m, err)
	}
}

func TestInviteSignupSendsNothingToAnAddressThatHasAnAccount(t *testing.T) {
	s, as, mm, _ := letInServer(t)
	ctx := context.Background()
	seedUser(t, as, "known@example.com", "correct-horse")
	if err := as.CreateTeam(ctx, auth.Team{ID: "t", Name: "T"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	token, _ := auth.NewInviteToken()
	if _, err := as.CreateInvite(ctx, auth.TeamInvite{TeamID: "t", Email: "known@example.com", Role: authz.RoleViewer,
		TokenHash: auth.HashToken(token), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if w := do(t, s, http.MethodPost, "/api/invites/signup", `{"token":"`+token+`"}`, nil); w.Code != http.StatusOK {
		t.Errorf("invite signup on a known address answered %d, want the same 200", w.Code)
	}
	if mm.signInLink != "" {
		t.Errorf("an address that already signs in was mailed a login: %q", mm.signInLink)
	}
}
