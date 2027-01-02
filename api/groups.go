// Group CRUD and membership, both ways a group can exist. A group with no
// idp_group_id is somebody's own list. One that names a Google group is a mapping
// the fifteen-minute sync fills, so its membership belongs to the directory while
// the row itself is still the team's to rename or drop. Managing groups needs the
// same owner/admin role that manages team members, matching the model's
// "manager: [user] or can_manage_members from owner_team". Reads are open to any
// member. Every mutation and every refusal lands in the audit log.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// groupView is a group on the wire. source tells the UI whether the sync owns its
// membership, and the mapping is what the sync reconciles that membership against.
type groupView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	IDPGroupID string `json:"idpGroupId,omitempty"`
	SSORole    string `json:"ssoRole,omitempty"`
	// Unused is a mapping that does not count for the connection the team signs in through now, so no sync fills it.
	Unused bool `json:"unused,omitempty"`
}

func groupViewOf(g auth.Group) groupView {
	return groupView{ID: g.ID, Name: g.Name, Source: g.Source, IDPGroupID: g.IDPGroupID, SSORole: g.SSORole.String()}
}

// unusedMappings names the mappings among a team's groups that do not count for the connection in force.
func (s *Server) unusedMappings(ctx context.Context, teamID string, groups []auth.Group) (map[string]bool, error) {
	unused := map[string]bool{}
	for _, g := range groups {
		if g.Source == auth.GroupSourceIDP {
			unused[g.ID] = true
		}
	}
	st, ok := s.Auth.Store.(auth.MappedGroupStore)
	if len(unused) == 0 || !ok {
		return nil, nil
	}
	c, err := s.connectionInForce(ctx, teamID)
	if err != nil {
		return nil, err
	}
	counting, err := auth.MappedGroups(ctx, st, c, teamID)
	for _, g := range counting {
		delete(unused, g.ID)
	}
	return unused, err
}

// errGroupNameRequired is the refusal create and rename share.
var errGroupNameRequired = errors.New("a group name is required")

// errGroupMapping refuses half a mapping and a role the sync cannot rank, either of
// which leaves a group the sync reads and cannot fill.
var errGroupMapping = errors.New("a mapped group needs an idpGroupId and an ssoRole of admin, editor or viewer")

// mappableRole is a role a mapped group may hand its members. Owner is left out
// because no sync demotes one, so a mapping could never take it back.
func mappableRole(role authz.Role) bool {
	return role == auth.RoleAdmin || role == auth.RoleEditor || role == auth.RoleViewer
}

// groupContext gates the mutation on the team-manager role and loads the group named in the path.
func (s *Server) groupContext(w http.ResponseWriter, r *http.Request, action string) (auth.GroupStore, auth.Group, bool) {
	gs, teamID, ok := s.manageableTeam(w, r, action)
	if !ok {
		return nil, auth.Group{}, false
	}
	g, err := gs.GetGroup(r.Context(), r.PathValue("groupId"))
	// A group from another team reads as absent, so an id cannot be probed.
	if err != nil || g.TeamID != teamID {
		writeError(w, http.StatusNotFound, auth.ErrGroupNotFound)
		return nil, auth.Group{}, false
	}
	return gs, g, true
}

// manageableTeam resolves the team store and checks the caller may manage it, recording a refusal.
func (s *Server) manageableTeam(w http.ResponseWriter, r *http.Request, action string) (auth.GroupStore, string, bool) {
	gs, ok := s.groupStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrGroupNotFound)
		return nil, "", false
	}
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		s.recordAudit(r, teamID, action, store.AuditOutcomeDenied, "group", r.PathValue("groupId"),
			s.withGroupName(r.Context(), teamID, r.PathValue("groupId"), map[string]string{"reason": "not_a_team_manager"}))
		writeAuthzErr(w, err)
		return nil, "", false
	}
	return gs, teamID, true
}

// withGroupName adds the name of owner's group to a row's details, which is all a reader has once the group is deleted.
func (s *Server) withGroupName(ctx context.Context, owner, groupID string, d map[string]string) map[string]string {
	if gs, ok := s.groupStore(); ok && groupID != "" {
		if g, err := gs.GetGroup(ctx, groupID); err == nil && g.TeamID == owner {
			d["name"] = g.Name
		}
	}
	return d
}

