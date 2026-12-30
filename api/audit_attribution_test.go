package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// carriesAuthzAction reports whether the refusal marker is anywhere in an event's details. It is not always at the top: impersonatedDetails and forwardedDetails each nest the original blob under a "details" key and they stack, so the marker can sit two levels down.
func carriesAuthzAction(d map[string]any) bool {
	for {
		if d["authzAction"] != nil {
			return true
		}
		inner, ok := d["details"].(map[string]any)
		if !ok {
			return false
		}
		d = inner
	}
}

// refusalRow reads the one refusal a scenario produced. It looks under the team the row belongs to and then under the global sentinel, because a refusal that lost its owner lands where no team filter reaches it (the empty string is a real owner).
func refusalRow(t *testing.T, aud store.AuditStore, wantOwner string) store.AuditEvent {
	t.Helper()
	ev, err := aud.ListAudit(store.AuditFilter{OwnerID: wantOwner})
	if err != nil {
		t.Fatalf("ListAudit %q: %v", wantOwner, err)
	}
	if len(ev) == 1 {
		return ev[0]
	}
	if stray, err := aud.ListAudit(store.AuditFilter{OwnerID: store.GlobalOwner}); err == nil && len(stray) > 0 {
		t.Fatalf("the refusal is filed under no team rather than %q, so no tenant filter will ever return it: %s on %s/%s",
			wantOwner, stray[0].Action, stray[0].ObjectType, stray[0].ObjectID)
	}
	t.Fatalf("events for owner %q = %d, want the one refusal", wantOwner, len(ev))
	return store.AuditEvent{}
}

// assertRefusalNamesWhoItWasAbout is the rule. It is not "an audit row always names somebody": a cluster enrolling, a cron tick, a login that matched no account, a group sync removing a member and revoking their machines or the server removing a template share as it starts legitimately names nobody. A refusal decided at the authorize choke point is about a caller the request had already identified, so the row has to name them and say whose trail it belongs in.
//
// The marker is the raw capability the refusal carries in its details, written by auditRefusal and nothing else on this path. It is read off the row, not matched against action names, because a refusal's verb is derived from the capability (see auditActionForRefusal) and no list of constants could contain it.
func assertRefusalNamesWhoItWasAbout(t *testing.T, where string, e store.AuditEvent) {
	t.Helper()
	if !carriesAuthzAction(detailsOf(t, e)) {
		t.Fatalf("%s: details %s carry no authzAction, so this is not a refusal and the guard is checking the wrong row", where, e.Details)
	}
	if e.OwnerID == "" {
		t.Errorf("%s: %s was refused and the row names no team, so it is filed where no tenant filter reaches it and nobody will ever read it", where, e.Action)
	}
	if e.ActorUserID == "" && e.ActorEmail == "" && e.ActorTokenID == "" {
		t.Errorf("%s: %s was refused and the row names nobody, on the surface we sell as the record of who did what", where, e.Action)
	}
}

// TestAnAuthorizationRefusalNamesWhoItWasAbout drives every refusal the authorize choke point can decide and holds each row to the rule above. It is a regression guard: RBAC is off in production, so a trail with no unattributed refusals proves nothing about the code.
func TestAnAuthorizationRefusalNamesWhoItWasAbout(t *testing.T) {
	t.Run("rbac denies a viewer", func(t *testing.T) {
		st := store.NewMemory()
		id, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
		s := &Server{Store: st, Audit: st, Authz: checkerFor("u1", authz.RoleViewer)}

		w := httptest.NewRecorder()
		r := reqAs(http.MethodPut, `{"name":"w2"}`, "u1")
		r.SetPathValue("id", id)
		s.updateWorkflow(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("viewer update: status %d, want 403", w.Code)
		}
		assertRefusalNamesWhoItWasAbout(t, "rbac_denied", refusalRow(t, st, "u1"))
	})

	t.Run("an impersonating admin tries to write", func(t *testing.T) {
		st := store.NewMemory()
		s := &Server{Store: st, Audit: st}

		r := httptest.NewRequest(http.MethodPut, "/", nil)
		ctx := contextWithUser(r.Context(), auth.User{ID: "target", Email: "target@test"})
		ctx = contextWithImpersonation(ctx, impersonation{realAdminID: "admin", realAdminEmail: "admin@test"})
		r = r.WithContext(ctx)

		if err := s.authorize(r, authz.ActionWorkflowWrite, authz.Object{Type: "workflow", ID: "wf1"}); err == nil {
			t.Fatal("authorize allowed a write under impersonation, so nothing was refused and there is no row to check")
		}
		assertRefusalNamesWhoItWasAbout(t, "impersonation_read_only", refusalRow(t, st, "target"))
	})
}

// TestAFailedLoginIsAllowedToNameNobody is the exception. A login that matched no account has no owner to file under and no user to name, and inventing either would be worse than the silence. Authentication establishes who somebody is, so it cannot be about somebody already identified.
//
// It stays out of the guard by carrying no authzAction, not by a special case on its verb, which would let the exception widen to any row that finds naming an actor inconvenient.
func TestAFailedLoginIsAllowedToNameNobody(t *testing.T) {
	s, _, aud := auditAuthServer()

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "nobody@test", "whatever"))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("login with an unknown address: status %d, want 401", w.Code)
	}

	e := onlyEvent(t, aud, store.GlobalOwner)
	if e.Action != auditActionLogin || e.Outcome != store.AuditOutcomeFailure {
		t.Fatalf("event = %s/%s, want auth.login/failure", e.Action, e.Outcome)
	}
	if e.OwnerID != store.GlobalOwner || e.ActorUserID != "" {
		t.Errorf("event = owner %q actor %q, want neither: there was no account to own it and no user to name", e.OwnerID, e.ActorUserID)
	}
	if len(e.Details) > 0 && carriesAuthzAction(detailsOf(t, e)) {
		t.Errorf("a failed login carries an authzAction in %s, which puts it inside a guard it cannot satisfy", e.Details)
	}
	// Not naming a user is not the same as recording nothing: the attempted address stays.
	if e.ActorEmail != "nobody@test" {
		t.Errorf("actor email = %q, want the address that was tried; it is the whole value of the row", e.ActorEmail)
	}
}
