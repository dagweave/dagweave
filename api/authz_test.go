package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// checkerFor builds an EmbeddedChecker whose owning team (= user id, teams off)
// grants userID the given coarse role. It is the RBAC-on wiring used by the
// handler tests.
func checkerFor(userID string, role authz.Role) authz.Checker {
	as := auth.NewMemoryStore()
	_ = as.AddMember(context.Background(), auth.TeamMember{TeamID: userID, UserID: userID, Role: role})
	return BuildEmbeddedChecker(as, false, nil)
}

// ownedWorkflowObj is the object an owner-scoped read mints, for the tests that call authorize
// directly instead of through a handler. authorize refuses an id no read returned, so a
// fabricated one cannot stand in for a real workflow.
func ownedWorkflowObj(t *testing.T, st store.Store, id, owner string) authz.Object {
	t.Helper()
	_, obj, err := store.OwnedWorkflow(st, id, owner)
	if err != nil {
		t.Fatalf("OwnedWorkflow(%q, %q): %v", id, owner, err)
	}
	return obj
}

// allowOnly answers yes to the listed actions and no to every other, so a test can hold one
// action while missing its neighbour. Every coarse role holds run:read and both run payload
// actions together, so this is how a handler is asked which of them it actually gates on.
type allowOnly map[authz.Action]bool

func allowing(acts ...authz.Action) allowOnly {
	set := allowOnly{}
	for _, a := range acts {
		set[a] = true
	}
	return set
}

func (a allowOnly) Can(_ context.Context, _ authz.Subject, act authz.Action, _ authz.Object) (bool, error) {
	return a[act], nil
}

func (a allowOnly) ListObjects(context.Context, authz.Subject, authz.Action, string) ([]string, error) {
	return nil, nil
}

func (a allowOnly) Grant(context.Context, authz.Object, string, authz.Subject) error  { return nil }
func (a allowOnly) Revoke(context.Context, authz.Object, string, authz.Subject) error { return nil }

func (a allowOnly) GrantsFor(context.Context, authz.Object) ([]authz.Grantee, error) {
	return nil, nil
}

// TestUpdateWorkflowRBACOff is the no-op proof: with RBAC off (Authz nil) a viewer-role user
// still succeeds at a write. The role table is never consulted.
func TestUpdateWorkflowRBACOff(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	s := &Server{Store: st} // Authz nil == RBAC_ENABLED off

	w := httptest.NewRecorder()
	r := reqAs(http.MethodPut, `{"name":"w2","nodes":[],"edges":[]}`, "u1")
	r.SetPathValue("id", id)
	s.updateWorkflow(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("RBAC off: update status %d, want 200 (a viewer-role user must not be gated)", w.Code)
	}
}

// TestUpdateWorkflowRBACOn proves the flag flips the gate on: the same viewer-role user is now
// denied 403, while an editor-role user succeeds.
func TestUpdateWorkflowRBACOn(t *testing.T) {
	// Viewer: denied.
	{
		st := store.NewMemory()
		id, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
		s := &Server{Store: st, Authz: checkerFor("u1", authz.RoleViewer)}
		w := httptest.NewRecorder()
		r := reqAs(http.MethodPut, `{"name":"w2","nodes":[],"edges":[]}`, "u1")
		r.SetPathValue("id", id)
		s.updateWorkflow(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("RBAC on, viewer: update status %d, want 403", w.Code)
		}
	}
	// Editor: allowed.
	{
		st := store.NewMemory()
		id, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
		s := &Server{Store: st, Authz: checkerFor("u1", authz.RoleEditor)}
		w := httptest.NewRecorder()
		r := reqAs(http.MethodPut, `{"name":"w2","nodes":[],"edges":[]}`, "u1")
		r.SetPathValue("id", id)
		s.updateWorkflow(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("RBAC on, editor: update status %d, want 200", w.Code)
		}
	}
}

