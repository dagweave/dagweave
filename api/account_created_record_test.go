package api

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// captureLog redirects the process log into a buffer for one test. The line an
// account creation writes is the only evidence reachable when the database is
// not, so it is asserted on directly.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

// accountCreatedLines returns the recorded creations, so a test can say how many
// there were.
func accountCreatedLines(logged *bytes.Buffer) []string {
	var out []string
	for _, line := range strings.Split(logged.String(), "\n") {
		if strings.Contains(line, "account created (") {
			out = append(out, line)
		}
	}
	return out
}

func oauthCallbackReq(s *Server, provider string) *http.Request {
	const state = "state-token"
	r := httptest.NewRequest(http.MethodGet, "/api/auth/"+provider+"/callback?state="+state+"&code=abc", nil)
	r.AddCookie(&http.Cookie{Name: s.oauthStateCookieName(provider), Value: state})
	return r
}

func countSignupEvents(t *testing.T, aud store.AuditStore, owner string) int {
	t.Helper()
	events, err := aud.ListAudit(store.AuditFilter{OwnerID: owner, Action: auditActionSignup})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	return len(events)
}

// TestSignupLogsTheLineAnOperatorCanGrep checks the account-created log line: one line, naming the address, the door and the caller. The audit row is checked alongside it so neither record stands in for the other.
func TestSignupLogsTheLineAnOperatorCanGrep(t *testing.T) {
	s, as, aud := auditAuthServer()
	logged := captureLog(t)

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "new@test", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup status %d, want 200", w.Code)
	}

	lines := accountCreatedLines(logged)
	if len(lines) != 1 {
		t.Fatalf("account-created lines = %d, want 1; this is the grep the issue ran against a live instance and got nothing back from:\n%s", len(lines), logged.String())
	}
	line := lines[0]
	for _, want := range []string{"new@test", "path=password", "ip=192.0.2.1", auditActionSignup} {
		if !strings.Contains(line, want) {
			t.Errorf("the line is missing %q, so it cannot answer who signed up, how, or from where: %s", want, line)
		}
	}

	u, err := as.UserByEmail(context.Background(), "new@test")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	if !strings.Contains(line, u.ID) {
		t.Errorf("the line does not name the account it is about: %s", line)
	}
	e := onlyEvent(t, aud, u.ID)
	if e.Action != auditActionSignup || e.Outcome != store.AuditOutcomeSuccess {
		t.Errorf("the audit row went missing when the line was added: %s/%s", e.Action, e.Outcome)
	}
	if !strings.Contains(string(e.Details), signupPathPassword) {
		t.Errorf("the audit row does not name the path either, so neither record says which door: %s", e.Details)
	}
}

// TestAccountCreatedLineDoesNotNeedTheAuditStore pins the split between the log line
// and the audit row. AUDIT_ENABLED is off by default (cmd/server/main.go), so an implementation
// that files the line behind the audit guard writes nothing on every self-host
// and on any deployment that has not turned the trail on.
func TestAccountCreatedLineDoesNotNeedTheAuditStore(t *testing.T) {
	as := auth.NewMemoryStore()
	s := &Server{Store: store.NewMemory(), Auth: &Auth{Sessions: auth.NewSessions(as, 0), Store: as}}
	if s.Audit != nil {
		t.Fatal("this server is meant to have no audit store; with one wired the test proves nothing")
	}
	logged := captureLog(t)

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "noaudit@test", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup status %d, want 200", w.Code)
	}
	if n := len(accountCreatedLines(logged)); n != 1 {
		t.Fatalf("lines = %d with the audit store unwired, which is the default deployment:\n%s", n, logged.String())
	}
}

