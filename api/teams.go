package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/mailer"
	"github.com/dagweave/dagweave/store"
)

// teamStore returns the auth store viewed as a TeamStore. Both concrete auth
// stores implement it; the team routes only mount when this succeeds.
func (s *Server) teamStore() (auth.TeamStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	ts, ok := s.Auth.Store.(auth.TeamStore)
	if !ok {
		return nil, false
	}
	return tokenMemberships{ts}, true
}

// callerTeamIDs returns the ids of teams the authenticated caller belongs to, used
// to widen team-visible WFT reads. It is empty (leaving the
// store owner-exact) whenever TEAMS_ENABLED is off, there is no team store, the
// request is unauthenticated, or the user is in no team.
//
// A store failure is returned and not folded into that empty slice.
// Those are not the same answer: a failing store read as "this
// person is in no teams" would let the caller carry on with the narrower
// view. Callers refuse the request instead.
func (s *Server) callerTeamIDs(r *http.Request) ([]string, error) {
	if !s.TeamsEnabled {
		return nil, nil
	}
	ts, ok := s.teamStore()
	if !ok {
		return nil, nil
	}
	u, ok := userFromContext(r.Context())
	if !ok {
		return nil, nil
	}
	teams, err := ts.ListTeamsForUser(r.Context(), u.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(teams))
	for _, t := range teams {
		ids = append(ids, t.ID)
	}
	return ids, nil
}

// teamView is a team plus the caller's role in it.
type teamView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	Personal bool   `json:"personal"`
	// Yours marks the caller's own personal team, as against one they were added to.
	Yours bool `json:"yours,omitempty"`
	// OwnerEmail names whose team it is, to a caller who does not own it and only when there is one owner.
	OwnerEmail string `json:"ownerEmail,omitempty"`
	// Can is what this role may do, off the same table the checkers read.
	Can canView `json:"can"`
	// The organisation the team is in, which the publish dialog offers to list to.
	Organisation *orgTeamView `json:"organisation,omitempty"`
}

// soleOwnerEmail is the address of a team's one owner, or "" with none or several.
func (s *Server) soleOwnerEmail(ctx context.Context, ts auth.TeamStore, teamID string) (string, error) {
	members, err := ts.ListMembers(ctx, teamID)
	if err != nil {
		return "", err
	}
	owners := []string{}
	for _, m := range members {
		if m.Role == auth.RoleOwner {
			owners = append(owners, m.UserID)
		}
	}
	if len(owners) != 1 {
		return "", nil
	}
	u, err := s.Auth.Store.UserByID(ctx, owners[0])
	if err != nil && !errors.Is(err, auth.ErrUserNotFound) {
		return "", err
	}
	return u.Email, nil
}

// memberView is a team member with the human-readable email resolved. In a group's
// list a pending invite rides along as Pending with its InviteID and no user.
type memberView struct {
	UserID   string `json:"userId"`
	Email    string `json:"email"`
	Role     string `json:"role"`
	InviteID string `json:"inviteId,omitempty"`
	Pending  bool   `json:"pending,omitempty"`
}

// requireTeamManager loads the caller's membership on teamID and returns it only
// if they may manage members. 404 for a team the caller is not a member of (so a
// team id cannot be probed), 403 if they are a member without the capability, and
// 500 when the store could not say which of those it is.
//
// member:manage decides it, read off the role table and not spelled out here a
// second time, so the two cannot drift apart. It is asked through RoleAllows and not
// s.authorize, because that skips the Can call with RBAC off and the
// routes behind this one hold either way.
func (s *Server) requireTeamManager(r *http.Request, ts auth.TeamStore, teamID string) (auth.TeamMember, error) {
	u, _ := userFromContext(r.Context())
	mem, err := ts.GetMembership(r.Context(), teamID, u.ID)
	if errors.Is(err, auth.ErrMemberNotFound) {
		return auth.TeamMember{}, &httpError{status: http.StatusNotFound, err: errors.New("team not found")}
	}
	// A read that could not reach an answer is not a team that is not there, and this one is retryable.
	if err != nil {
		return auth.TeamMember{}, &httpError{status: http.StatusInternalServerError, err: err}
	}
	if !authz.RoleAllows(mem.Role, authz.ActionMemberManage) {
		return auth.TeamMember{}, &httpError{status: http.StatusForbidden, err: errAuthzDenied}
	}
	return mem, nil
}

