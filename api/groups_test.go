// End-to-end group behaviour through the handlers: create a group, put someone in
// it, grant the group editor on a workflow, and watch the member get in while a
// non-member stays out. The last test is the migration guard, so a grant that
// named one user before groups existed still behaves exactly as it did.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// groupsServer wires an authed teams-on server with RBAC live.
// acme has alice (admin), bob and dave (editors); other has carol.
func groupsServer(t *testing.T) (*Server, *store.Memory, *auth.MemoryStore) {
	t.Helper()
	as := auth.NewMemoryStore()
	ctx := context.Background()
	for _, id := range []string{"acme", "other"} {
		if err := as.CreateTeam(ctx, auth.Team{ID: id}); err != nil {
			t.Fatalf("CreateTeam %s: %v", id, err)
		}
	}
	mk := func(team, user string, role authz.Role) {
		if err := as.CreateUser(ctx, auth.User{ID: user, Email: user + "@test"}); err != nil {
			t.Fatalf("CreateUser %s: %v", user, err)
		}
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: team, UserID: user, Role: role}); err != nil {
			t.Fatalf("AddMember %s: %v", user, err)
		}
	}
	mk("acme", "alice", auth.RoleAdmin)
	mk("acme", "bob", auth.RoleEditor)
	mk("acme", "dave", auth.RoleViewer)
	mk("other", "carol", auth.RoleEditor)

	mem := store.NewMemory()
	s := &Server{
		Store:        mem,
		Templates:    mem,
		Audit:        mem,
		Auth:         &Auth{Store: as},
		TeamsEnabled: true,
		Authz:        BuildEmbeddedChecker(as, true, nil),
	}
	return s, mem, as
}

// groupReq builds a request against a team's group routes.
func groupReq(method, body, uid, teamID, groupID, userID string) *http.Request {
	r := reqAsTeam(method, body, uid, teamID)
	r.SetPathValue("id", teamID)
	if groupID != "" {
		r.SetPathValue("groupId", groupID)
	}
	if userID != "" {
		r.SetPathValue("userId", userID)
	}
	return r
}

// createGroupAs makes a group and returns its id.
func createGroupAs(t *testing.T, s *Server, uid, teamID, name string) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.createGroup(w, groupReq(http.MethodPost, `{"name":"`+name+`"}`, uid, teamID, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGroup: status %d: %s", w.Code, w.Body.String())
	}
	var g groupView
	if err := json.Unmarshal(w.Body.Bytes(), &g); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	if g.Source != auth.GroupSourceManual {
		t.Fatalf("group source = %q, want manual (no IdP is required to make one)", g.Source)
	}
	return g.ID
}

// createMappedGroupAs makes a group mapped onto a Google group and returns its id.
func createMappedGroupAs(t *testing.T, s *Server, uid, teamID, name, idpGroupID, role string) string {
	t.Helper()
	body := `{"name":"` + name + `","idpGroupId":"` + idpGroupID + `","ssoRole":"` + role + `"}`
	w := httptest.NewRecorder()
	s.createGroup(w, groupReq(http.MethodPost, body, uid, teamID, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGroup mapped: status %d: %s", w.Code, w.Body.String())
	}
	var g groupView
	if err := json.Unmarshal(w.Body.Bytes(), &g); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	return g.ID
}

func TestGroupCreateAuditsTheGroupName(t *testing.T) {
	for label, create := range map[string]func(*testing.T, *Server){
		"manual": func(t *testing.T, s *Server) { createGroupAs(t, s, "alice", "acme", "Data") },
		"mapped": func(t *testing.T, s *Server) {
			createMappedGroupAs(t, s, "alice", "acme", "Data", "data@acme.test", "editor")
		},
	} {
		t.Run(label, func(t *testing.T) {
			s, aud, _ := groupsServer(t)
			create(t, s)
			d := detailsOf(t, onlyEvent(t, aud, "acme"))
			if d["name"] != "Data" {
				t.Errorf("details name = %v, want Data", d["name"])
			}
			if label == "mapped" && (d["idpGroupId"] != "data@acme.test" || d["ssoRole"] != "editor") {
				t.Errorf("details mapping = %v / %v, want data@acme.test / editor", d["idpGroupId"], d["ssoRole"])
			}
		})
	}
}

// A mapped group is the only thing SyncMembership reconciles against, and this
// route is the only writer of one.
func TestCreateGroupMapsAGoogleGroup(t *testing.T) {
	s, _, as := groupsServer(t)

	w := httptest.NewRecorder()
	s.createGroup(w, groupReq(http.MethodPost,
		`{"name":"Platform","idpGroupId":"Platform@acme.co.uk","ssoRole":"editor"}`, "alice", "acme", "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGroup mapped: status %d: %s", w.Code, w.Body.String())
	}
	var v groupView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	if v.Source != auth.GroupSourceIDP || v.IDPGroupID != "platform@acme.co.uk" || v.SSORole != auth.RoleEditor.String() {
		t.Fatalf("group = %+v, want an idp group mapped onto platform@acme.co.uk as editor", v)
	}

	// The row is what the sync reads, so assert on it rather than on the response.
	g, err := as.GetGroup(context.Background(), v.ID)
	if err != nil {
		t.Fatalf("read the group back: %v", err)
	}
	if g.Source != auth.GroupSourceIDP || g.IDPGroupID != "platform@acme.co.uk" || g.SSORole != auth.RoleEditor {
		t.Fatalf("stored group = %+v, want the mapping on the row", g)
	}
}

// Half a mapping, or a role the sync cannot rank, is refused. Either one stores a
// group the sync reads and cannot fill, which empties its members out of the team.
func TestCreateGroupRefusesHalfAMapping(t *testing.T) {
	s, _, _ := groupsServer(t)
	for _, body := range []string{
		`{"name":"a","idpGroupId":"platform@acme.co.uk"}`,
		`{"name":"b","ssoRole":"editor"}`,
		`{"name":"c","idpGroupId":"platform@acme.co.uk","ssoRole":"owner"}`,
		`{"name":"d","idpGroupId":"platform@acme.co.uk","ssoRole":"superuser"}`,
	} {
		w := httptest.NewRecorder()
		s.createGroup(w, groupReq(http.MethodPost, body, "alice", "acme", "", ""))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("createGroup %s: status %d, want 400: %s", body, w.Code, w.Body.String())
		}
	}
}