// TestAccountCreatedLineNamesTheForwardedClient covers TRUSTED_PROXIES unset with nginx one hop in front: sourceIP refuses the chain and every record reads the ingress address. The audit row keeps the refused chain, so the log line must too.
func TestAccountCreatedLineNamesTheForwardedClient(t *testing.T) {
	s, _, _ := auditAuthServer()
	logged := captureLog(t)

	r := credsReq("/api/auth/signup", "fwd@test", "correct-horse")
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	w := httptest.NewRecorder()
	s.signup(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("signup status %d, want 200", w.Code)
	}

	lines := accountCreatedLines(logged)
	if len(lines) != 1 {
		t.Fatalf("account-created lines = %d, want 1:\n%s", len(lines), logged.String())
	}
	if !strings.Contains(lines[0], "ip=192.0.2.1") {
		t.Errorf("ip is no longer the hop the request terminated on, which is the one address nothing the caller sends can change: %s", lines[0])
	}
	if !strings.Contains(lines[0], "unverifiedForwardedFor=203.0.113.9") {
		t.Errorf("the forwarded chain is dropped, so on a box with nginx in front every line reads one ingress address and names nobody: %s", lines[0])
	}
}

// TestAccountCreatedLineTruncatesTheForwardedChain: the header field runs to a
// megabyte, and a public signup form is where somebody sends one.
func TestAccountCreatedLineTruncatesTheForwardedChain(t *testing.T) {
	s, _, _ := auditAuthServer()
	logged := captureLog(t)

	r := credsReq("/api/auth/signup", "long@test", "correct-horse")
	r.Header.Set("X-Forwarded-For", strings.Repeat("a", 4096))
	w := httptest.NewRecorder()
	s.signup(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("signup status %d, want 200", w.Code)
	}
	lines := accountCreatedLines(logged)
	if len(lines) != 1 {
		t.Fatalf("account-created lines = %d, want 1", len(lines))
	}
	if !strings.Contains(lines[0], "(truncated)") || len(lines[0]) > maxForwardedFor+512 {
		t.Errorf("a 4KB header reached the log whole, at %d bytes", len(lines[0]))
	}
}

// teamMintDown is a store where the personal-team insert is the one call that
// fails: a write returns an error while the row the write before it committed
// still stands.
type teamMintDown struct{ *auth.MemoryStore }

var errTeamMintDown = errors.New("teams: no connections available")

func (teamMintDown) CreateTeam(context.Context, auth.Team) error { return errTeamMintDown }

// TestSignupRecordsTheAccountBeforeTheTeamMintCanFail: CreateUser has committed by then, so the account can sign in, and any later step can 500 and leave it behind. An account with no team is the one that most needs a record.
func TestSignupRecordsTheAccountBeforeTheTeamMintCanFail(t *testing.T) {
	as := auth.NewMemoryStore()
	ws := store.NewMemory()
	s := &Server{
		Store:        ws,
		Audit:        ws,
		Auth:         &Auth{Sessions: auth.NewSessions(as, 0), Store: teamMintDown{as}},
		TeamsEnabled: true,
	}
	logged := captureLog(t)

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "orphan@test", "correct-horse"))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("signup status %d, want 500; without the failure this test cannot tell an early record from a late one", w.Code)
	}

	ctx := context.Background()
	u, err := as.UserByEmail(ctx, "orphan@test")
	if err != nil {
		t.Fatalf("the account was not created, so there is nothing for a record to be about: %v", err)
	}
	if _, err := as.GetTeam(ctx, u.ID); !errors.Is(err, auth.ErrTeamNotFound) {
		t.Fatalf("GetTeam = %v, want ErrTeamNotFound; the fault did not land where this test needs it", err)
	}

	if n := len(accountCreatedLines(logged)); n != 1 {
		t.Fatalf("an account that can sign in left %d lines, because the request failed after it was made:\n%s", n, logged.String())
	}
	if n := countSignupEvents(t, ws, u.ID); n != 1 {
		t.Errorf("auth.signup rows = %d, want 1", n)
	}
}