// listTeams returns the caller's teams (with their role) plus the pinned active
// team id, for the team switcher and settings.
func (s *Server) listTeams(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())
	teams, err := ts.ListTeamsForUser(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	views := make([]teamView, 0, len(teams))
	orgs := map[string]*orgTeamView{}
	for _, t := range teams {
		// The team came out of ListTeamsForUser, so a miss is the row leaving mid-request and stays an empty role.
		m, err := ts.GetMembership(r.Context(), t.ID, u.ID)
		if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		view := teamView{ID: t.ID, Name: t.Name, Role: m.Role.String(), Personal: t.Personal, Can: canFor(m.Role)}
		view.Yours = t.Personal && t.ID == u.ID
		if m.Role != authz.RoleNone && m.Role != auth.RoleOwner {
			view.OwnerEmail, err = s.soleOwnerEmail(r.Context(), ts, t.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
		}
		if orgStore, ok := s.orgStore(); ok && t.OrganisationID != nil {
			id := *t.OrganisationID
			if _, seen := orgs[id]; !seen {
				org, err := orgStore.GetOrganisation(r.Context(), id)
				if err != nil {
					writeError(w, http.StatusInternalServerError, err)
					return
				}
				orgs[id] = &orgTeamView{ID: org.ID, Name: org.Name}
			}
			view.Organisation = orgs[id]
		}
		views = append(views, view)
	}
	// An unpinned session is not "no team": sessionContext says "The team is
	// best-effort: no pin leaves the personal team", and that is what resolveOwner
	// then does. Reporting "" made every client believe there was no active team,
	// which emptied ShareModal's member list on a plain login, until the reader
	// found Switch to this team.
	// activeTeamID itself still answers "" with no pin and no remembered team,
	// because auth.go:328 needs it to mean that; only what we tell the browser changes.
	active, err := s.activeTeamID(r, u)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("teams: reading the session's pin", err))
		return
	}
	if active == "" {
		// Only when the row is really in the list. The personal team is an alias
		// (its id IS the user id) and ownership resolves without a row, so naming
		// one that ListTeamsForUser did not return would leave teams.find(...)
		// undefined exactly as before, while claiming otherwise.
		for _, t := range teams {
			if t.ID == u.ID {
				active = u.ID
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"teams":        views,
		"activeTeamId": active,
	})
}

// createTeam creates a new (non-personal) team owned by the caller.
func (s *Server) createTeam(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())

	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		writeError(w, http.StatusBadRequest, errors.New("Give the team a name."))
		return
	}

	id, err := auth.NewUserID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	now := time.Now()
	// The id is 128 fresh random bits and the slug is null, so a taken key here is ours, not a name clash.
	if err := ts.CreateTeam(r.Context(), auth.Team{ID: id, Name: body.Name, CreatedAt: now,
		// A team an owner creates alerts them when a run fails until they turn it off. Teams that
		// already exist keep what they stored: switching those on would start mailing owners who never asked.
		NotifyOnFailure:      true,
		MuteConnectorOffline: mutesConnectorOffline(r.Context(), ts, u.ID)}); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := ts.AddMember(r.Context(), auth.TeamMember{TeamID: id, UserID: u.ID, Role: auth.RoleOwner, CreatedAt: now}); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, id, auditActionTeamCreate, store.AuditOutcomeSuccess, "team", id, map[string]string{"name": body.Name})
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

// maxTeamNameLen bounds a name every invite mail and team switcher prints.
const maxTeamNameLen = 100

