// Organisations group teams so their members see each other's organisation
// listings. Every route acts for the caller's active team: its owner creates one,
// accepts an invitation or takes the team out, and an admin of the organisation
// it is in invites other teams.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

const maxOrganisationNameLen = 100

var (
	errOrganisationName     = errors.New("Give the organisation a name of up to 100 characters.")
	errNotTeamOwner         = errors.New("only an owner of this team can do that")
	errNotOrganisationAdmin = errors.New("only an admin of this organisation can invite teams")
	errNoOrganisation       = errors.New("this team isn't in an organisation")
	errTeamInOrganisation   = errors.New("that team is already in an organisation")
	errInvitedTeamNotFound  = errors.New("no team has that id")
	errNoInvitation         = errors.New("that organisation hasn't invited this team")
)

func (s *Server) orgStore() (auth.OrganisationStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	orgs, ok := s.Auth.Store.(auth.OrganisationStore)
	return orgs, ok
}

// requireTeamOwner is requireTeamManager narrowed to owners, the role that
// makes every decision about which organisation a team is in.
func (s *Server) requireTeamOwner(r *http.Request, ts auth.TeamStore, teamID string) error {
	u, _ := userFromContext(r.Context())
	mem, err := ts.GetMembership(r.Context(), teamID, u.ID)
	if errors.Is(err, auth.ErrMemberNotFound) {
		return &httpError{status: http.StatusNotFound, err: errors.New("team not found")}
	}
	if err != nil {
		return &httpError{status: http.StatusInternalServerError, err: err}
	}
	if mem.Role != auth.RoleOwner {
		return &httpError{status: http.StatusForbidden, err: errNotTeamOwner}
	}
	return nil
}

type orgTeamView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type organisationView struct {
	ID    string        `json:"id"`
	Name  string        `json:"name"`
	Admin bool          `json:"admin"`
	Teams []orgTeamView `json:"teams"`
	// SSORequired says every team in it signs in through the organisation's single sign-on.
	SSORequired bool `json:"ssoRequired"`
	// Only an admin is told which teams have been invited and not joined.
	Invited []orgTeamView `json:"invited,omitempty"`
}

// orgInvitationView is an organisation that invited the team. SSORequired tells its owner what accepting asks of the team.
type orgInvitationView struct {
	orgTeamView
	SSORequired bool `json:"ssoRequired"`
}

func orgTeamViews(ts []auth.Team) []orgTeamView {
	out := make([]orgTeamView, 0, len(ts))
	for _, t := range ts {
		out = append(out, orgTeamView{ID: t.ID, Name: t.Name})
	}
	return out
}

