// What the routes whose status writeSentinelErr decides actually answer, driven
// through the mux rather than through a handler call. The handler tests beside
// them all pass an id that exists, so none of them says anything about the miss,
// and the miss is the whole of it: the handler hands a sentinel to a writer, and
// what that writer knows is what the caller reads.
package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"

	"github.com/dagweave/dagweave/authz"
)

// memberRoles reads a team's membership back as user id to role, which is the
// half a status code cannot show: a refusal that removed the row anyway, or a
// success that changed nothing.
func memberRoles(t *testing.T, s *Server, teamID string) map[string]authz.Role {
	t.Helper()
	ts, _ := s.teamStore()
	got, err := ts.ListMembers(context.Background(), teamID)
	if err != nil {
		t.Fatalf("ListMembers(%q): %v", teamID, err)
	}
	out := map[string]authz.Role{}
	for _, m := range got {
		out[m.UserID] = m.Role
	}
	return out
}

// auditCount is how many rows one verb left against acme.
func auditCount(t *testing.T, mem *store.Memory, action string) int {
	t.Helper()
	rows, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: action})
	if err != nil {
		t.Fatalf("ListAudit(%s): %v", action, err)
	}
	return len(rows)
}

// TestTeamMemberRoutesThroughTheMountedRoute: a member id is a user id, so the
// three ways of not being a member have to stay indistinguishable from each other
// as well as answering the right code. The table drives already removed, never a
// member and a member of another team, and asserts the bodies match as well as the
// statuses, because a status that separates them is an oracle on who has an
// account here.
func TestTeamMemberRoutesThroughTheMountedRoute(t *testing.T) {
	s, mem, as := mountedTeamServer(t)
	alice := sessionFor(t, s, as, "alice")
	bob := sessionFor(t, s, as, "bob")

	remove := func(session, userID string) *httptest.ResponseRecorder {
		return throughTheMount(s, httptest.NewRequest(http.MethodDelete, "/api/teams/acme/members/"+userID, nil), session)
	}
	setRole := func(session, userID, role string) *httptest.ResponseRecorder {
		body := strings.NewReader(`{"role":"` + role + `"}`)
		return throughTheMount(s, httptest.NewRequest(http.MethodPatch, "/api/teams/acme/members/"+userID, body), session)
	}

	// The gate first: a removal an editor can drive is a removal anybody on the team can drive.
	if w := remove(bob, "dave"); w.Code != http.StatusForbidden {
		t.Errorf("an editor removing a member: %d, want 403: %s", w.Code, w.Body.String())
	}
	if w := setRole(bob, "dave", auth.RoleAdmin.String()); w.Code != http.StatusForbidden {
		t.Errorf("an editor promoting a member: %d, want 403: %s", w.Code, w.Body.String())
	}
	if role := memberRoles(t, s, "acme")["dave"]; role != auth.RoleViewer {
		t.Fatalf("dave is %q after two refusals, want viewer; a refusal that writes anyway is invisible to the status alone", role)
	}

	if w := remove(alice, "dave"); w.Code != http.StatusNoContent {
		t.Fatalf("an admin removing a member: %d, want 204: %s", w.Code, w.Body.String())
	}
	if _, still := memberRoles(t, s, "acme")["dave"]; still {
		t.Fatal("dave is still on acme after a removal that answered 204")
	}

	// Every id that is not a member of acme, and the reasons they are not.
	misses := []struct{ id, why string }{
		{"dave", "already removed, which is the second click on a row a colleague took a moment ago"},
		{"nobody", "never a member and never a user"},
		{"carol", "a real user, a member of another team, and none of acme's business"},
	}
	for _, m := range misses {
		t.Run("delete/"+m.id, func(t *testing.T) {
			w := remove(alice, m.id)
			if w.Code != http.StatusNotFound {
				t.Fatalf("DELETE a member that is %s: %d, want 404: %s", m.why, w.Code, w.Body.String())
			}
		})
		t.Run("patch/"+m.id, func(t *testing.T) {
			w := setRole(alice, m.id, auth.RoleAdmin.String())
			if w.Code != http.StatusNotFound {
				t.Fatalf("PATCH a member that is %s: %d, want 404: %s", m.why, w.Code, w.Body.String())
			}
		})
	}

	// Same code is not enough: a body that names which kind of miss it was probes just as well.
	want := remove(alice, "nobody").Body.String()
	for _, m := range misses {
		if got := remove(alice, m.id).Body.String(); got != want {
			t.Errorf("DELETE %s answered %s, want the same body an unknown id gets (%s); %s", m.id, got, want, m.why)
		}
		if got := setRole(alice, m.id, auth.RoleAdmin.String()).Body.String(); got != want {
			t.Errorf("PATCH %s answered %s, want the same body an unknown id gets (%s); %s", m.id, got, want, m.why)
		}
	}
	if carol := memberRoles(t, s, "other")["carol"]; carol != auth.RoleEditor {
		t.Errorf("carol is %q on other after acme aimed six requests at her, want editor", carol)
	}

	if w := setRole(alice, "bob", auth.RoleViewer.String()); w.Code != http.StatusOK {
		t.Fatalf("an admin demoting an editor: %d, want 200: %s", w.Code, w.Body.String())
	}
	if role := memberRoles(t, s, "acme")["bob"]; role != auth.RoleViewer {
		t.Errorf("bob is %q after a demotion that answered 200, want viewer", role)
	}

	// The trail is append-only, so a row for a removal that never happened cannot be taken back.
	if n := auditCount(t, mem, auditActionTeamMemberRemove); n != 1 {
		t.Errorf("the trail holds %d removals, want the 1 that removed dave", n)
	}
	if n := auditCount(t, mem, auditActionTeamMemberRole); n != 1 {
		t.Errorf("the trail holds %d role changes, want the 1 that demoted bob", n)
	}
	rows, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionTeamMemberRole})
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListAudit: %v (%d rows)", err, len(rows))
	}
	if d := detailsOf(t, rows[0]); d["from"] != "editor" || d["to"] != "viewer" {
		t.Errorf("role change details = %v, want from editor to viewer", d)
	}
}

// TestGroupNameConflictThroughTheMountedRoute covers the one case the merged
// writer answers with something other than a 404. A name clash falling through to
// the default branch would tell an admin retyping a name that the server had broken.
func TestGroupNameConflictThroughTheMountedRoute(t *testing.T) {
	s, _, as := mountedTeamServer(t)
	alice := sessionFor(t, s, as, "alice")

	create := func() *httptest.ResponseRecorder {
		body := strings.NewReader(`{"name":"oncall"}`)
		return throughTheMount(s, httptest.NewRequest(http.MethodPost, "/api/teams/acme/groups", body), alice)
	}
	if w := create(); w.Code != http.StatusOK {
		t.Fatalf("creating the first group named oncall: %d, want 200: %s", w.Code, w.Body.String())
	}
	if w := create(); w.Code != http.StatusConflict {
		t.Fatalf("creating a second group named oncall: %d, want 409: %s", w.Code, w.Body.String())
	}
}