// renameTeam names a team: body {name}. Owner or admin, on the member:manage rung
// that already runs the roster, since the name is what invitees and teammates read.
// A personal team renames too; it starts out called after its owner, as in Alice's team.
func (s *Server) renameTeam(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > maxTeamNameLen || strings.ContainsFunc(name, unicode.IsControl) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("a team name is 1 to %d characters, on one line", maxTeamNameLen))
		return
	}
	team, err := ts.GetTeam(r.Context(), teamID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := ts.RenameTeam(r.Context(), teamID, name); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, teamID, auditActionTeamRename, store.AuditOutcomeSuccess, "team", teamID,
		map[string]string{"name": name, "previousName": team.Name})
	writeJSON(w, http.StatusOK, map[string]string{"id": teamID, "name": name})
}

// mutesConnectorOffline reports whether every team userID already owns has the
// connector-offline alert muted, which is what a new team of theirs then starts as.
// Somebody who has ticked that box on all of them has answered the question, and
// asking again on each new team is how the answer gets lost.
//
// Owning nothing is not an answer, so a first team alerts: silencing the reaper for
// people who never said anything would hide outages. One unmuted team is enough to veto,
// because a mute is a deliberate act and its absence is only ever the default.
//
// Every failure answers false, the way NotifyConnectorOffline carries on past a bad
// settings read: a store that will not answer must not be what stops an alert.
func mutesConnectorOffline(ctx context.Context, ts auth.TeamStore, userID string) bool {
	teams, err := ts.ListTeamsForUser(ctx, userID)
	if err != nil {
		log.Printf("[teams] connector-mute default for user %s: %v", userID, err)
		return false
	}
	owned := 0
	for _, t := range teams {
		m, err := ts.GetMembership(ctx, t.ID, userID)
		if err != nil {
			log.Printf("[teams] connector-mute default: membership on %s: %v", t.ID, err)
			return false
		}
		// A team this user does not own is somebody else's answer, whichever way it went.
		if m.Role != auth.RoleOwner {
			continue
		}
		if !t.MuteConnectorOffline {
			return false
		}
		owned++
	}
	return owned > 0
}

// listMembers returns a team's members. Any member may read the roster.
func (s *Server) listMembers(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())
	teamID := r.PathValue("id")

	_, err := ts.GetMembership(r.Context(), teamID, u.ID)
	// The roster a store cannot read is not a team the caller is outside of.
	if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// A non-member cannot enumerate a team's roster.
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("team not found"))
		return
	}
	members, err := ts.ListMembers(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	views := make([]memberView, 0, len(members))
	for _, m := range members {
		email := ""
		if usr, err := s.Auth.Store.UserByID(r.Context(), m.UserID); err == nil {
			email = usr.Email
		}
		views = append(views, memberView{UserID: m.UserID, Email: email, Role: m.Role.String()})
	}
	writeJSON(w, http.StatusOK, views)
}

// addMember grants an existing user (by email) a role on a team. Owner/admin
// only. Handing out owner takes
// an owner, the same rung updateMemberRole holds back.
func (s *Server) addMember(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	caller, err := s.requireTeamManager(r, ts, teamID)
	if err != nil {
		writeAuthzErr(w, err)
		return
	}

	var body struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	email := auth.NormalizeEmail(body.Email)
	role, ok := authz.ParseRole(strings.TrimSpace(body.Role))
	if email == "" || !ok {
		writeError(w, http.StatusBadRequest, errors.New("Enter an email address and pick a role."))
		return
	}
	// Decided before the email is read, so it says nothing about who has an account.
	if role == auth.RoleOwner && caller.Role != auth.RoleOwner {
		writeError(w, http.StatusForbidden, errAuthzDenied)
		return
	}
	target, err := s.Auth.Store.UserByEmail(r.Context(), email)
	if failedToAsk(err, auth.ErrUserNotFound) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("adding a member: reading the account", err))
		return
	}
	if err != nil {
		// No invite flow yet: only an existing user can be added.
		writeError(w, http.StatusNotFound, errors.New("No Dagweave account uses that email. Invite them instead."))
		return
	}
	// AddMember is idempotent, so a repeat add must not move the team they already chose.
	_, existing := ts.GetMembership(r.Context(), teamID, target.ID)
	if err := ts.AddMember(r.Context(), auth.TeamMember{TeamID: teamID, UserID: target.ID, Role: role, CreatedAt: time.Now()}); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Somebody still on their own team lands in the one they were just added to, so they don't sign in to an empty workspace.
	if errors.Is(existing, auth.ErrMemberNotFound) {
		if err := auth.DefaultToNewTeam(r.Context(), ts, target, teamID); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	s.recordAudit(r, teamID, auditActionTeamMemberAdd, store.AuditOutcomeSuccess, "user", target.ID, map[string]string{"role": role.String(), "email": target.Email})
	writeJSON(w, http.StatusOK, memberView{UserID: target.ID, Email: target.Email, Role: role.String()})
}