// getOrganisation is GET /api/organisation: the active team's organisation, and
// the organisations that have invited it.
func (s *Server) getOrganisation(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	orgs, _ := s.orgStore()
	teamID := s.ownerID(r)
	u, _ := userFromContext(r.Context())
	if _, err := ts.GetMembership(r.Context(), teamID, u.ID); err != nil {
		writeSentinelErr(w, store.ErrNotFound)
		return
	}
	team, err := ts.GetTeam(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := struct {
		TeamID       string              `json:"teamId"`
		Organisation *organisationView   `json:"organisation"`
		Invitations  []orgInvitationView `json:"invitations"`
	}{TeamID: teamID, Invitations: []orgInvitationView{}}
	if team.OrganisationID != nil {
		view, err := s.organisationView(r, orgs, *team.OrganisationID, u.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		out.Organisation = view
	}
	invitations, err := orgs.TeamInvitations(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, o := range invitations {
		required, err := s.organisationRequiresSSO(r.Context(), o.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		out.Invitations = append(out.Invitations, orgInvitationView{orgTeamView{ID: o.ID, Name: o.Name}, required})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) organisationView(r *http.Request, orgs auth.OrganisationStore, orgID, userID string) (*organisationView, error) {
	org, err := orgs.GetOrganisation(r.Context(), orgID)
	if err != nil {
		return nil, err
	}
	admin, err := orgs.IsOrganisationAdmin(r.Context(), orgID, userID)
	if err != nil {
		return nil, err
	}
	teams, err := orgs.OrganisationTeams(r.Context(), orgID)
	if err != nil {
		return nil, err
	}
	required, err := s.organisationRequiresSSO(r.Context(), orgID)
	if err != nil {
		return nil, err
	}
	view := &organisationView{ID: org.ID, Name: org.Name, Admin: admin, Teams: orgTeamViews(teams), SSORequired: required}
	if admin {
		invited, err := orgs.InvitedTeams(r.Context(), orgID)
		if err != nil {
			return nil, err
		}
		view.Invited = orgTeamViews(invited)
	}
	return view, nil
}

// createOrganisation is POST /api/organisation {name}: the active team's owner
// makes an organisation with the team in it and themselves as its first admin.
func (s *Server) createOrganisation(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	orgs, _ := s.orgStore()
	teamID := s.ownerID(r)
	if err := s.requireTeamOwner(r, ts, teamID); err != nil {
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
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" || len(body.Name) > maxOrganisationNameLen {
		writeError(w, http.StatusBadRequest, errOrganisationName)
		return
	}
	id, err := auth.NewUserID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	u, _ := userFromContext(r.Context())
	err = orgs.CreateOrganisation(r.Context(), auth.Organisation{ID: id, Name: body.Name, CreatedAt: time.Now()}, teamID, u.ID)
	if errors.Is(err, auth.ErrTeamInOrganisation) {
		writeError(w, http.StatusConflict, errors.New("this team is already in an organisation"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, teamID, auditActionOrganisationCreate, store.AuditOutcomeSuccess, "organisation", id,
		map[string]string{"name": body.Name})
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

// inviteTeam is POST /api/organisation/invites {teamId}: an admin of the active
// team's organisation invites another team, which joins when its owner accepts.
func (s *Server) inviteTeam(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	orgs, _ := s.orgStore()
	u, _ := userFromContext(r.Context())
	team, err := ts.GetTeam(r.Context(), s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, store.ErrNotFound)
		return
	}
	if team.OrganisationID == nil {
		writeError(w, http.StatusBadRequest, errNoOrganisation)
		return
	}
	orgID := *team.OrganisationID
	admin, err := orgs.IsOrganisationAdmin(r.Context(), orgID, u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !admin {
		writeError(w, http.StatusForbidden, errNotOrganisationAdmin)
		return
	}
	var body struct {
		TeamID string `json:"teamId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	body.TeamID = strings.TrimSpace(body.TeamID)
	switch err := orgs.InviteTeam(r.Context(), orgID, body.TeamID); {
	case errors.Is(err, auth.ErrTeamNotFound):
		writeError(w, http.StatusNotFound, errInvitedTeamNotFound)
		return
	case errors.Is(err, auth.ErrTeamInOrganisation):
		writeError(w, http.StatusConflict, errTeamInOrganisation)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, team.ID, auditActionOrganisationInvite, store.AuditOutcomeSuccess, "organisation", orgID,
		map[string]string{"team": body.TeamID})
	w.WriteHeader(http.StatusNoContent)
}

// acceptOrganisation is POST /api/organisation/accept {organisationId}: the
// active team's owner takes up an invitation, and the team joins.
func (s *Server) acceptOrganisation(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	orgs, _ := s.orgStore()
	teamID := s.ownerID(r)
	if err := s.requireTeamOwner(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var body struct {
		OrganisationID string `json:"organisationId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	switch err := orgs.AcceptOrganisationInvite(r.Context(), body.OrganisationID, teamID); {
	case errors.Is(err, auth.ErrOrganisationInviteNotFound):
		writeError(w, http.StatusNotFound, errNoInvitation)
		return
	case errors.Is(err, auth.ErrTeamInOrganisation):
		writeError(w, http.StatusConflict, errors.New("this team is already in an organisation. Take it out of that one first"))
		return
	case errors.Is(err, auth.ErrSSOSetForOrganisation):
		writeSentinelErr(w, err)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, teamID, auditActionOrganisationJoin, store.AuditOutcomeSuccess, "organisation", body.OrganisationID, nil)
	if err := s.signOutJoiningTeam(r, teamID); err != nil {
		log.Printf("503: team %s joining organisation %s: signing its people out: %v", teamID, body.OrganisationID, err)
		writeError(w, http.StatusServiceUnavailable, errJoinSignOutFailed)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// leaveOrganisation is DELETE /api/organisation: the active team's owner takes
// the team out. Its listings stop reaching the organisation, and what other teams
// installed from it stays theirs.
func (s *Server) leaveOrganisation(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	orgs, _ := s.orgStore()
	teamID := s.ownerID(r)
	if err := s.requireTeamOwner(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	team, err := ts.GetTeam(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if team.OrganisationID == nil {
		writeError(w, http.StatusBadRequest, errNoOrganisation)
		return
	}
	if err := orgs.LeaveOrganisation(r.Context(), teamID); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, teamID, auditActionOrganisationLeave, store.AuditOutcomeSuccess, "organisation", *team.OrganisationID, nil)
	w.WriteHeader(http.StatusNoContent)
}

// inOrganisation reports whether teamID is in an organisation.
func (s *Server) inOrganisation(r *http.Request, teamID string) (bool, error) {
	ts, ok := s.teamStore()
	if !ok {
		return false, nil
	}
	t, err := ts.GetTeam(r.Context(), teamID)
	if errors.Is(err, auth.ErrTeamNotFound) {
		return false, nil
	}
	return err == nil && t.OrganisationID != nil, err
}

// organisationTeamIDs is every team in an organisation with one of teamIDs: the
// owners whose organisation listings the caller may see. Empty with no store.
func (s *Server) organisationTeamIDs(r *http.Request, teamIDs []string) ([]string, error) {
	orgs, ok := s.orgStore()
	if !ok {
		return nil, nil
	}
	return orgs.OrganisationTeamIDs(r.Context(), teamIDs)
}