// withEmail adds the address of the person a membership row is about. One that can't be read is left out.
func withEmail(email string, d map[string]string) map[string]string {
	if email != "" {
		d["email"] = email
	}
	return d
}

// readableTeam gates a group read on plain team membership, the way listMembers
// does, and hands back that membership.
func (s *Server) readableTeam(w http.ResponseWriter, r *http.Request) (auth.GroupStore, auth.TeamMember, bool) {
	gs, ok := s.groupStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrGroupNotFound)
		return nil, auth.TeamMember{}, false
	}
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())
	// A non-member cannot enumerate a team's groups, matching the roster.
	mem, err := ts.GetMembership(r.Context(), r.PathValue("id"), u.ID)
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("team not found"))
		return nil, auth.TeamMember{}, false
	}
	return gs, mem, true
}

// listGroups returns a team's groups. Any member may read the list, like the roster.
func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	gs, mem, ok := s.readableTeam(w, r)
	if !ok {
		return
	}
	teamID := mem.TeamID
	groups, err := gs.ListGroups(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	unused, err := s.unusedMappings(r.Context(), teamID, groups)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]groupView, 0, len(groups))
	for _, g := range groups {
		v := groupViewOf(g)
		v.Unused = unused[g.ID]
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// createGroup adds a group to the team: body {name} for one somebody keeps by
// hand, plus {idpGroupId, ssoRole} to map it onto a Google group the sync fills.
// This is the only way a mapping is written, so without it the sync has nothing to
// reconcile against.
func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	gs, teamID, ok := s.manageableTeam(w, r, auditActionGroupCreate)
	if !ok {
		return
	}
	var body struct {
		Name       string `json:"name"`
		IDPGroupID string `json:"idpGroupId"`
		SSORole    string `json:"ssoRole"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, errGroupNameRequired)
		return
	}
	id, err := auth.NewUserID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	g := auth.Group{ID: id, TeamID: teamID, Name: name, Source: auth.GroupSourceManual, CreatedAt: time.Now()}
	idp, roleName := strings.ToLower(strings.TrimSpace(body.IDPGroupID)), strings.TrimSpace(body.SSORole)
	if idp != "" || roleName != "" {
		// A role the sync cannot rank reads as no role at all, which takes the whole group out of the team.
		role, _ := authz.ParseRole(roleName)
		if idp == "" || !mappableRole(role) {
			writeError(w, http.StatusBadRequest, errGroupMapping)
			return
		}
		// Its name is one the connection in force knows, so it counts for that connection alone.
		conn, err := s.connectionInForce(r.Context(), teamID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, storeUnavailable("mapping a group: reading the team's connection", err))
			return
		}
		g.Source, g.IDPGroupID, g.SSORole, g.OrganisationID = auth.GroupSourceIDP, idp, role, conn.OrganisationID
	}
	if err := gs.CreateGroup(r.Context(), g); err != nil {
		writeSentinelErr(w, err)
		return
	}
	details := map[string]string{"name": name}
	if g.IDPGroupID != "" {
		details["idpGroupId"], details["ssoRole"] = g.IDPGroupID, g.SSORole.String()
	}
	s.recordAudit(r, teamID, auditActionGroupCreate, store.AuditOutcomeSuccess, "group", id, details)
	writeJSON(w, http.StatusOK, groupViewOf(g))
}

// updateGroup renames a group: body {name}. A mapped group renames too, since no
// sync writes the name; the mapping under it is fixed at creation.
func (s *Server) updateGroup(w http.ResponseWriter, r *http.Request) {
	gs, g, ok := s.groupContext(w, r, auditActionGroupUpdate)
	if !ok {
		return
	}
	name, ok := decodeGroupName(w, r)
	if !ok {
		return
	}
	unused, err := s.unusedMappings(r.Context(), g.TeamID, []auth.Group{g})
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("renaming a group: reading the team's connection", err))
		return
	}
	if err := gs.RenameGroup(r.Context(), g.ID, name); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, g.TeamID, auditActionGroupUpdate, store.AuditOutcomeSuccess, "group", g.ID,
		map[string]string{"name": name, "previousName": g.Name})
	g.Name = name
	v := groupViewOf(g)
	v.Unused = unused[g.ID]
	writeJSON(w, http.StatusOK, v)
}

// deleteGroup drops the group, its membership and the grants naming it.
// On a mapped group this is how a wrong mapping is taken back, since nothing edits
// one in place.
func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	gs, g, ok := s.groupContext(w, r, auditActionGroupDelete)
	if !ok {
		return
	}
	// DeleteGroup drops the grants auth stores. Those held in OpenFGA are out of its reach,
	// so they are read first: a failed read leaves the group to be deleted again.
	objects, err := s.teamObjects(r.Context(), g.TeamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := gs.DeleteGroup(r.Context(), g.ID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// The group is gone now, so the clean-up outlives a caller who hangs up.
	ctx := context.WithoutCancel(r.Context())
	for _, o := range objects {
		for _, held := range o.grants {
			if held.GroupID != g.ID {
				continue
			}
			if err := s.revokeShare(ctx, o.obj, held.Relation, held.Subject()); err != nil {
				log.Printf("delete group %s: revoke %s on %s %s: %v", g.ID, held.Relation, o.obj.Type, o.obj.Label(), err)
			}
		}
	}
	s.recordAudit(r, g.TeamID, auditActionGroupDelete, store.AuditOutcomeSuccess, "group", g.ID,
		map[string]string{"name": g.Name})
	w.WriteHeader(http.StatusNoContent)
}

// listGroupMembers returns a group's members with emails resolved, like listMembers.
// An owner or admin also sees the invites waiting in it, marked pending; everyone
// else reads only people, since the pending invite list is theirs alone too.
func (s *Server) listGroupMembers(w http.ResponseWriter, r *http.Request) {
	gs, mem, ok := s.readableTeam(w, r)
	if !ok {
		return
	}
	g, err := gs.GetGroup(r.Context(), r.PathValue("groupId"))
	if err != nil || g.TeamID != mem.TeamID {
		writeError(w, http.StatusNotFound, auth.ErrGroupNotFound)
		return
	}
	members, err := gs.ListGroupMembers(r.Context(), g.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]memberView, 0, len(members))
	for _, m := range members {
		email := ""
		if usr, err := s.Auth.Store.UserByID(r.Context(), m.UserID); err == nil {
			email = usr.Email
		}
		out = append(out, memberView{UserID: m.UserID, Email: email})
	}
	if is, ok := s.inviteStore(); ok && authz.RoleAllows(mem.Role, authz.ActionMemberManage) {
		waiting, err := is.ListGroupInvites(r.Context(), g.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, inv := range waiting {
			out = append(out, memberView{Email: inv.Email, InviteID: inv.ID, Pending: true})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// addGroupMember puts a team member in the group, body {userId}, or has a pending
// invite wait in it, body {inviteId}, until somebody accepts that invite.
func (s *Server) addGroupMember(w http.ResponseWriter, r *http.Request) {
	gs, g, ok := s.groupContext(w, r, auditActionGroupMemberAdd)
	if !ok {
		return
	}
	if !s.editableGroup(w, r, g, auditActionGroupMemberAdd) {
		return
	}
	var body struct {
		UserID   string `json:"userId"`
		InviteID string `json:"inviteId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	userID, inviteID := strings.TrimSpace(body.UserID), strings.TrimSpace(body.InviteID)
	if (userID == "") == (inviteID == "") {
		writeError(w, http.StatusBadRequest, errors.New("a userId or an inviteId is required, and not both"))
		return
	}
	if inviteID != "" {
		s.addGroupInvite(w, r, g, inviteID)
		return
	}
	ts, _ := s.teamStore()
	// Only a teammate can join, so a group never widens access past its own team.
	_, err := ts.GetMembership(r.Context(), g.TeamID, userID)
	if failedToAsk(err, auth.ErrMemberNotFound) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("adding a group member: reading the membership", err))
		return
	}
	if err != nil {
		s.recordAudit(r, g.TeamID, auditActionGroupMemberAdd, store.AuditOutcomeDenied, "group", g.ID,
			map[string]string{"userId": userID, "reason": "not_a_team_member", "name": g.Name})
		writeError(w, http.StatusNotFound, errors.New("that user is not a member of this team"))
		return
	}
	if err := gs.AddGroupMember(r.Context(), auth.GroupMember{GroupID: g.ID, UserID: userID, CreatedAt: time.Now()}); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, g.TeamID, auditActionGroupMemberAdd, store.AuditOutcomeSuccess, "group", g.ID,
		withEmail(s.actorEmail(r.Context(), userID), map[string]string{"userId": userID, "name": g.Name}))
	w.WriteHeader(http.StatusOK)
}

