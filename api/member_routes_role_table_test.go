// Who gets through the routes behind requireTeamManager. These drive the mounted
// routes with a session per role, so a row moving in roleCaps fails here. A second
// hand-written owner-or-admin check beside the model would agree with it until one
// of them moved, and nothing would fail.
package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"

	"github.com/dagweave/dagweave/authz"
)

// managedRoles is every coarse role, in the order roleCaps widens them.
var managedRoles = []authz.Role{auth.RoleViewer, auth.RoleEditor, auth.RoleAdmin, auth.RoleOwner}

// memberRouteTeam is one team holding a member per role, each with a session, plus
// a user outside it for addMember to land on.
type memberRouteTeam struct {
	s        *Server
	tid      string
	sessions map[authz.Role]string
}

func newMemberRouteTeam(t *testing.T) memberRouteTeam {
	t.Helper()
	s, as := teamServer()
	s.TeamsEnabled = true
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")
	mkTeamUser(t, as, "newcomer@test")
	sessions := map[authz.Role]string{auth.RoleOwner: teamSession(t, s, as, owner, tid)}
	for _, role := range []authz.Role{auth.RoleAdmin, auth.RoleEditor, auth.RoleViewer} {
		u := mkTeamUser(t, as, role.String()+"@test")
		if err := as.AddMember(t.Context(), auth.TeamMember{TeamID: tid, UserID: u.ID, Role: role}); err != nil {
			t.Fatalf("add %s: %v", role, err)
		}
		sessions[role] = teamSession(t, s, as, u, tid)
	}
	return memberRouteTeam{s: s, tid: tid, sessions: sessions}
}

// TestTheTeamManagerRoutesHoldWhoeverMemberManageHolds drives one route from each
// family behind the gate. The population is written out here, not read back off
// RoleAllows: the gate reads that, so a check against it would only watch the table
// agree with itself. Spelled out, a table edit reaches these rows.
func TestTheTeamManagerRoutesHoldWhoeverMemberManageHolds(t *testing.T) {
	routes := []struct {
		name   string
		method string
		suffix string
		body   string
	}{
		{"adding a member", http.MethodPost, "/members", `{"email":"newcomer@test","role":"viewer"}`},
		{"creating a group", http.MethodPost, "/groups", `{"name":"oncall"}`},
		{"listing invites", http.MethodGet, "/invites", ""},
		{"reading the alert settings", http.MethodGet, "/notifications", ""},
	}
	held := map[authz.Role]bool{auth.RoleOwner: true, auth.RoleAdmin: true, auth.RoleEditor: false, auth.RoleViewer: false}
	for _, rt := range routes {
		for _, role := range managedRoles {
			t.Run(rt.name+" as "+role.String(), func(t *testing.T) {
				f := newMemberRouteTeam(t)
				r := httptest.NewRequest(rt.method, "/api/teams/"+f.tid+rt.suffix, strings.NewReader(rt.body))
				w := throughTheMount(f.s, r, f.sessions[role])
				if held[role] && w.Code != http.StatusOK {
					t.Fatalf("%s as %s: %d, want 200: %s", rt.name, role, w.Code, w.Body.String())
				}
				if !held[role] && w.Code != http.StatusForbidden {
					t.Fatalf("%s as %s: %d, want 403: %s", rt.name, role, w.Code, w.Body.String())
				}
			})
		}
	}
}