// TestOAuthSignupIsRecordedOnceAndNotOnTheNextSignIn: auth.oauth.github is written on every successful callback, so the trail cannot tell a new account from a returning sign-in. Both halves are asserted together, since an implementation that records nothing passes the second half alone.
func TestOAuthSignupIsRecordedOnceAndNotOnTheNextSignIn(t *testing.T) {
	s, as, audit := auditAuthServer()
	s.Auth.GitHub = fakeOAuth{id: "gh-1", email: "octo@example.com"}
	logged := captureLog(t)

	w := httptest.NewRecorder()
	s.oauthCallback(auth.ProviderGitHub)(w, oauthCallbackReq(s, auth.ProviderGitHub))
	if w.Code != http.StatusFound {
		t.Fatalf("first callback status %d, want 302", w.Code)
	}

	lines := accountCreatedLines(logged)
	if len(lines) != 1 {
		t.Fatalf("a social signup left %d lines, want 1:\n%s", len(lines), logged.String())
	}
	if !strings.Contains(lines[0], "path="+auth.ProviderGitHub) {
		t.Errorf("the line does not name the provider, so it cannot be told from the password form: %s", lines[0])
	}
	if !strings.Contains(lines[0], "octo@example.com") {
		t.Errorf("the line does not name the address: %s", lines[0])
	}

	u, err := as.UserByIdentity(context.Background(), auth.ProviderGitHub, "gh-1")
	if err != nil {
		t.Fatalf("UserByIdentity: %v", err)
	}
	if n := countSignupEvents(t, audit, u.ID); n != 1 {
		t.Fatalf("auth.signup rows after the callback that made the account = %d, want 1", n)
	}

	// The same identity again: a sign-in, not a signup.
	w2 := httptest.NewRecorder()
	s.oauthCallback(auth.ProviderGitHub)(w2, oauthCallbackReq(s, auth.ProviderGitHub))
	if w2.Code != http.StatusFound {
		t.Fatalf("second callback status %d, want 302", w2.Code)
	}
	if n := len(accountCreatedLines(logged)); n != 1 {
		t.Errorf("a returning sign-in wrote another line, so the grep counts sign-ins and not accounts: %d lines", n)
	}
	if n := countSignupEvents(t, audit, u.ID); n != 1 {
		t.Errorf("auth.signup rows after a returning sign-in = %d, want 1", n)
	}
}

// TestOAuthLinkOntoAPasswordAccountIsNotASignup: signing GitHub onto an account
// somebody already has creates nothing and so must record nothing. The provider
// row is asserted present, otherwise a callback that fell over early would pass
// this by recording nothing at all.
func TestOAuthLinkOntoAPasswordAccountIsNotASignup(t *testing.T) {
	s, as, audit := auditAuthServer()
	s.Auth.GitHub = fakeOAuth{id: "gh-9", email: "user@test"}
	seedUser(t, as, "user@test", "correct-horse")
	u, err := as.UserByEmail(context.Background(), "user@test")
	if err != nil {
		t.Fatalf("seed lookup: %v", err)
	}
	logged := captureLog(t)

	w := httptest.NewRecorder()
	s.oauthCallback(auth.ProviderGitHub)(w, oauthCallbackReq(s, auth.ProviderGitHub))
	if w.Code != http.StatusFound {
		t.Fatalf("callback status %d, want 302", w.Code)
	}
	if n := len(accountCreatedLines(logged)); n != 0 {
		t.Errorf("linking a provider onto an existing account was recorded as a signup: %s", logged.String())
	}
	if n := countSignupEvents(t, audit, u.ID); n != 0 {
		t.Errorf("auth.signup rows for a link = %d, want 0", n)
	}
	// The callback really did run all the way through.
	events, err := audit.ListAudit(store.AuditFilter{OwnerID: u.ID, Action: auditActionOAuthGitHub})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("auth.oauth.github rows = %d, want 1; the callback did not finish and this test proves nothing", len(events))
	}
}

// TestNothingElseOnTheAuthSurfaceLooksLikeACreation keeps the grep honest: the
// count it returns has to be accounts, so a login and a signup on an address that
// already has one must not write the phrase it matches.
func TestNothingElseOnTheAuthSurfaceLooksLikeACreation(t *testing.T) {
	s, as, _ := auditAuthServer()
	seedUser(t, as, "user@test", "correct-horse")
	logged := captureLog(t)

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "user@test", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("login status %d, want 200", w.Code)
	}
	w2 := httptest.NewRecorder()
	s.signup(w2, credsReq("/api/auth/signup", "user@test", "correct-horse"))
	if w2.Code != http.StatusOK {
		t.Fatalf("signup on a taken address status %d, want 200", w2.Code)
	}
	if n := len(accountCreatedLines(logged)); n != 0 {
		t.Errorf("a login and a signup that created nothing wrote %d account-created lines: %s", n, logged.String())
	}
}