// The directory owns a mapped group's membership. The row is still the team's,
// which is the only way a mapping typed wrongly is ever taken back.
func TestMappedGroupMembershipIsTheDirectorysAndTheRowIsNot(t *testing.T) {
	s, _, _ := groupsServer(t)
	gid := createMappedGroupAs(t, s, "alice", "acme", "Platform", "platform@acme.co.uk", auth.RoleEditor.String())

	w := httptest.NewRecorder()
	s.addGroupMember(w, groupReq(http.MethodPost, `{"userId":"bob"}`, "alice", "acme", gid, ""))
	if w.Code != http.StatusConflict {
		t.Fatalf("addGroupMember on a mapped group: status %d, want 409: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	s.updateGroup(w, groupReq(http.MethodPatch, `{"name":"Platform team"}`, "alice", "acme", gid, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("renaming a mapped group: status %d: %s", w.Code, w.Body.String())
	}
	var v groupView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	if v.Name != "Platform team" || v.IDPGroupID != "platform@acme.co.uk" || v.SSORole != auth.RoleEditor.String() {
		t.Fatalf("renamed group = %+v, want the mapping still on it", v)
	}

	w = httptest.NewRecorder()
	s.deleteGroup(w, groupReq(http.MethodDelete, "", "alice", "acme", gid, ""))
	if w.Code != http.StatusNoContent {
		t.Fatalf("deleting a mapped group: status %d: %s", w.Code, w.Body.String())
	}
}

// The manual path: an admin creates a group and adds a teammate, no IdP anywhere.
func TestGroupCRUDWithoutSSO(t *testing.T) {
	s, _, _ := groupsServer(t)

	id := createGroupAs(t, s, "alice", "acme", "data")

	w := httptest.NewRecorder()
	s.addGroupMember(w, groupReq(http.MethodPost, `{"userId":"bob"}`, "alice", "acme", id, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("addGroupMember: status %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	s.listGroupMembers(w, groupReq(http.MethodGet, "", "dave", "acme", id, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("listGroupMembers as a plain viewer: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var members []memberView
	if err := json.Unmarshal(w.Body.Bytes(), &members); err != nil {
		t.Fatalf("decode members: %v", err)
	}
	if len(members) != 1 || members[0].UserID != "bob" || members[0].Email != "bob@test" {
		t.Fatalf("members = %+v, want bob with an email", members)
	}

	w = httptest.NewRecorder()
	s.updateGroup(w, groupReq(http.MethodPatch, `{"name":"data platform"}`, "alice", "acme", id, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("updateGroup: status %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	s.listGroups(w, groupReq(http.MethodGet, "", "dave", "acme", "", ""))
	var groups []groupView
	if err := json.Unmarshal(w.Body.Bytes(), &groups); err != nil {
		t.Fatalf("decode groups: %v", err)
	}
	if len(groups) != 1 || groups[0].Name != "data platform" {
		t.Fatalf("listGroups as a viewer = %+v, want the renamed group", groups)
	}

	w = httptest.NewRecorder()
	s.deleteGroup(w, groupReq(http.MethodDelete, "", "alice", "acme", id, ""))
	if w.Code != http.StatusNoContent {
		t.Fatalf("deleteGroup: status %d: %s", w.Code, w.Body.String())
	}
}

// An editor is not a team manager, so the refusal is a 403 and it lands in the trail.
func TestGroupCreateRefusalIsAudited(t *testing.T) {
	s, mem, _ := groupsServer(t)

	w := httptest.NewRecorder()
	s.createGroup(w, groupReq(http.MethodPost, `{"name":"sneaky"}`, "bob", "acme", "", ""))
	if w.Code != http.StatusForbidden {
		t.Fatalf("createGroup as editor: status %d, want 403: %s", w.Code, w.Body.String())
	}
	e := onlyEvent(t, mem, "acme")
	if e.Action != auditActionGroupCreate || e.Outcome != store.AuditOutcomeDenied {
		t.Fatalf("event = %q/%q, want group.create denied", e.Action, e.Outcome)
	}
	if d := detailsOf(t, e); d["reason"] != "not_a_team_manager" {
		t.Errorf("details = %v, want a refusal reason", d)
	}
}

// A group grant reaches its members and nobody else.
func TestGroupGrantOnWorkflowReachesMembers(t *testing.T) {
	s, mem, as := groupsServer(t)
	ctx := context.Background()
	wfID, err := mem.Create([]byte(`{"name":"w"}`), "w", "", "acme")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	gid := createGroupAs(t, s, "alice", "acme", "data")
	w := httptest.NewRecorder()
	s.addGroupMember(w, groupReq(http.MethodPost, `{"userId":"bob"}`, "alice", "acme", gid, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("addGroupMember: status %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"groupId":"`+gid+`","relation":"runner"}`, "alice", "acme", "workflow", wfID, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGrant to group: status %d: %s", w.Code, w.Body.String())
	}

	got := listGrantsAs(t, s, "alice", "acme", "workflow", wfID)
	if len(got) != 1 || got[0].GroupID != gid || got[0].UserID != "" || got[0].Relation != "runner" {
		t.Fatalf("grants = %+v, want one group runner grant", got)
	}

	// bob is a team editor already, so prove the grant on a user who is not.
	if err := as.UpdateMemberRole(ctx, "acme", "bob", auth.RoleViewer); err != nil {
		t.Fatalf("UpdateMemberRole: %v", err)
	}
	obj := ownedWorkflowObj(t, mem, wfID, "acme")
	r := reqAsTeam(http.MethodGet, "", "bob", "acme")
	if err := s.authorize(r, authz.ActionWorkflowRun, obj); err != nil {
		t.Fatalf("bob (viewer, in the runner group) cannot run: %v", err)
	}
	// dave is a viewer outside the group, so run stays refused.
	r = reqAsTeam(http.MethodGet, "", "dave", "acme")
	if err := s.authorize(r, authz.ActionWorkflowRun, obj); err == nil {
		t.Fatal("dave is outside the group but can run the workflow")
	}

	// Revoking the group takes the access back.
	w = httptest.NewRecorder()
	rr := grantReq(http.MethodDelete, "", "alice", "acme", "workflow", wfID, "", "runner")
	rr.SetPathValue("groupId", gid)
	s.revokeGroupGrant(w, rr)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revokeGroupGrant: status %d: %s", w.Code, w.Body.String())
	}
	r = reqAsTeam(http.MethodGet, "", "bob", "acme")
	if err := s.authorize(r, authz.ActionWorkflowRun, obj); err == nil {
		t.Fatal("bob can still run after the group grant was revoked")
	}
}

// A group from another team is refused and the refusal is recorded, so a group id cannot be probed.
func TestGroupGrantFromAnotherTeamRefused(t *testing.T) {
	s, mem, _ := groupsServer(t)
	wfID, err := mem.Create([]byte(`{"name":"w"}`), "w", "", "acme")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	// carol's team has no groups at all, so any id here is foreign.
	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"groupId":"g-elsewhere","relation":"editor"}`, "alice", "acme", "workflow", wfID, "", ""))
	if w.Code != http.StatusNotFound {
		t.Fatalf("createGrant with a foreign group: status %d, want 404: %s", w.Code, w.Body.String())
	}
	e := onlyEvent(t, mem, "acme")
	if e.Outcome != store.AuditOutcomeDenied || e.Action != auditActionGrantCreate {
		t.Fatalf("event = %q/%q, want grant.create denied", e.Action, e.Outcome)
	}
	if d := detailsOf(t, e); d["granteeGroupId"] != "g-elsewhere" {
		t.Errorf("details = %v, want the group named", d)
	}
}

// Naming both a user and a group, or neither, is a 400 rather than a half-written tuple.
func TestGrantSubjectMustBeExactlyOne(t *testing.T) {
	s, mem, _ := groupsServer(t)
	wfID := acmeWorkflow(t, mem)
	for _, body := range []string{
		`{"userId":"bob","groupId":"g1","relation":"editor"}`,
		`{"relation":"editor"}`,
	} {
		w := httptest.NewRecorder()
		s.createGrant(w, grantReq(http.MethodPost, body, "alice", "acme", "workflow", wfID, "", ""))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("createGrant %s: status %d, want 400", body, w.Code)
		}
	}
}

// The migration guard: a user grant still round-trips and still serialises without a groupId.
func TestUserGrantWireShapeUnchanged(t *testing.T) {
	s, mem, _ := groupsServer(t)
	wfID, err := mem.Create([]byte(`{"name":"w"}`), "w", "", "acme")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"editor"}`, "alice", "acme", "workflow", wfID, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGrant: status %d: %s", w.Code, w.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode grant: %v", err)
	}
	if _, present := raw["groupId"]; present {
		t.Errorf("user grant serialised %v, want no groupId key", raw)
	}
	if raw["userId"] != "bob" || raw["relation"] != "editor" {
		t.Errorf("user grant = %v, want the pre-groups shape", raw)
	}

	got := listGrantsAs(t, s, "alice", "acme", "workflow", wfID)
	if len(got) != 1 || got[0].UserID != "bob" || got[0].GroupID != "" {
		t.Fatalf("grants = %+v, want one plain user grant", got)
	}

	// The old revoke route still works, path value and all.
	w = httptest.NewRecorder()
	s.revokeGrant(w, grantReq(http.MethodDelete, "", "alice", "acme", "workflow", wfID, "bob", "editor"))
	if w.Code != http.StatusNoContent {
		t.Fatalf("revokeGrant: status %d: %s", w.Code, w.Body.String())
	}
	if got := listGrantsAs(t, s, "alice", "acme", "workflow", wfID); len(got) != 0 {
		t.Fatalf("grants after revoke = %+v, want empty", got)
	}
}

// groupMembersAs lists a group as uid and returns the entries.
func groupMembersAs(t *testing.T, s *Server, uid, teamID, groupID string) []memberView {
	t.Helper()
	w := httptest.NewRecorder()
	s.listGroupMembers(w, groupReq(http.MethodGet, "", uid, teamID, groupID, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("listGroupMembers as %s: status %d: %s", uid, w.Code, w.Body.String())
	}
	var out []memberView
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode members: %v", err)
	}
	return out
}

// An owner can put somebody in a group before they have signed up. The place waits
// on the invite, shows as pending, and becomes a membership when the invite is
// accepted.
func TestAPendingInviteWaitsInAGroupAndJoinsItOnAccept(t *testing.T) {
	s, mem, as := groupsServer(t)
	ctx := context.Background()
	squad := createGroupAs(t, s, "alice", "acme", "squad")
	alice, _ := as.UserByID(ctx, "alice")

	res := sendInviteAs(t, s, alice, "acme", "newbie@test")
	inviteID := res["id"]
	w := httptest.NewRecorder()
	s.addGroupMember(w, groupReq(http.MethodPost, `{"inviteId":"`+inviteID+`"}`, "alice", "acme", squad, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("add a pending invite to the group: status %d: %s", w.Code, w.Body.String())
	}
	got := groupMembersAs(t, s, "alice", "acme", squad)
	if len(got) != 1 || !got[0].Pending || got[0].InviteID != inviteID || got[0].Email != "newbie@test" || got[0].UserID != "" {
		t.Fatalf("the group reads %+v, want one pending entry for newbie@test", got)
	}
	// The pending list is the managers' alone, so a viewer's read of the group leaves it out.
	if got := groupMembersAs(t, s, "dave", "acme", squad); len(got) != 0 {
		t.Fatalf("a viewer reads %+v, and the pending invite list is an owner's or admin's to see", got)
	}

	if err := as.CreateUser(ctx, auth.User{ID: "newbie", Email: "newbie@test"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	newbie, _ := as.UserByID(ctx, "newbie")
	aw := httptest.NewRecorder()
	s.acceptInvite(aw, reqAsUser(http.MethodPost, `{"token":"`+tokenFromLink(t, res["link"])+`"}`, newbie))
	if aw.Code != http.StatusOK {
		t.Fatalf("acceptInvite: status %d: %s", aw.Code, aw.Body.String())
	}
	got = groupMembersAs(t, s, "alice", "acme", squad)
	if len(got) != 1 || got[0].Pending || got[0].UserID != "newbie" {
		t.Fatalf("after the accept the group reads %+v, want newbie as a member and nothing pending", got)
	}
	if ids, _ := as.GroupIDsForUser(ctx, "acme", "newbie"); len(ids) != 1 || ids[0] != squad {
		t.Fatalf("newbie's groups on acme = %v, want [%s]; a grant on the group would not reach them", ids, squad)
	}
	ev, _ := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionGroupMemberAdd})
	if len(ev) != 1 || detailsOf(t, ev[0])["inviteId"] != inviteID {
		t.Fatalf("group.member.add events = %+v, want one naming the invite", ev)
	}
}

// Revoking the invite takes its place in the group with it.
func TestRevokingAnInviteDropsItsGroupPlace(t *testing.T) {
	s, _, as := groupsServer(t)
	squad := createGroupAs(t, s, "alice", "acme", "squad")
	alice, _ := as.UserByID(context.Background(), "alice")
	inviteID := sendInviteAs(t, s, alice, "acme", "newbie@test")["id"]
	w := httptest.NewRecorder()
	s.addGroupMember(w, groupReq(http.MethodPost, `{"inviteId":"`+inviteID+`"}`, "alice", "acme", squad, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("add: status %d: %s", w.Code, w.Body.String())
	}

	rr := reqAsUser(http.MethodDelete, "", alice)
	rr.SetPathValue("id", "acme")
	rr.SetPathValue("inviteId", inviteID)
	rw := httptest.NewRecorder()
	s.revokeInvite(rw, rr)
	if rw.Code != http.StatusNoContent {
		t.Fatalf("revokeInvite: status %d: %s", rw.Code, rw.Body.String())
	}
	if got := groupMembersAs(t, s, "alice", "acme", squad); len(got) != 0 {
		t.Fatalf("the group still reads %+v after the invite was revoked", got)
	}
}

// The refusals: somebody else's invite, both subjects at once, a group the
// directory owns, and a caller who does not manage the team.
func TestAGroupRefusesAnInviteItCannotHold(t *testing.T) {
	s, mem, as := groupsServer(t)
	ctx := context.Background()
	squad := createGroupAs(t, s, "alice", "acme", "squad")
	mapped := createMappedGroupAs(t, s, "alice", "acme", "dir", "dir@acme.io", "editor")
	theirs, err := as.CreateInvite(ctx, auth.TeamInvite{TeamID: "other", Email: "x@test", Role: auth.RoleViewer,
		TokenHash: "h-theirs", ExpiresAt: time.Now().Add(auth.DefaultInviteTTL)})
	if err != nil {
		t.Fatal(err)
	}
	alice, _ := as.UserByID(ctx, "alice")
	ours := sendInviteAs(t, s, alice, "acme", "y@test")["id"]

	for _, tc := range []struct {
		name, uid, group, body string
		want                   int
	}{
		{"another team's invite", "alice", squad, `{"inviteId":"` + theirs + `"}`, http.StatusNotFound},
		{"both a user and an invite", "alice", squad, `{"inviteId":"` + ours + `","userId":"bob"}`, http.StatusBadRequest},
		{"a group the directory fills", "alice", mapped, `{"inviteId":"` + ours + `"}`, http.StatusConflict},
		{"an editor", "bob", squad, `{"inviteId":"` + ours + `"}`, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.addGroupMember(w, groupReq(http.MethodPost, tc.body, tc.uid, "acme", tc.group, ""))
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
	if got := groupMembersAs(t, s, "alice", "acme", squad); len(got) != 0 {
		t.Fatalf("after four refusals the group reads %+v", got)
	}
	ev, _ := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionGroupMemberAdd})
	denied := 0
	for _, e := range ev {
		if e.Outcome == store.AuditOutcomeDenied {
			denied++
		}
	}
	if denied != 3 {
		t.Fatalf("%d denied group.member.add events, want 3 (the 400 refuses a malformed body, not a person)", denied)
	}
}
