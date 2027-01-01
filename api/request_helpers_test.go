package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// The smallest document the write paths accept, for a test whose subject is not its shape.
const emptyIR = `{"name":"w","nodes":[],"edges":[]}`

// reqAs builds a request whose context carries user uid, so ownerID resolves to
// uid (the user's personal team id) exactly as an authed request would.
func reqAs(method, body, uid string) *http.Request {
	r := httptest.NewRequest(method, "/", bytes.NewReader([]byte(body)))
	return r.WithContext(contextWithUser(r.Context(), auth.User{ID: uid}))
}

func mustList(t *testing.T, st store.Store, owner string) []store.Summary {
	t.Helper()
	list, err := st.List(owner)
	if err != nil {
		t.Fatalf("List(%q): %v", owner, err)
	}
	return list
}

// teamsOnServer builds a teams-on server backed by an in-memory auth store.
func teamsOnServer() (*Server, *auth.MemoryStore) {
	as := auth.NewMemoryStore()
	s := &Server{
		Store:        store.NewMemory(),
		Auth:         &Auth{Sessions: auth.NewSessions(as, 0), Store: as, BaseURL: "https://app.test"},
		TeamsEnabled: true,
	}
	return s, as
}

// reqAsTeamMember builds a request with the user in context and the active team
// pinned, so s.ownerID resolves to teamID (TeamsEnabled is on in teamsOnServer).
func reqAsTeamMember(method, body string, u auth.User, teamID string) *http.Request {
	r := httptest.NewRequest(method, "/", bytes.NewReader([]byte(body)))
	ctx := contextWithUser(r.Context(), u)
	ctx = contextWithActiveTeam(ctx, teamID)
	return r.WithContext(ctx)
}

// auditedAdminServer is auth on, admin@test in the superadmin allowlist, alice
// and bob each owning a team, and an audit trail.
func auditedAdminServer(t *testing.T) (*Server, *auth.MemoryStore, *store.Memory) {
	t.Helper()
	as := auth.NewMemoryStore()
	ms := store.NewMemory()
	ctx := context.Background()

	mkAdminUser(t, as, "admin@test")
	mkAdminUser(t, as, "alice@test")

	if err := as.CreateTeam(ctx, auth.Team{ID: "alice@test", Name: "alice@test", Personal: true}); err != nil {
		t.Fatalf("CreateTeam alice: %v", err)
	}
	if err := as.CreateTeam(ctx, auth.Team{ID: "bob@test", Name: "bob@test", Personal: true}); err != nil {
		t.Fatalf("CreateTeam bob: %v", err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: "alice@test", Role: auth.RoleOwner}); err != nil {
		t.Fatalf("AddMember alice: %v", err)
	}

	s := &Server{
		Store: ms,
		Audit: ms,
		Auth: &Auth{
			Sessions:    auth.NewSessions(as, 0),
			Store:       as,
			AdminEmails: map[string]bool{"admin@test": true},
		},
		TeamsEnabled: true,
	}
	return s, as, ms
}
