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
	"github.com/dagweave/dagweave/store"

	"github.com/dagweave/dagweave/authz"
)

func teamServer() (*Server, *auth.MemoryStore) {
	as := auth.NewMemoryStore()
	s := &Server{Store: store.NewMemory(), Auth: &Auth{Sessions: auth.NewSessions(as, 0), Store: as}}
	return s, as
}

func mkTeamUser(t *testing.T, as *auth.MemoryStore, email string) auth.User {
	t.Helper()
	seedUser(t, as, email, "correct-horse")
	u, err := as.UserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("lookup %s: %v", email, err)
	}
	return u
}

// createTeamAs runs the create handler and returns the new team id.
func createTeamAs(t *testing.T, s *Server, u auth.User, name string) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.createTeam(w, reqAsUser(http.MethodPost, `{"name":"`+name+`"}`, u))
	if w.Code != http.StatusOK {
		t.Fatalf("createTeam status %d, body %s", w.Code, w.Body)
	}
	var res map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res["id"] == "" {
		t.Fatalf("createTeam returned no id: %s", w.Body)
	}
	return res["id"]
}

func TestCreateAndListTeams(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")

	tid := createTeamAs(t, s, owner, "Acme")

	// The owner sees the team with role=owner.
	w := httptest.NewRecorder()
	s.listTeams(w, reqAsUser(http.MethodGet, "", owner))
	var out struct {
		Teams []teamView `json:"teams"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	found := false
	for _, tv := range out.Teams {
		if tv.ID == tid {
			found = true
			if tv.Role != auth.RoleOwner.String() || tv.Name != "Acme" {
				t.Errorf("team view = %+v, want Acme/owner", tv)
			}
		}
	}
	if !found {
		t.Fatalf("created team not listed: %+v", out.Teams)
	}
}

func TestListTeamsSaysWhoseTeamItIs(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	member := mkTeamUser(t, as, "member@test")
	outsider := mkTeamUser(t, as, "outsider@test")
	if _, err := as.BackfillPersonalTeams(context.Background()); err != nil {
		t.Fatalf("backfill: %v", err)
	}
	tid := createTeamAs(t, s, owner, "Acme")
	add := func(u auth.User, role authz.Role) {
		if err := as.AddMember(context.Background(), auth.TeamMember{TeamID: tid, UserID: u.ID, Role: role}); err != nil {
			t.Fatalf("add member: %v", err)
		}
	}
	add(member, auth.RoleEditor)

	list := func(u auth.User) map[string]map[string]any {
		w := httptest.NewRecorder()
		s.listTeams(w, reqAsUser(http.MethodGet, "", u))
		var out struct {
			Teams []map[string]any `json:"teams"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		byID := map[string]map[string]any{}
		for _, tv := range out.Teams {
			byID[tv["id"].(string)] = tv
		}
		return byID
	}

	got := list(member)
	if got[tid]["ownerEmail"] != "owner@test" {
		t.Errorf("member's view of the team = %v, want the owner's address", got[tid])
	}
	if got[member.ID]["yours"] != true || got[member.ID]["ownerEmail"] != nil {
		t.Errorf("own personal team = %v, want yours and no owner address", got[member.ID])
	}
	if list(owner)[tid]["ownerEmail"] != nil {
		t.Errorf("an owner is not told who the owner is: %v", list(owner)[tid])
	}
	if _, ok := list(outsider)[tid]; ok {
		t.Errorf("a team the caller is not in is listed")
	}

	add(outsider, auth.RoleOwner)
	if got := list(member)[tid]; got["ownerEmail"] != nil {
		t.Errorf("with two owners no one address is named: %v", got)
	}
}