// updateMemberRole changes a member's role. Owner/admin only, and the top rung is
// held back from admins: granting owner takes an owner, and the last owner cannot
// be demoted.
func (s *Server) updateMemberRole(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	caller, err := s.requireTeamManager(r, ts, teamID)
	if err != nil {
		writeAuthzErr(w, err)
		return
	}
	var body struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	role, ok := authz.ParseRole(strings.TrimSpace(body.Role))
	if !ok {
		writeError(w, http.StatusBadRequest, errors.New("Pick a role."))
		return
	}
	target := r.PathValue("userId")
	// Read off the caller alone, so it says nothing about who the target is.
	if role == auth.RoleOwner && caller.Role != auth.RoleOwner {
		writeError(w, http.StatusForbidden, errAuthzDenied)
		return
	}
	// The orphan rule removeMember enforces, pointed at a demotion instead.
	if victim, err := ts.GetMembership(r.Context(), teamID, target); err == nil &&
		victim.Role == auth.RoleOwner && role != auth.RoleOwner && lastOwner(r, ts, teamID) {
		writeError(w, http.StatusConflict, errors.New("This is the team's last owner. Make someone else an owner first."))
		return
	}
	// Read before the change, so the row says who moved from what to what.
	from := ""
	if before, err := ts.GetMembership(r.Context(), teamID, target); err == nil {
		from = before.Role.String()
	}
	if err := s.setMemberRole(r.Context(), ts, teamID, target, role); err != nil {
		writeSentinelErr(w, err)
		return
	}
	details := map[string]string{"role": role.String(), "to": role.String()}
	if from != "" {
		details["from"] = from
	}
	if email := s.actorEmail(r.Context(), target); email != "" {
		details["email"] = email
	}
	s.recordAudit(r, teamID, auditActionTeamMemberRole, store.AuditOutcomeSuccess, "user", target, details)
	w.WriteHeader(http.StatusOK)
}

// removeMember drops a membership. Owner/admin only. The last owner cannot be
// removed (a team must always have an owner).
func (s *Server) removeMember(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	u, _ := userFromContext(r.Context())
	target := r.PathValue("userId")
	// Guard the last owner so a team can't be orphaned.
	if victim, err := ts.GetMembership(r.Context(), teamID, target); err == nil && victim.Role == auth.RoleOwner {
		if lastOwner(r, ts, teamID) {
			writeError(w, http.StatusConflict, errors.New("This is the team's last owner. Make someone else an owner first."))
			return
		}
	}
	over, err := readHandOver(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Their shares and machines go first, so a failure leaves them a member who can be removed again, not a stranger whose laptop still reports in.
	if err := s.withShareLock(r.Context(), shareLockWait, func() error {
		return s.releaseMember(r.Context(), teamID, target, over, func(action, objectType, objectID string, details map[string]string) {
			s.recordAudit(r, teamID, action, store.AuditOutcomeSuccess, objectType, objectID, details)
		})
	}); err != nil {
		writeRemovalErr(w, err)
		return
	}
	if err := s.revokeMachines(r, teamID, target); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Somebody who leaves by their own choice needs no notice of it.
	remove := ts.RemoveMemberByOther
	if target == u.ID {
		remove = ts.RemoveMember
	}
	if err := remove(r.Context(), teamID, target); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, teamID, auditActionTeamMemberRemove, store.AuditOutcomeSuccess, "user", target,
		map[string]string{"email": s.actorEmail(r.Context(), target)})
	w.WriteHeader(http.StatusNoContent)
}

