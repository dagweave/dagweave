package api

import (
	"net/http"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// The id in authz.Object is not an ownership check. ownerResolver.OwnerTeam reads it for one
// type, repo; for every other type it answers with the caller's own team, so a handler could
// hand authorize another team's id and be told yes. These tests require that an id no
// owner-scoped read has returned is refused before either flag-gated seam is consulted.

// TestAuthorizeRefusesAFabricatedID: u1 is an admin of their own team and RBAC is on, so every
// role check passes, but the id belongs to u2. Only the owner-scoped store read beside the
// call stands between u1 and u2's workflow, so this asks authorize on its own.
func TestAuthorizeRefusesAFabricatedID(t *testing.T) {
	st := store.NewMemory()
	theirs, _ := st.Create([]byte(`{"name":"theirs"}`), "theirs", "", "u2")

	s := &Server{Store: st, Authz: checkerFor("u1", authz.RoleAdmin)}
	err := s.authorize(reqAs(http.MethodPut, ``, "u1"), authz.ActionWorkflowWrite, authz.Object{Type: "workflow", ID: theirs})
	if err == nil {
		t.Fatal("authorize accepted another tenant's workflow id; the id is decoration, not a check")
	}
	if he, ok := err.(*httpError); !ok || he.status != http.StatusForbidden {
		t.Fatalf("fabricated id: err = %v, want *httpError 403", err)
	}
}

// TestAuthorizeRefusesAFabricatedIDWithRBACOff decides where the gate goes. RBAC off (Authz
// nil) is the default deployment and makes authorize return nil on its first branch, so a
// check inside the flag-gated seam would leave the hole open in the most common setup. The
// impersonation gate already sits ahead of both flags for this reason, and so must this one.
func TestAuthorizeRefusesAFabricatedIDWithRBACOff(t *testing.T) {
	st := store.NewMemory()
	theirs, _ := st.Create([]byte(`{"name":"theirs"}`), "theirs", "", "u2")

	s := &Server{Store: st} // Authz nil: the seam is off
	if err := s.authorize(reqAs(http.MethodPut, ``, "u1"), authz.ActionWorkflowWrite, authz.Object{Type: "workflow", ID: theirs}); err == nil {
		t.Fatal("both seams off: authorize accepted another tenant's id; the gate is inside a flag")
	}
}

// TestAuthorizeAcceptsAVerifiedID is the other half: without it, refusing every id would pass.
func TestAuthorizeAcceptsAVerifiedID(t *testing.T) {
	st := store.NewMemory()
	mine, _ := st.Create([]byte(`{"name":"mine"}`), "mine", "", "u1")

	_, obj, err := store.OwnedWorkflow(st, mine, "u1")
	if err != nil {
		t.Fatalf("OwnedWorkflow on the caller's own workflow: %v", err)
	}
	s := &Server{Store: st, Authz: checkerFor("u1", authz.RoleAdmin)}
	if err := s.authorize(reqAs(http.MethodPut, ``, "u1"), authz.ActionWorkflowWrite, obj); err != nil {
		t.Fatalf("verified id: authorize = %v, want nil", err)
	}
}

// TestOwnedWorkflowRefusesAnotherTenant: the mint is the read, so an id that is not the
// caller's never becomes an Object at all.
func TestOwnedWorkflowRefusesAnotherTenant(t *testing.T) {
	st := store.NewMemory()
	theirs, _ := st.Create([]byte(`{"name":"theirs"}`), "theirs", "", "u2")

	if _, obj, err := store.OwnedWorkflow(st, theirs, "u1"); err == nil {
		t.Fatalf("OwnedWorkflow minted %+v for another tenant's id", obj)
	}
}

// TestAuthorizeAllowsCollectionScope keeps the 26 list endpoints legal: no id,
// nothing to verify, nothing to deny.
func TestAuthorizeAllowsCollectionScope(t *testing.T) {
	s := &Server{Authz: checkerFor("u1", authz.RoleAdmin)}
	if err := s.authorize(reqAs(http.MethodGet, ``, "u1"), authz.ActionWorkflowRead, authz.Object{Type: "workflow"}); err != nil {
		t.Fatalf("collection scope: authorize = %v, want nil", err)
	}
}

// TestAuthorizeAllowsRepoID guards the exception. repo is the one type
// ownerResolver resolves from the id, through the claimed installations, so its id
// is checked for real and must not be caught by a rule written for the types whose
// id is never read.
func TestAuthorizeAllowsRepoID(t *testing.T) {
	s := &Server{Authz: checkerFor("u1", authz.RoleAdmin)}
	if err := s.authorize(reqAs(http.MethodPost, ``, "u1"), authz.ActionRepoRead, authz.Object{Type: "repo", ID: "acme/widgets"}); err != nil {
		t.Fatalf("repo id: authorize = %v, want nil (repo ownership is resolved from the id)", err)
	}
}