func TestAddMemberGatingAndFlow(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	invitee := mkTeamUser(t, as, "invitee@test")
	outsider := mkTeamUser(t, as, "outsider@test")
	tid := createTeamAs(t, s, owner, "Acme")

	addReq := func(actor auth.User, body string) *httptest.ResponseRecorder {
		r := reqAsUser(http.MethodPost, body, actor)
		r.SetPathValue("id", tid)
		w := httptest.NewRecorder()
		s.addMember(w, r)
		return w
	}

	// A non-member cannot manage members -> 404 (team not found, non-probeable).
	if w := addReq(outsider, `{"email":"invitee@test","role":"editor"}`); w.Code != http.StatusNotFound {
		t.Fatalf("outsider addMember: status %d, want 404", w.Code)
	}
	// Unknown email -> 404 (no invite flow yet).
	if w := addReq(owner, `{"email":"ghost@test","role":"editor"}`); w.Code != http.StatusNotFound {
		t.Fatalf("unknown email: status %d, want 404", w.Code)
	}
	// Bad role -> 400.
	if w := addReq(owner, `{"email":"invitee@test","role":"wizard"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad role: status %d, want 400", w.Code)
	}
	// Owner adds the invitee.
	if w := addReq(owner, `{"email":"invitee@test","role":"editor"}`); w.Code != http.StatusOK {
		t.Fatalf("owner addMember: status %d, body %s", w.Code, w.Body)
	}

	// listMembers shows two, with emails resolved.
	lr := reqAsUser(http.MethodGet, "", owner)
	lr.SetPathValue("id", tid)
	lw := httptest.NewRecorder()
	s.listMembers(lw, lr)
	var members []memberView
	_ = json.Unmarshal(lw.Body.Bytes(), &members)
	if len(members) != 2 {
		t.Fatalf("members = %d, want 2: %s", len(members), lw.Body)
	}

	// An editor (invitee) cannot add members (not owner/admin) -> 403.
	if w := addReq(invitee, `{"email":"outsider@test","role":"viewer"}`); w.Code != http.StatusForbidden {
		t.Fatalf("editor addMember: status %d, want 403", w.Code)
	}
}

func TestRemoveLastOwnerBlocked(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")

	r := reqAsUser(http.MethodDelete, "", owner)
	r.SetPathValue("id", tid)
	r.SetPathValue("userId", owner.ID)
	w := httptest.NewRecorder()
	s.removeMember(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("removing last owner: status %d, want 409", w.Code)
	}
}

// addMemberDirect writes a membership straight to the store, skipping the
// addMember handler.
func addMemberDirect(t *testing.T, as *auth.MemoryStore, teamID string, u auth.User, role authz.Role) {
	t.Helper()
	m := auth.TeamMember{TeamID: teamID, UserID: u.ID, Role: role, CreatedAt: time.Now()}
	if err := as.AddMember(context.Background(), m); err != nil {
		t.Fatalf("seed %s as %s: %v", u.Email, role, err)
	}
}

// patchRole runs updateMemberRole with actor as the caller and target as the
// member being changed.
func patchRole(t *testing.T, s *Server, actor auth.User, teamID, targetID, role string) *httptest.ResponseRecorder {
	t.Helper()
	r := reqAsUser(http.MethodPatch, `{"role":"`+role+`"}`, actor)
	r.SetPathValue("id", teamID)
	r.SetPathValue("userId", targetID)
	w := httptest.NewRecorder()
	s.updateMemberRole(w, r)
	return w
}

// roleOf reads a stored role, so a refusal can be checked against the store and
// not just the status code.
func roleOf(t *testing.T, as *auth.MemoryStore, teamID, userID string) authz.Role {
	t.Helper()
	m, err := as.GetMembership(context.Background(), teamID, userID)
	if err != nil {
		t.Fatalf("membership %s/%s: %v", teamID, userID, err)
	}
	return m.Role
}

// ownerCount counts a team's owners, which is what the last-owner tests are
// really asserting on.
func ownerCount(t *testing.T, as *auth.MemoryStore, teamID string) int {
	t.Helper()
	members, err := as.ListMembers(context.Background(), teamID)
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	n := 0
	for _, m := range members {
		if m.Role == auth.RoleOwner {
			n++
		}
	}
	return n
}

// An admin who can hand themselves the owner role makes the role ladder
// meaningless.
func TestAdminCannotSelfPromoteToOwner(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)

	w := patchRole(t, s, admin, tid, admin.ID, auth.RoleOwner.String())
	if w.Code != http.StatusForbidden {
		t.Fatalf("admin self-promote: status %d, want 403", w.Code)
	}
	if got := roleOf(t, as, tid, admin.ID); got != auth.RoleAdmin {
		t.Fatalf("admin role after refused self-promote = %q, want admin", got)
	}
	if got := ownerCount(t, as, tid); got != 1 {
		t.Fatalf("owners = %d, want 1", got)
	}
}

// The self check alone would be trivial to walk around with a second account, so
// the rule is that granting owner takes an owner.
func TestAdminCannotPromoteAnotherMemberToOwner(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	accomplice := mkTeamUser(t, as, "accomplice@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)
	addMemberDirect(t, as, tid, accomplice, auth.RoleEditor)

	w := patchRole(t, s, admin, tid, accomplice.ID, auth.RoleOwner.String())
	if w.Code != http.StatusForbidden {
		t.Fatalf("admin promotes accomplice to owner: status %d, want 403", w.Code)
	}
	if got := roleOf(t, as, tid, accomplice.ID); got != auth.RoleEditor {
		t.Fatalf("accomplice role = %q, want editor", got)
	}
}

// A team with no owner has nobody who can hand ownership on, so the last owner
// cannot be demoted by an admin or by themselves.
func TestCannotDemoteLastOwner(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)

	w := patchRole(t, s, admin, tid, owner.ID, auth.RoleViewer.String())
	if w.Code != http.StatusConflict {
		t.Fatalf("admin demotes sole owner: status %d, want 409", w.Code)
	}
	if got := roleOf(t, as, tid, owner.ID); got != auth.RoleOwner {
		t.Fatalf("owner role after refused demotion = %q, want owner", got)
	}

	// Same rule when the sole owner aims it at themselves.
	w = patchRole(t, s, owner, tid, owner.ID, auth.RoleAdmin.String())
	if w.Code != http.StatusConflict {
		t.Fatalf("sole owner self-demotes: status %d, want 409", w.Code)
	}
	if got := ownerCount(t, as, tid); got != 1 {
		t.Fatalf("owners = %d, want 1", got)
	}
}

// The guard that refuses everything would pass the two tests above, so this is
// the one that has to keep working.
func TestLegitimateRoleChangesStillWork(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	editor := mkTeamUser(t, as, "editor@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)
	addMemberDirect(t, as, tid, editor, auth.RoleEditor)

	// Owner promotes an editor to admin.
	if w := patchRole(t, s, owner, tid, editor.ID, auth.RoleAdmin.String()); w.Code != http.StatusOK {
		t.Fatalf("owner promotes editor to admin: status %d, body %s", w.Code, w.Body)
	}
	if got := roleOf(t, as, tid, editor.ID); got != auth.RoleAdmin {
		t.Fatalf("editor role = %q, want admin", got)
	}

	// An admin may still move people around below the top rung.
	if w := patchRole(t, s, admin, tid, editor.ID, auth.RoleViewer.String()); w.Code != http.StatusOK {
		t.Fatalf("admin demotes admin to viewer: status %d, body %s", w.Code, w.Body)
	}

	// Owner promotes an admin to owner: two owners is a supported shape.
	if w := patchRole(t, s, owner, tid, admin.ID, auth.RoleOwner.String()); w.Code != http.StatusOK {
		t.Fatalf("owner promotes admin to owner: status %d, body %s", w.Code, w.Body)
	}
	if got := ownerCount(t, as, tid); got != 2 {
		t.Fatalf("owners = %d, want 2", got)
	}

	// With a second owner in place, the first may now step down.
	if w := patchRole(t, s, owner, tid, owner.ID, auth.RoleAdmin.String()); w.Code != http.StatusOK {
		t.Fatalf("owner steps down with a co-owner: status %d, body %s", w.Code, w.Body)
	}
	if got := ownerCount(t, as, tid); got != 1 {
		t.Fatalf("owners after step-down = %d, want 1", got)
	}
}

// postMember runs addMember with actor as the caller.
func postMember(t *testing.T, s *Server, actor auth.User, teamID, email, role string) *httptest.ResponseRecorder {
	t.Helper()
	r := reqAsUser(http.MethodPost, `{"email":"`+email+`","role":"`+role+`"}`, actor)
	r.SetPathValue("id", teamID)
	w := httptest.NewRecorder()
	s.addMember(w, r)
	return w
}

// Refusing the promotion but leaving the add open buys nothing: an admin with a
// second email address adds it as owner, signs in, and demotes the real owner.
func TestAdminCannotAddMemberAsOwner(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	outsider := mkTeamUser(t, as, "outsider@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)

	w := postMember(t, s, admin, tid, "outsider@test", auth.RoleOwner.String())
	if w.Code != http.StatusForbidden {
		t.Fatalf("admin adds an owner: status %d, want 403", w.Code)
	}
	if _, err := as.GetMembership(context.Background(), tid, outsider.ID); err == nil {
		t.Fatal("outsider joined the team despite the refusal")
	}
	if got := ownerCount(t, as, tid); got != 1 {
		t.Fatalf("owners = %d, want 1", got)
	}
}

// The rule is about the top rung and nothing else, so this is the test that
// catches a refusal aimed too wide.
func TestLegitimateAddsStillWork(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	_ = mkTeamUser(t, as, "coowner@test")
	_ = mkTeamUser(t, as, "editor@test")
	_ = mkTeamUser(t, as, "deputy@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)

	if w := postMember(t, s, owner, tid, "coowner@test", auth.RoleOwner.String()); w.Code != http.StatusOK {
		t.Fatalf("owner adds a co-owner: status %d, body %s", w.Code, w.Body)
	}
	if got := ownerCount(t, as, tid); got != 2 {
		t.Fatalf("owners = %d, want 2", got)
	}
	if w := postMember(t, s, admin, tid, "editor@test", auth.RoleEditor.String()); w.Code != http.StatusOK {
		t.Fatalf("admin adds an editor: status %d, body %s", w.Code, w.Body)
	}
	if w := postMember(t, s, admin, tid, "deputy@test", auth.RoleAdmin.String()); w.Code != http.StatusOK {
		t.Fatalf("admin adds an admin: status %d, body %s", w.Code, w.Body)
	}
}

// Handing out owner needs an owner to ask, so a team
// whose owner row vanished out of band (team_members.user_id is ON DELETE
// CASCADE) has no way back through the API. Recovery is an operator INSERT.
func TestOwnerlessTeamCannotBeRepairedThroughTheAPI(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	_ = mkTeamUser(t, as, "rescuer@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)

	// Stand in for the cascade: the owner's row goes without a handler running.
	if err := as.RemoveMember(context.Background(), tid, owner.ID); err != nil {
		t.Fatalf("drop owner membership: %v", err)
	}
	if got := ownerCount(t, as, tid); got != 0 {
		t.Fatalf("owners = %d, want 0", got)
	}

	if w := postMember(t, s, admin, tid, "rescuer@test", auth.RoleOwner.String()); w.Code != http.StatusForbidden {
		t.Fatalf("admin adds an owner into an ownerless team: status %d, want 403", w.Code)
	}
	if w := patchRole(t, s, admin, tid, admin.ID, auth.RoleOwner.String()); w.Code != http.StatusForbidden {
		t.Fatalf("admin promotes themselves in an ownerless team: status %d, want 403", w.Code)
	}
	if got := ownerCount(t, as, tid); got != 0 {
		t.Fatalf("owners = %d, want 0", got)
	}
}

// TestNotificationSettingsConnectorMute is the settings panel's half of the offline
// switch: a fresh team reads back unmuted, a PUT carrying the mute sticks, and a PUT
// that omits the field entirely cannot silence the alert, which is why the wire
// carries the mute and not the subscription.
func TestNotificationSettingsConnectorMute(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")

	read := func() notificationSettingsView {
		t.Helper()
		r := reqAsUser(http.MethodGet, "", owner)
		r.SetPathValue("id", tid)
		w := httptest.NewRecorder()
		s.getNotificationSettings(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("get notifications: status %d, body %s", w.Code, w.Body)
		}
		var v notificationSettingsView
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatalf("decode notifications: %v", err)
		}
		return v
	}
	write := func(body string) {
		t.Helper()
		r := reqAsUser(http.MethodPut, body, owner)
		r.SetPathValue("id", tid)
		w := httptest.NewRecorder()
		s.updateNotificationSettings(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("put %s: status %d, body %s", body, w.Code, w.Body)
		}
	}

	if v := read(); v.MuteConnectorOffline {
		t.Fatalf("a new team reads back muted: %+v", v)
	}

	write(`{"notifyOnFailure":false,"notifyEmail":"","slackWebhookUrl":"","muteConnectorOffline":true}`)
	if v := read(); !v.MuteConnectorOffline {
		t.Fatalf("mute did not stick: %+v", v)
	}

	// The old body shape, from clients written before this field existed.
	write(`{"notifyOnFailure":true,"notifyEmail":"ops@test","slackWebhookUrl":""}`)
	if v := read(); v.MuteConnectorOffline {
		t.Fatalf("a body without the field muted the alert: %+v", v)
	}
}

func TestSwitchTeamMembershipGate(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	outsider := mkTeamUser(t, as, "outsider@test")
	tid := createTeamAs(t, s, owner, "Acme")

	// A non-member cannot switch to the team.
	r := reqAsUser(http.MethodPost, `{"teamId":"`+tid+`"}`, outsider)
	w := httptest.NewRecorder()
	s.switchTeam(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("outsider switch: status %d, want 403", w.Code)
	}
}

// teamMuted reads a team's connector-offline mute back through the settings API,
// so the assertion sees exactly what the notifier and the checkbox see.
func teamMuted(t *testing.T, s *Server, u auth.User, teamID string) bool {
	t.Helper()
	r := reqAsUser(http.MethodGet, "", u)
	r.SetPathValue("id", teamID)
	w := httptest.NewRecorder()
	s.getNotificationSettings(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("get notifications for %s: status %d, body %s", teamID, w.Code, w.Body)
	}
	var v notificationSettingsView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode notifications: %v", err)
	}
	return v.MuteConnectorOffline
}

// muteTeamAs ticks the mute through the settings PUT, the one route a person has.
func muteTeamAs(t *testing.T, s *Server, u auth.User, teamID string) {
	t.Helper()
	r := reqAsUser(http.MethodPut, `{"notifyOnFailure":false,"notifyEmail":"","slackWebhookUrl":"","muteConnectorOffline":true}`, u)
	r.SetPathValue("id", teamID)
	w := httptest.NewRecorder()
	s.updateNotificationSettings(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("mute %s: status %d, body %s", teamID, w.Code, w.Body)
	}
}

// Somebody who has muted the connector-offline alert on every team they own has
// answered the question, so the next team they create opens muted. The mute
// column is the only record of that answer, so it cannot drift from what the
// notifier reads.
func TestNewTeamStartsMutedForAnOwnerWhoMutedEveryTeam(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")

	first := createTeamAs(t, s, owner, "Acme")
	if teamMuted(t, s, owner, first) {
		t.Fatalf("a first team started muted, which is the default-muted flip")
	}
	muteTeamAs(t, s, owner, first)

	second := createTeamAs(t, s, owner, "Acme Two")
	if !teamMuted(t, s, owner, second) {
		t.Fatalf("the next team came back unmuted, so enrolling a connector on it brings the mail back")
	}
}

// The other half: a
// user with nothing to read a preference off, and a user whose mutes are a per-team
// choice, both get the default behaviour.
func TestNewTeamKeepsAlertingWithoutThePreference(t *testing.T) {
	s, as := teamServer()

	// No team owned yet, so there is no answer to read and an empty set is not one.
	fresh := mkTeamUser(t, as, "fresh@test")
	if teamMuted(t, s, fresh, createTeamAs(t, s, fresh, "First")) {
		t.Fatalf("a user's first team started muted with nothing to infer from")
	}

	// One muted team out of two is a choice about that team, not a standing answer.
	mixed := mkTeamUser(t, as, "mixed@test")
	noisy := createTeamAs(t, s, mixed, "Noisy")
	createTeamAs(t, s, mixed, "Quiet")
	muteTeamAs(t, s, mixed, noisy)
	if teamMuted(t, s, mixed, createTeamAs(t, s, mixed, "Third")) {
		t.Fatalf("a partly muted owner had the alert silenced on a team they never asked about")
	}
}

// renameAs runs renameTeam and returns the recorder.
func renameAs(s *Server, u auth.User, teamID, body string) *httptest.ResponseRecorder {
	r := reqAsUser(http.MethodPatch, body, u)
	r.SetPathValue("id", teamID)
	w := httptest.NewRecorder()
	s.renameTeam(w, r)
	return w
}

// A personal team is named after its owner's address, so without a rename it
// reads as ana@acme.example.com in every switcher and invite. Owner and admin
// can rename it; nobody else can.
func TestRenameTeam(t *testing.T) {
	s, as := teamServer()
	aud := store.NewMemory()
	s.Audit = aud
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	editor := mkTeamUser(t, as, "editor@test")
	outsider := mkTeamUser(t, as, "outsider@test")
	ctx := context.Background()
	if err := auth.EnsurePersonalTeam(ctx, as, owner); err != nil {
		t.Fatal(err)
	}
	addMemberDirect(t, as, owner.ID, admin, auth.RoleAdmin)
	addMemberDirect(t, as, owner.ID, editor, auth.RoleEditor)

	for _, tc := range []struct {
		name string
		who  auth.User
		body string
		want int
	}{
		{"an editor", editor, `{"name":"Nope"}`, http.StatusForbidden},
		{"somebody not on the team", outsider, `{"name":"Nope"}`, http.StatusNotFound},
		{"a blank name", owner, `{"name":"   "}`, http.StatusBadRequest},
		{"a name on two lines", owner, `{"name":"Acme\nCo"}`, http.StatusBadRequest},
		{"a name too long to print", owner, `{"name":"` + strings.Repeat("x", maxTeamNameLen+1) + `"}`, http.StatusBadRequest},
		{"the owner", owner, `{"name":"  Acme  "}`, http.StatusOK},
		{"an admin", admin, `{"name":"Acme Inc"}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := renameAs(s, tc.who, owner.ID, tc.body); w.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body)
			}
		})
	}
	team, err := as.GetTeam(ctx, owner.ID)
	if err != nil || team.Name != "Acme Inc" {
		t.Fatalf("the team is called %q (%v), want Acme Inc", team.Name, err)
	}
	ev, _ := aud.ListAudit(store.AuditFilter{OwnerID: owner.ID, Action: auditActionTeamRename})
	if len(ev) != 2 {
		t.Fatalf("%d team.rename events, want 2", len(ev))
	}
	names := map[string]bool{}
	for _, e := range ev {
		d := detailsOf(t, e)
		names[d["previousName"].(string)+" -> "+d["name"].(string)] = true
	}
	if !names["Owner's team -> Acme"] || !names["Acme -> Acme Inc"] {
		t.Fatalf("the trail reads %v, want both renames with the name each replaced", names)
	}

	// The invite mail reads the team row, so it says the new name.
	m := &inviteMailer{}
	s.Auth.Mailer = m
	sendInviteAs(t, s, owner, owner.ID, "colleague@test")
	if m.team != "Acme Inc" {
		t.Fatalf("the invite names the team %q, want Acme Inc", m.team)
	}
}

