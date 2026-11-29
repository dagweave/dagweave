// What two open routes answer through the mux rather than through a handler
// call. Both read an owner or a team out of the request context, and the mount
// they are registered on runs no middleware that puts one there, so a test that
// drives the handler by hand agrees with production about everything except the
// thing that is broken.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// throughTheMount drives a request the way a browser reaches the API: Handler(),
// which is cors over csrf over browserMux. Calling a handler, or a wrapper around
// one, skips the registration being tested here.
func throughTheMount(s *Server, r *http.Request, session string) *httptest.ResponseRecorder {
	r.Header.Set(csrfHeader, "1")
	if session != "" {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// compileThroughTheMount posts a document that decomposes, so ?mode=registry
// really reaches the mint and its gate.
func compileThroughTheMount(s *Server, mode, session string) *httptest.ResponseRecorder {
	target := "/api/compile"
	if mode != "" {
		target += "?mode=" + mode
	}
	return throughTheMount(s, httptest.NewRequest(http.MethodPost, target, strings.NewReader(registryCompileIR)), session)
}

// TestRegistryCompileThroughTheMountedRoute is the RBAC-on half of the table.
//
// The editor row covers a missing owner: the gate resolves the owning team from the
// request context, the mount puts nothing there, and the empty owner is
// store.GlobalOwner, which the embedded checker answers read-only for. A write gate
// would then refuse every caller while TestCompileRegistryGatesOnTemplateWrite still
// passed, because it calls s.requireAuth(s.compile) and requireAuth is what resolves
// the team.
//
// The viewer row shows the gate cannot be dropped: the same route has to keep
// refusing a role that may not write.
func TestRegistryCompileThroughTheMountedRoute(t *testing.T) {
	s, as, viewer, editor := compileRegistryServer(t)

	if w := compileThroughTheMount(s, "registry", pinnedSession(t, s, as, editor)); w.Code != http.StatusOK {
		t.Errorf("editor, RBAC on, signed in: %d, want 200; through the mount the same request the handler answers 200 for: %s", w.Code, w.Body.String())
	}
	if w := compileThroughTheMount(s, "registry", pinnedSession(t, s, as, viewer)); w.Code != http.StatusForbidden {
		t.Errorf("viewer, RBAC on, signed in: %d, want 403: %s", w.Code, w.Body.String())
	}
	if w := compileThroughTheMount(s, "registry", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no session, RBAC on: %d, want 401; the mint has demanded a user since q69.4: %s", w.Code, w.Body.String())
	}
	// The front door. A registry export is a write and gated; pasting a document is neither.
	if w := compileThroughTheMount(s, "", ""); w.Code != http.StatusOK {
		t.Errorf("no session, plain compile: %d, want 200; the anonymous surface is the front door: %s", w.Code, w.Body.String())
	}
}

// TestRegistryCompileAuthOffThroughTheMountedRoute holds the quickstart: no auth,
// no session, one tenant minting under GlobalOwner, and the export works.
func TestRegistryCompileAuthOffThroughTheMountedRoute(t *testing.T) {
	mem := store.NewMemory()
	s := &Server{Store: mem, Templates: mem}
	if w := compileThroughTheMount(s, "registry", ""); w.Code != http.StatusOK {
		t.Errorf("auth off, no session: %d, want 200: %s", w.Code, w.Body.String())
	}
}

// TestRegistryCompileImpersonationThroughTheMountedRoute drives the read-mostly
// gate with RBAC off, so a 403 can only have come from the impersonation branch
// of authorize. That branch reads the overlay requireAuth attaches, which makes
// of authorize. That branch reads the overlay requireAuth attaches, which makes
// the mounted route the one place a support session could mint into a user's
// registry as them.
func TestRegistryCompileImpersonationThroughTheMountedRoute(t *testing.T) {
	s, as, _, editor := compileRegistryServer(t)
	s.Authz = nil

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
	if w := compileThroughTheMount(s, "registry", token); w.Code != http.StatusForbidden {
		t.Errorf("impersonated, RBAC off: %d, want 403: %s", w.Code, w.Body.String())
	}
}

// catalogTeams is a fixture where the caller's own team and the team they are
// working in hold different plans, so an answer can say which one it asked about.
type catalogTeams struct {
	s        *Server
	as       *auth.MemoryStore
	sessions *auth.Sessions
}

// catalogServer wires auth and teams over the real auth store, so
// the team rows are real.
func catalogServer(t *testing.T) catalogTeams {
	t.Helper()
	as := auth.NewMemoryStore()
	ctx := context.Background()
	for _, tm := range []auth.Team{{ID: "acme"}, {ID: "thrift"}} {
		if err := as.CreateTeam(ctx, tm); err != nil {
			t.Fatalf("CreateTeam %s: %v", tm.ID, err)
		}
	}
	sessions := auth.NewSessions(as, 0)
	return catalogTeams{
		s: &Server{
			Store:        store.NewMemory(),
			Auth:         &Auth{Sessions: sessions, Store: as},
			TeamsEnabled: true,
		},
		as:       as,
		sessions: sessions,
	}
}

// member seeds a user with a personal team, joins them to teamID, and
// returns a session pinned there. An empty teamID leaves the session on the
// personal team, which is what a caller who never touched the switcher has.
func (c catalogTeams) member(t *testing.T, email, plan, teamID string) string {
	t.Helper()
	ctx := context.Background()
	seedUser(t, c.as, email, "correct-horse-battery")
	u, err := c.as.UserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("UserByEmail %s: %v", email, err)
	}
	if err := c.as.CreateTeam(ctx, auth.Team{ID: u.ID, Personal: true}); err != nil {
		t.Fatalf("personal team for %s: %v", email, err)
	}
	token, err := c.sessions.Issue(ctx, u.ID)
	if err != nil {
		t.Fatalf("Issue %s: %v", email, err)
	}
	if teamID == "" {
		return token
	}
	if err := c.as.AddMember(ctx, auth.TeamMember{TeamID: teamID, UserID: u.ID, Role: auth.RoleEditor}); err != nil {
		t.Fatalf("AddMember %s: %v", email, err)
	}
	if err := c.as.SetActiveTeam(ctx, auth.HashToken(token), teamID); err != nil {
		t.Fatalf("SetActiveTeam %s: %v", email, err)
	}
	return token
}

// catalogBodies drives GET /api/catalog through the mux and counts the listings
// that came back with their WorkflowTemplate. The count is the whole answer: every
// caller is listed the same items, and the body is what the gate withholds.
func catalogBodies(t *testing.T, s *Server, session string) (items, bodies int) {
	t.Helper()
	w := throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/catalog", nil), session)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/catalog = %d, want 200: the listing is open and stays open", w.Code)
	}
	var got []registry.NodeTypeInfo
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode the listing: %v", err)
	}
	for _, it := range got {
		if it.Wft != "" {
			bodies++
		}
	}
	return len(got), bodies
}

// TestCatalogIsWholeThroughTheMountedRoute: there is no gate, so the listing is
// whole for a caller holding nothing.
func TestCatalogIsWholeThroughTheMountedRoute(t *testing.T) {
	s := &Server{Store: store.NewMemory()}
	items, bodies := catalogBodies(t, s, "")
	if items == 0 || bodies != items {
		t.Errorf("%d of %d listings carried a body, want all of them", bodies, items)
	}
}