// TestDeleteWorkflowRBAC: delete needs admin+; an editor is denied, an admin
// passes. Confirms the role table reaches the delete verb through authorize.
func TestDeleteWorkflowRBAC(t *testing.T) {
	editorSt := store.NewMemory()
	eid, _ := editorSt.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	editor := &Server{Store: editorSt, Authz: checkerFor("u1", authz.RoleEditor)}
	w := httptest.NewRecorder()
	r := reqAs(http.MethodDelete, ``, "u1")
	r.SetPathValue("id", eid)
	editor.deleteWorkflow(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("editor delete: status %d, want 403", w.Code)
	}

	adminSt := store.NewMemory()
	aid, _ := adminSt.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	admin := &Server{Store: adminSt, Authz: checkerFor("u1", authz.RoleAdmin)}
	w = httptest.NewRecorder()
	r = reqAs(http.MethodDelete, ``, "u1")
	r.SetPathValue("id", aid)
	admin.deleteWorkflow(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("admin delete: status %d, want 204", w.Code)
	}
}

// TestAuthorizeComposition exercises the helper directly: authz-deny is 403, an authz-pass is
// nil, and the seam off is nil (a no-op).
func TestAuthorizeComposition(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	obj := ownedWorkflowObj(t, st, id, "u1")

	// Both seams off: always nil, whatever the action/feature.
	off := &Server{}
	if err := off.authorize(reqAs(http.MethodPost, ``, "u1"), authz.ActionWorkflowWrite, obj); err != nil {
		t.Fatalf("both off: authorize = %v, want nil (no-op)", err)
	}

	// Authz denies (viewer + write) -> 403.
	denyAuthz := &Server{
		Authz: checkerFor("u1", authz.RoleViewer),
	}
	err := denyAuthz.authorize(reqAs(http.MethodPost, ``, "u1"), authz.ActionWorkflowWrite, obj)
	if he, ok := err.(*httpError); !ok || he.status != http.StatusForbidden {
		t.Fatalf("authz deny: err = %v, want *httpError 403", err)
	}

	// Authz allows (editor + write) -> nil.
	allow := &Server{
		Authz: checkerFor("u1", authz.RoleEditor),
	}
	if err := allow.authorize(reqAs(http.MethodPost, ``, "u1"), authz.ActionWorkflowWrite, obj); err != nil {
		t.Fatalf("both pass: authorize = %v, want nil", err)
	}
}

// fgaBootstrapAuth drives BuildFGAChecker at a stub that refuses everything and
// returns the Authorization header its first call carried. The bootstrap store
// creation is the first thing on the wire, and a 400 stops the SDK there, so the
// header is all this reads: whether the call succeeds is not the question.
func fgaBootstrapAuth(t *testing.T, apiToken string) string {
	t.Helper()
	var mu sync.Mutex
	var got string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Get("Authorization")
		mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"validation_error","message":"stub"}`))
	}))
	defer stub.Close()

	if _, err := BuildFGAChecker(auth.NewMemoryStore(), false, nil, stub.URL, "", "", apiToken); err == nil {
		t.Fatal("the stub refused the bootstrap and BuildFGAChecker returned no error, so it never reached the wire")
	}
	mu.Lock()
	defer mu.Unlock()
	return got
}

// TestFGAClientCarriesItsAPIToken: without credentials every authorization decision would
// travel unauthenticated, and anything that could reach the OpenFGA port could read and
// rewrite the store behind it.
func TestFGAClientCarriesItsAPIToken(t *testing.T) {
	if got := fgaBootstrapAuth(t, "s3cret"); got != "Bearer s3cret" {
		t.Fatalf("the openfga bootstrap call carried Authorization %q, want \"Bearer s3cret\"", got)
	}
}

// TestFGAClientWithoutATokenSendsNone pins the other direction: an OpenFGA
// started with no preshared key refuses a request that carries one, and that is
// what scripts/integration-test.sh stands up.
func TestFGAClientWithoutATokenSendsNone(t *testing.T) {
	if got := fgaBootstrapAuth(t, ""); got != "" {
		t.Fatalf("with no OPENFGA_API_TOKEN the bootstrap call carried Authorization %q, want none", got)
	}
}