// A team an owner creates alerts them when a run fails until they switch it off.
func TestNewTeamAlertsOnRunFailureByDefault(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")

	r := reqAsUser(http.MethodGet, "", owner)
	r.SetPathValue("id", tid)
	w := httptest.NewRecorder()
	s.getNotificationSettings(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("get notifications: status %d, body %s", w.Code, w.Body)
	}
	var v notificationSettingsView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode notifications: %v", err)
	}
	if !v.NotifyOnFailure {
		t.Fatalf("a new team starts with run-failure alerts off: %+v", v)
	}
}

// Adding somebody to a team puts them there at sign-in, once: a team they chose
// since, or one they were already in, is left alone, and making a team does not move its owner.
func TestAddMemberSetsTheDefaultTeamOnlyOnJoin(t *testing.T) {
	s, as := teamServer()
	ctx := context.Background()
	owner := mkTeamUser(t, as, "owner@test")
	dana := mkTeamUser(t, as, "dana@test")
	chose := mkTeamUser(t, as, "chose@test")
	acme := createTeamAs(t, s, owner, "Acme")
	other := createTeamAs(t, s, owner, "Other")

	defaultOf := func(u auth.User) string {
		t.Helper()
		got, err := as.UserByID(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.DefaultTeamID == nil {
			return ""
		}
		return *got.DefaultTeamID
	}
	add := func(teamID string, target auth.User) {
		t.Helper()
		r := reqAsUser(http.MethodPost, `{"email":"`+target.Email+`","role":"editor"}`, owner)
		r.SetPathValue("id", teamID)
		w := httptest.NewRecorder()
		s.addMember(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("addMember: %d %s", w.Code, w.Body)
		}
	}

	if got := defaultOf(owner); got == acme || got == other {
		t.Fatalf("creating a team moved its owner to it: %q", got)
	}
	add(acme, dana)
	if got := defaultOf(dana); got != acme {
		t.Fatalf("a direct add left the default at %q, want %q", got, acme)
	}
	// A second team does not take her from the first, and re-adding to the first does not either.
	add(other, dana)
	add(acme, dana)
	if got := defaultOf(dana); got != acme {
		t.Fatalf("default moved to %q", got)
	}
	// Somebody who had already chosen a team keeps it.
	if err := as.SetDefaultTeam(ctx, chose.ID, other); err != nil {
		t.Fatal(err)
	}
	add(acme, chose)
	if got := defaultOf(chose); got != other {
		t.Fatalf("an add overrode the chosen team: %q", got)
	}
}
