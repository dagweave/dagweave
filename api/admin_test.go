package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// adminServer builds a server with auth on, a superadmin allowlist, and a small
// cross-team dataset: two personal teams (alice/free, bob/pro), each owning some
// workflows and runs, plus a third non-admin user with no resources.
func adminServer(t *testing.T) (*Server, *auth.MemoryStore) {
	t.Helper()
	as := auth.NewMemoryStore()
	ms := store.NewMemory()
	ctx := context.Background()

	// Users. admin@test is a superadmin; alice/bob are ordinary users.
	mkAdminUser(t, as, "admin@test")
	mkAdminUser(t, as, "alice@test")
	mkAdminUser(t, as, "bob@test")

	// Teams (owner_id == team id). alice on free, bob on pro.
	as.CreateTeam(ctx, auth.Team{ID: "alice@test", Name: "alice@test", Personal: true})
	as.CreateTeam(ctx, auth.Team{ID: "bob@test", Name: "bob@test", Personal: true})

	// Workflows: alice 2, bob 1. Plus a seeded example (GlobalOwner) that must not
	// count toward any team.
	ms.Create(json.RawMessage(`{}`), "a1", "", "alice@test")
	ms.Create(json.RawMessage(`{}`), "a2", "", "alice@test")
	ms.Create(json.RawMessage(`{}`), "b1", "", "bob@test")
	ms.Seed("ex", "example", json.RawMessage(`{}`))

	// Runs: alice 3, bob 0.
	ms.CreateRun(store.Run{OwnerID: "alice@test", WorkflowID: "a1"})
	ms.CreateRun(store.Run{OwnerID: "alice@test", WorkflowID: "a1"})
	ms.CreateRun(store.Run{OwnerID: "alice@test", WorkflowID: "a2"})

	s := &Server{
		Store: ms,
		Auth: &Auth{
			Sessions:    auth.NewSessions(as, 0),
			Store:       as,
			AdminEmails: map[string]bool{"admin@test": true},
		},
	}
	return s, as
}

// mkAdminUser seeds a verified user with a known password.
func mkAdminUser(t *testing.T, as *auth.MemoryStore, email string) {
	t.Helper()
	seedUser(t, as, email, "correct-horse")
	u, err := as.UserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("lookup %s: %v", email, err)
	}
	// Mark verified so the gate holds even if email verification is later enforced.
	if err := as.SetEmailVerified(context.Background(), u.ID); err != nil {
		t.Fatalf("verify %s: %v", email, err)
	}
}