// addGroupInvite has one of the team's own pending invites wait in the group.
func (s *Server) addGroupInvite(w http.ResponseWriter, r *http.Request, g auth.Group, inviteID string) {
	is, ok := s.inviteStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrInviteNotFound)
		return
	}
	// Only this team's pending invites, so a group never waits on somebody else's.
	pending, err := is.ListInvites(r.Context(), g.TeamID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("adding an invite to a group: reading the invites", err))
		return
	}
	at := slices.IndexFunc(pending, func(inv auth.TeamInvite) bool { return inv.ID == inviteID })
	if at < 0 {
		s.recordAudit(r, g.TeamID, auditActionGroupMemberAdd, store.AuditOutcomeDenied, "group", g.ID,
			map[string]string{"inviteId": inviteID, "reason": "not_a_pending_invite", "name": g.Name})
		writeError(w, http.StatusNotFound, errors.New("that invite is not pending on this team"))
		return
	}
	if err := is.AddInviteToGroup(r.Context(), inviteID, g.ID, time.Now()); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, g.TeamID, auditActionGroupMemberAdd, store.AuditOutcomeSuccess, "group", g.ID,
		withEmail(pending[at].Email, map[string]string{"inviteId": inviteID, "name": g.Name}))
	w.WriteHeader(http.StatusOK)
}

