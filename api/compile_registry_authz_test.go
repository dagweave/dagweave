package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"

	"github.com/dagweave/dagweave/authz"
)

// registryCompileIR decomposes into a child template, so the ?mode=registry
// branch really mints into the registry rather than short-circuiting.
const registryCompileIR = `{"name":"gate","nodes":[{"id":"s1","typeId":"run-script","config":{"language":"bash","source":"echo hi"}}],"edges":[]}`

// compileRegistryServer wires an authed, RBAC-on, teams-on server where acme has
// both a viewer and an editor, so one request can be replayed as each role.
func compileRegistryServer(t *testing.T) (*Server, *auth.MemoryStore, auth.User, auth.User) {
	t.Helper()
	as := auth.NewMemoryStore()
	ctx := context.Background()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	mk := func(email string, role authz.Role) auth.User {
		seedUser(t, as, email, "correct-horse-battery")
		u, err := as.UserByEmail(ctx, email)
		if err != nil {
			t.Fatalf("UserByEmail %s: %v", email, err)
		}
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: u.ID, Role: role}); err != nil {
			t.Fatalf("AddMember %s: %v", email, err)
		}
		return u
	}
	viewer := mk("viewer@test", auth.RoleViewer)
	editor := mk("editor@test", auth.RoleEditor)

	mem := store.NewMemory()
	s := &Server{
		Store:        mem,
		Templates:    mem,
		Auth:         &Auth{Sessions: auth.NewSessions(as, 0), Store: as},
		Authz:        BuildEmbeddedChecker(as, true, nil),
		TeamsEnabled: true,
	}
	return s, as, viewer, editor
}

// pinnedSession issues a session for u and pins it to acme, returning the cookie value.
func pinnedSession(t *testing.T, s *Server, as *auth.MemoryStore, u auth.User) string {
	t.Helper()
	token, err := s.Auth.Sessions.Issue(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if err := as.SetActiveTeam(context.Background(), auth.HashToken(token), "acme"); err != nil {
		t.Fatalf("SetActiveTeam: %v", err)
	}
	return token
}

// compileAs runs the registry compile through requireAuth with a real cookie, so
// the gate sees the same context production builds.
func compileAs(s *Server, token string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/compile?mode=registry", strings.NewReader(registryCompileIR))
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	s.requireAuth(s.compile)(w, r)
	return w
}

// TestCompileRegistryGatesOnTemplateWrite: ?mode=registry mints templates and
// replaces a workflow's ref set, and a ref dropped that way sends a
// DeleteResource down the connector's channel. A viewer must not reach it.
func TestCompileRegistryGatesOnTemplateWrite(t *testing.T) {
	s, as, viewer, editor := compileRegistryServer(t)

	if w := compileAs(s, pinnedSession(t, s, as, editor)); w.Code != http.StatusOK {
		t.Fatalf("editor compile status %d, want 200: %s", w.Code, w.Body.String())
	}
	if w := compileAs(s, pinnedSession(t, s, as, viewer)); w.Code != http.StatusForbidden {
		t.Errorf("viewer compile status %d, want 403: %s", w.Code, w.Body.String())
	}
}

// TestCompileRegistryRefusedWhileImpersonating: the read-mostly impersonation
// gate lives inside authorize, so a route that skips authorize lets a support
// admin mint into the user's registry as them.
func TestCompileRegistryRefusedWhileImpersonating(t *testing.T) {
	s, as, _, editor := compileRegistryServer(t)

	seedUser(t, as, "root@test", "correct-horse-battery")
	root, err := as.UserByEmail(context.Background(), "root@test")
	if err != nil {
		t.Fatalf("UserByEmail root: %v", err)
	}
	token, err := s.Auth.Sessions.IssueImpersonation(context.Background(), editor.ID, root.ID, time.Hour)
	if err != nil {
		t.Fatalf("IssueImpersonation: %v", err)
	}
	if err := as.SetActiveTeam(context.Background(), auth.HashToken(token), "acme"); err != nil {
		t.Fatalf("SetActiveTeam: %v", err)
	}
	if w := compileAs(s, token); w.Code != http.StatusForbidden {
		t.Errorf("impersonated compile status %d, want 403: %s", w.Code, w.Body.String())
	}
}

// TestCompileMonolithStaysOpen holds the line the fix must not cross: the default
// compile is a pure function on the posted IR and stays unauthenticated.
func TestCompileMonolithStaysOpen(t *testing.T) {
	s, _, _, _ := compileRegistryServer(t)
	w := httptest.NewRecorder()
	s.compile(w, httptest.NewRequest(http.MethodPost, "/api/compile", strings.NewReader(registryCompileIR)))
	if w.Code != http.StatusOK {
		t.Errorf("anonymous monolith compile status %d, want 200: %s", w.Code, w.Body.String())
	}
}

// TestCompileRegistryAuthOffUnchanged: with auth off there is no user, no roles
// and one team, so the gate has to stay a no-op.
func TestCompileRegistryAuthOffUnchanged(t *testing.T) {
	mem := store.NewMemory()
	s := &Server{Store: mem, Templates: mem}
	w := httptest.NewRecorder()
	s.compile(w, httptest.NewRequest(http.MethodPost, "/api/compile?mode=registry", strings.NewReader(registryCompileIR)))
	if w.Code != http.StatusOK {
		t.Errorf("auth-off registry compile status %d, want 200: %s", w.Code, w.Body.String())
	}
}