// getStats issues a session for email (empty = anonymous) and calls the mounted
// route through the full handler, returning the recorder.
func getStats(t *testing.T, s *Server, as *auth.MemoryStore, email string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/admin/stats", nil)
	if email != "" {
		u, err := as.UserByEmail(context.Background(), email)
		if err != nil {
			t.Fatalf("lookup %s: %v", email, err)
		}
		token, err := s.Auth.Sessions.Issue(context.Background(), u.ID)
		if err != nil {
			t.Fatalf("issue session: %v", err)
		}
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// TestAdminStatsSuperadmin proves a configured superadmin gets 200 with correct
// cross-team aggregates.
func TestAdminStatsSuperadmin(t *testing.T) {
	s, as := adminServer(t)

	w := getStats(t, s, as, "admin@test")
	if w.Code != http.StatusOK {
		t.Fatalf("superadmin status = %d, want 200 (body %s)", w.Code, w.Body)
	}

	var got adminStatsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.TotalUsers != 3 {
		t.Errorf("TotalUsers = %d, want 3", got.TotalUsers)
	}
	if got.TotalTeams != 2 {
		t.Errorf("TotalTeams = %d, want 2", got.TotalTeams)
	}
	if got.TotalWorkflows != 3 {
		t.Errorf("TotalWorkflows = %d, want 3 (examples excluded)", got.TotalWorkflows)
	}
	if got.TotalRuns != 3 {
		t.Errorf("TotalRuns = %d, want 3", got.TotalRuns)
	}
	// Top team by activity is alice (2 workflows + 3 runs).
	if len(got.TopTeams) == 0 || got.TopTeams[0].TeamID != "alice@test" ||
		got.TopTeams[0].Workflows != 2 || got.TopTeams[0].Runs != 3 {
		t.Errorf("top team = %+v, want alice 2wf/3runs first", got.TopTeams)
	}
	if got.TopTeamsCap != adminTopTeamsCap {
		t.Errorf("TopTeamsCap = %d, want %d", got.TopTeamsCap, adminTopTeamsCap)
	}
}

// The console shows how much a team logged this month and which of its caps differ from the plan default. A change of plan leaves a generous override standing, so showing it next to the default is the only way anyone finds out.
//
// Free cannot dispatch at all, so the displaced default is a real zero and must arrive as one, not as "no default".
func TestAdminStatsShowsLogVolumeAndOverrides(t *testing.T) {
	s, as := adminServer(t)
	ms := s.Store.(*store.Memory)

	period := monthStart(time.Now())
	ms.RecordLogBytes("alice@test", period, 1_000, scrapedAt(1))
	ms.RecordLogBytes("alice@test", period, 1_000+12*bytesPerGB, scrapedAt(2))

	w := getStats(t, s, as, "admin@test")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body)
	}
	var got adminStatsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	rows := map[string]adminTeamRow{}
	for _, r := range got.TopTeams {
		rows[r.TeamID] = r
	}

	alice := rows["alice@test"]
	if alice.LogBytes == nil {
		t.Fatal("alice was metered this month and the console reports nothing")
	}
	if *alice.LogBytes != 12*bytesPerGB {
		t.Errorf("alice logBytes = %d, want %d", *alice.LogBytes, uint64(12*bytesPerGB))
	}

	bob := rows["bob@test"]
	if bob.LogBytes != nil {
		t.Errorf("bob logBytes = %d; an unmetered team must be absent, not zero", *bob.LogBytes)
	}
}

// Ingest under an owner id no team answers to has nowhere else to appear. The leaderboard joins the ledger onto known teams, so an untagged connector push would fill the disk with bytes no team is counted for. Drop it here too.
//
// The two tenant strings are Loki's default tenant (where a push with no tenant lands) and a team id that no longer resolves.
func TestAdminStatsShowsIngestNoTeamAnswersFor(t *testing.T) {
	s, as := adminServer(t)
	ms := s.Store.(*store.Memory)
	period := monthStart(time.Now())

	meterPeriod(t, ms, "alice@test", period, 3*bytesPerGB)
	meterPeriod(t, ms, "fake", period, 7*bytesPerGB)
	meterPeriod(t, ms, "team-nobody-answers-to", period, 9*bytesPerGB)

	w := getStats(t, s, as, "admin@test")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body)
	}
	var got adminStatsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	// Biggest first, so the top row is the one to chase.
	want := []adminLogTenant{
		{Tenant: "team-nobody-answers-to", Bytes: 9 * bytesPerGB},
		{Tenant: "fake", Bytes: 7 * bytesPerGB},
	}
	if len(got.UnattributedLogTenants) != len(want) {
		t.Fatalf("unattributed = %+v, want %+v", got.UnattributedLogTenants, want)
	}
	for i, exp := range want {
		if got.UnattributedLogTenants[i] != exp {
			t.Errorf("unattributed[%d] = %+v, want %+v", i, got.UnattributedLogTenants[i], exp)
		}
	}

	// A metered team is attributed, so it belongs on its own row and nowhere here.
	for _, row := range got.UnattributedLogTenants {
		if row.Tenant == "alice@test" {
			t.Errorf("alice is a team and was listed as unattributed: %+v", row)
		}
	}
	for _, row := range got.TopTeams {
		if row.TeamID != "alice@test" {
			continue
		}
		if row.LogBytes == nil || *row.LogBytes != 3*bytesPerGB {
			t.Errorf("alice logBytes = %v, want her own %d", row.LogBytes, uint64(3*bytesPerGB))
		}
	}
}