// removeGroupInvite stops a pending invite waiting in the group.
func (s *Server) removeGroupInvite(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.groupContext(w, r, auditActionGroupMemberRemove)
	if !ok {
		return
	}
	if !s.editableGroup(w, r, g, auditActionGroupMemberRemove) {
		return
	}
	is, ok := s.inviteStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrInviteNotFound)
		return
	}
	inviteID := r.PathValue("inviteId")
	// As in removeGroupMember: only an invite that was waiting in the group is named as leaving it.
	email := ""
	if waiting, err := is.ListGroupInvites(r.Context(), g.ID); err == nil {
		if at := slices.IndexFunc(waiting, func(inv auth.TeamInvite) bool { return inv.ID == inviteID }); at >= 0 {
			email = waiting[at].Email
		}
	}
	if err := is.RemoveInviteFromGroup(r.Context(), inviteID, g.ID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, g.TeamID, auditActionGroupMemberRemove, store.AuditOutcomeSuccess, "group", g.ID,
		withEmail(email, map[string]string{"inviteId": inviteID, "name": g.Name}))
	w.WriteHeader(http.StatusNoContent)
}

// removeGroupMember takes a user out of the group.
func (s *Server) removeGroupMember(w http.ResponseWriter, r *http.Request) {
	gs, g, ok := s.groupContext(w, r, auditActionGroupMemberRemove)
	if !ok {
		return
	}
	if !s.editableGroup(w, r, g, auditActionGroupMemberRemove) {
		return
	}
	userID := r.PathValue("userId")
	// Removing somebody who is not in the group succeeds too, and the id may be another team's: only a member is looked up.
	email := ""
	members, err := gs.ListGroupMembers(r.Context(), g.ID)
	if err == nil && slices.ContainsFunc(members, func(m auth.GroupMember) bool { return m.UserID == userID }) {
		email = s.actorEmail(r.Context(), userID)
	}
	if err := gs.RemoveGroupMember(r.Context(), g.ID, userID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, g.TeamID, auditActionGroupMemberRemove, store.AuditOutcomeSuccess, "group", g.ID,
		withEmail(email, map[string]string{"userId": userID, "name": g.Name}))
	w.WriteHeader(http.StatusNoContent)
}

// editableGroup refuses a membership write to a mapped group, since the next sync would undo it.
func (s *Server) editableGroup(w http.ResponseWriter, r *http.Request, g auth.Group, action string) bool {
	if g.Source != auth.GroupSourceIDP {
		return true
	}
	s.recordAudit(r, g.TeamID, action, store.AuditOutcomeDenied, "group", g.ID,
		map[string]string{"reason": "idp_managed", "name": g.Name})
	writeError(w, http.StatusConflict, auth.ErrGroupNotEditable)
	return false
}

// decodeGroupName reads and trims the {name} body shared by create and rename.
func decodeGroupName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return "", false
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, errGroupNameRequired)
		return "", false
	}
	return name, true
}