// removalNoticeView is the JSON shape of a notice that the caller was taken off a team.
type removalNoticeView struct {
	ID       string `json:"id"`
	TeamName string `json:"teamName"`
}

// listRemovalNotices returns the caller's own notices that they have not dismissed.
func (s *Server) listRemovalNotices(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())
	notices, err := ts.RemovalNotices(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]removalNoticeView, 0, len(notices))
	for _, n := range notices {
		out = append(out, removalNoticeView{ID: n.ID, TeamName: n.TeamName})
	}
	writeJSON(w, http.StatusOK, out)
}

// dismissRemovalNotice deletes one of the caller's own notices. An id that is somebody
// else's answers like one that is already gone.
func (s *Server) dismissRemovalNotice(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())
	if err := ts.DismissRemovalNotice(r.Context(), u.ID, r.PathValue("id")); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// notificationSettingsView is the JSON shape of a team's alert config. The connector
// field is the mute and not the subscription, so a PUT that leaves it out (which
// is every client written before it existed) cannot silence the alert by accident.
type notificationSettingsView struct {
	NotifyOnFailure      bool   `json:"notifyOnFailure"`
	NotifyOnApproval     bool   `json:"notifyOnApproval"`
	NotifyEmail          string `json:"notifyEmail"`
	SlackWebhookURL      string `json:"slackWebhookUrl"`
	MuteConnectorOffline bool   `json:"muteConnectorOffline"`
}

