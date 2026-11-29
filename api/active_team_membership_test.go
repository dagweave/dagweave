package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// twoTenantServer wires a teams-on server with TWO teams owning different
// workflows, plus mallory, a member of acme only. The second team is what makes
// this a tenancy test: a removed member must reach neither team's rows.
func twoTenantServer(t *testing.T) (*Server, *auth.MemoryStore, auth.User) {
	t.Helper()
	as := auth.NewMemoryStore()
	ctx := context.Background()
	for _, id := range []string{"acme", "globex"} {
		if err := as.CreateTeam(ctx, auth.Team{ID: id}); err != nil {
			t.Fatalf("CreateTeam %s: %v", id, err)
		}
	}
	seedUser(t, as, "mallory@test", "correct-horse-battery")
	u, err := as.UserByEmail(ctx, "mallory@test")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	// ownerID aliases the personal team onto the user id, so it is keyed on that.
	if err := as.CreateTeam(ctx, auth.Team{ID: u.ID, Personal: true}); err != nil {
		t.Fatalf("CreateTeam personal: %v", err)
	}
	for _, m := range []auth.TeamMember{
		{TeamID: u.ID, UserID: u.ID, Role: auth.RoleOwner},
		{TeamID: "acme", UserID: u.ID, Role: auth.RoleEditor},
	} {
		if err := as.AddMember(ctx, m); err != nil {
			t.Fatalf("AddMember %s: %v", m.TeamID, err)
		}
	}

	mem := store.NewMemory()
	if _, err := mem.Create(json.RawMessage(`{"name":"acme secret"}`), "acme secret", "", "acme"); err != nil {
		t.Fatalf("create acme workflow: %v", err)
	}
	if _, err := mem.Create(json.RawMessage(`{"name":"globex secret"}`), "globex secret", "", "globex"); err != nil {
		t.Fatalf("create globex workflow: %v", err)
	}

	s := &Server{
		Store:        mem,
		Auth:         &Auth{Sessions: auth.NewSessions(as, 0), Store: as},
		TeamsEnabled: true,
	}
	return s, as, u
}

// listWorkflowNamesAs runs the list through requireAuth with a real session
// cookie, so the pinned active team resolves exactly as it does in production.
func listWorkflowNamesAs(t *testing.T, s *Server, token string) []string {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/workflows", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	s.requireAuth(s.listWorkflows)(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("listWorkflows status %d: %s", w.Code, w.Body.String())
	}
	var out []store.Summary
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	names := make([]string, 0, len(out))
	for _, sum := range out {
		names = append(names, sum.Name)
	}
	return names
}

// TestRemovedMemberLosesPinnedTeamScope: a pinned active team is a claim about
// membership, so it has to be re-checked on every request. Without that, removing
// mallory from acme leaves her reading and writing acme's rows until her session
// expires.
func TestRemovedMemberLosesPinnedTeamScope(t *testing.T) {
	s, as, u := twoTenantServer(t)
	ctx := context.Background()

	token, err := s.Auth.Sessions.Issue(ctx, u.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if err := as.SetActiveTeam(ctx, auth.HashToken(token), "acme"); err != nil {
		t.Fatalf("SetActiveTeam: %v", err)
	}

	// A live membership must still honour the pin, or the fix has broken switching.
	if got := listWorkflowNamesAs(t, s, token); len(got) != 1 || got[0] != "acme secret" {
		t.Fatalf("member sees %v, want [acme secret]", got)
	}

	if err := as.RemoveMember(ctx, "acme", u.ID); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}

	got := listWorkflowNamesAs(t, s, token)
	for _, name := range got {
		if name == "acme secret" {
			t.Errorf("removed member still reads acme's workflow: %v", got)
		}
		if name == "globex secret" {
			t.Errorf("removed member reads a third tenant's workflow: %v", got)
		}
	}
}

// TestActiveTeamIDDropsNonMemberPin covers the resolver directly, so any other
// caller of it gets the same answer.
func TestActiveTeamIDDropsNonMemberPin(t *testing.T) {
	s, as, u := twoTenantServer(t)
	ctx := context.Background()

	token, err := s.Auth.Sessions.Issue(ctx, u.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	// globex is a real team mallory was never in: a pin she should never hold.
	if err := as.SetActiveTeam(ctx, auth.HashToken(token), "globex"); err != nil {
		t.Fatalf("SetActiveTeam: %v", err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/workflows", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	if got, err := s.activeTeamID(r, u); got != "" || err != nil {
		t.Errorf("activeTeamID = %q, %v for a team the user is not in, want empty and no error", got, err)
	}
}