// TestAdminStatsNormalUser404 proves an ordinary authenticated user gets a bare 404 (never 403), so the endpoint's existence is not revealed.
func TestAdminStatsNormalUser404(t *testing.T) {
	s, as := adminServer(t)

	w := getStats(t, s, as, "alice@test")
	if w.Code != http.StatusNotFound {
		t.Fatalf("normal user status = %d, want 404", w.Code)
	}
	// The claim is byte-identity with a route that is not there, so that is what it is compared against.
	absent := httptest.NewRecorder()
	s.Handler().ServeHTTP(absent, httptest.NewRequest(http.MethodGet, "/api/admin/no-such-route", nil))
	if absent.Code != http.StatusNotFound {
		t.Fatalf("the unregistered route this compares against answered %d, want 404: with nothing to be "+
			"identical to, the comparison below proves nothing", absent.Code)
	}
	if w.Body.String() != absent.Body.String() || w.Header().Get("Content-Type") != absent.Header().Get("Content-Type") {
		t.Errorf("alice's refusal is %q (%s) where an unregistered route answers %q (%s); requireSuperadmin "+
			"gives a bare 404 rather than a 403 so the admin surface is invisible, and any body of its own "+
			"tells an ordinary tenant both that the route is there and that they were refused rather than lost",
			w.Body.String(), w.Header().Get("Content-Type"), absent.Body.String(), absent.Header().Get("Content-Type"))
	}
}

// TestAdminStatsAnonymous404 proves an unauthenticated caller also gets 404.
func TestAdminStatsAnonymous404(t *testing.T) {
	s, as := adminServer(t)

	w := getStats(t, s, as, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("anonymous status = %d, want 404", w.Code)
	}
}

// TestAdminStatsNoAdminEmails404 proves that with ADMIN_EMAILS unset even the
// would-be admin account is a normal user (404).
func TestAdminStatsNoAdminEmails404(t *testing.T) {
	s, as := adminServer(t)
	s.Auth.AdminEmails = nil // simulate ADMIN_EMAILS unset

	w := getStats(t, s, as, "admin@test")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status with no ADMIN_EMAILS = %d, want 404", w.Code)
	}
}

// An ADMIN_EMAILS entry with no account behind it must not hand the superadmin role to whoever signs up on that address first. With verification off, signup mints the account already verified, and the gate only asked for a verified address when verification was on.
func TestSignupCannotClaimAnUnregisteredAdminAddress(t *testing.T) {
	s, as := adminServer(t)
	if s.verificationOn() {
		t.Fatal("the fixture has verification on, which is the configuration the gap is absent from")
	}
	s.Auth.AdminEmails["operator@test.com"] = true

	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "operator@test.com", "squatters-password"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup on the allowlisted address: status %d, want 200 (%s); the address stays claimable and "+
			"the account is just an ordinary one", w.Code, w.Body)
	}
	u, err := as.UserByEmail(context.Background(), "operator@test.com")
	if err != nil {
		t.Fatalf("the signup created no account: %v", err)
	}
	if got := getStats(t, s, as, "operator@test.com"); got.Code != http.StatusNotFound {
		t.Fatalf("a stranger who signed up on an ADMIN_EMAILS address reads /api/admin/stats: status %d, want "+
			"404; that surface impersonates any user", got.Code)
	}

	// The operator who really holds the mailbox, or whom the seed provisioned, still gets in.
	if err := as.SetEmailVerified(context.Background(), u.ID); err != nil {
		t.Fatalf("SetEmailVerified: %v", err)
	}
	if got := getStats(t, s, as, "operator@test.com"); got.Code != http.StatusOK {
		t.Fatalf("a verified allowlisted address gets status %d, want 200; ADMIN_EMAILS would name nobody at "+
			"all", got.Code)
	}
}