// getNotificationSettings returns a team's run-failure alert config. Owner/admin
// only (the settings drive who gets alerted and via which channel).
func (s *Server) getNotificationSettings(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	cfg, err := ts.GetNotificationSettings(r.Context(), teamID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	// Kept off notificationSettingsView so the strict PUT body does not grow a field it ignores.
	writeJSON(w, http.StatusOK, struct {
		notificationSettingsView
		OwnerEmails []string `json:"ownerEmails"`
		EmailSetUp  bool     `json:"emailSetUp"`
	}{
		notificationSettingsView: notificationSettingsView{
			NotifyOnFailure:      cfg.NotifyOnFailure,
			NotifyOnApproval:     cfg.NotifyOnApproval,
			NotifyEmail:          cfg.NotifyEmail,
			SlackWebhookURL:      cfg.SlackWebhookURL,
			MuteConnectorOffline: cfg.MuteConnectorOffline,
		},
		OwnerEmails: teamOwnerEmails(r.Context(), ts, s.Auth.Store, teamID),
		EmailSetUp:  s.Auth.Mailer != nil && mailer.Delivers(s.Auth.Mailer),
	})
}

// getNotificationSummary tells any member which alerts are on and by which way.
// It carries no webhook, address or count: the settings stay the managers'.
func (s *Server) getNotificationSummary(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())
	teamID := r.PathValue("id")
	_, err := ts.GetMembership(r.Context(), teamID, u.ID)
	if errors.Is(err, auth.ErrMemberNotFound) {
		writeError(w, http.StatusNotFound, errors.New("team not found"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cfg, err := ts.GetNotificationSettings(r.Context(), teamID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	emailSetUp := s.Auth.Mailer != nil && mailer.Delivers(s.Auth.Mailer)
	writeJSON(w, http.StatusOK, struct {
		NotifyOnFailure          bool `json:"notifyOnFailure"`
		NotifyOnApproval         bool `json:"notifyOnApproval"`
		NotifyOnConnectorOffline bool `json:"notifyOnConnectorOffline"`
		Email                    bool `json:"email"`
		Slack                    bool `json:"slack"`
	}{
		NotifyOnFailure:          cfg.NotifyOnFailure,
		NotifyOnApproval:         cfg.NotifyOnApproval,
		NotifyOnConnectorOffline: !cfg.MuteConnectorOffline,
		Email:                    emailSetUp && (cfg.NotifyEmail != "" || len(teamOwnerEmails(r.Context(), ts, s.Auth.Store, teamID)) > 0),
		Slack:                    cfg.SlackWebhookURL != "",
	})
}

// updateNotificationSettings replaces a team's run-failure alert config. Owner/
// admin only. Empty notifyEmail/slackWebhookUrl clear those overrides.
func (s *Server) updateNotificationSettings(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var body notificationSettingsView
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	if err := ts.SetNotificationSettings(r.Context(), teamID, auth.NotificationSettings{
		NotifyOnFailure:      body.NotifyOnFailure,
		NotifyOnApproval:     body.NotifyOnApproval,
		NotifyEmail:          strings.TrimSpace(body.NotifyEmail),
		SlackWebhookURL:      strings.TrimSpace(body.SlackWebhookURL),
		MuteConnectorOffline: body.MuteConnectorOffline,
	}); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, teamID, auditActionTeamNotifyUpdate, store.AuditOutcomeSuccess, "team", teamID, nil)
	w.WriteHeader(http.StatusOK)
}

// alertMuteView is whether the caller has muted the team's alert emails for themselves.
// A pointer, so a PUT that leaves it out is refused and not read as unmuting.
type alertMuteView struct {
	Muted *bool `json:"muted"`
}

// getAlertMute returns the caller's own mute. Any member may read theirs.
func (s *Server) getAlertMute(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())
	mem, err := ts.GetMembership(r.Context(), r.PathValue("id"), u.ID)
	if errors.Is(err, auth.ErrMemberNotFound) {
		writeError(w, http.StatusNotFound, errors.New("team not found"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, alertMuteView{Muted: &mem.MuteAlerts})
}

// putAlertMute sets the caller's own mute. Any member may set theirs, and nobody else's.
func (s *Server) putAlertMute(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())
	teamID := r.PathValue("id")
	var body alertMuteView
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil || body.Muted == nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	_, err := ts.GetMembership(r.Context(), teamID, u.ID)
	if err == nil {
		err = ts.SetAlertMute(r.Context(), teamID, u.ID, *body.Muted)
	}
	if errors.Is(err, auth.ErrMemberNotFound) {
		writeError(w, http.StatusNotFound, errors.New("team not found"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, teamID, auditActionTeamAlertMute, store.AuditOutcomeSuccess, "user", u.ID,
		map[string]string{"muted": fmt.Sprint(*body.Muted)})
	w.WriteHeader(http.StatusOK)
}

// switchTeam pins the caller's session to a team they belong to and remembers it for the next sign-in.
func (s *Server) switchTeam(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())

	var body struct {
		TeamID string `json:"teamId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	_, err := ts.GetMembership(r.Context(), body.TeamID, u.ID)
	// 403 is the answer a client never comes back from, so a store that could not read must not give it.
	if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusForbidden, errors.New("You're not a member of that team."))
		return
	}
	c, err := r.Cookie(s.sessionCookieName())
	if err != nil || c.Value == "" {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	if err := ts.SetActiveTeam(r.Context(), auth.HashToken(c.Value), body.TeamID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// A switch reads as a choice, so the next sign-in starts on it too.
	if err := ts.SetDefaultTeam(r.Context(), u.ID, body.TeamID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// lastOwner reports whether teamID has exactly one owner.
func lastOwner(r *http.Request, ts auth.TeamStore, teamID string) bool {
	members, err := ts.ListMembers(r.Context(), teamID)
	if err != nil {
		return false
	}
	owners := 0
	for _, m := range members {
		if m.Role == auth.RoleOwner {
			owners++
		}
	}
	return owners <= 1
}
