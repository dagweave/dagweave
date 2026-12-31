// The organisation half of single sign-on: the settings a team has, set once by an
// admin of the organisation for every team in it. Every route acts for the caller's
// active team's organisation. While the organisation requires its own connection, the
// teams' own are kept and unused, so writes to them are refused here too.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// organisationVerifyPrefix marks a test sign-in cookie as an organisation's. Ids are UUIDs, so no team's looks like it.
const organisationVerifyPrefix = "@organisation:"

var (
	errNotOrganisationSSOAdmin = errors.New("Only an admin of this organisation can see or change its single sign-on.")
	// errSSOManaged refuses a write to a team's connection that would change nothing about how anybody signs in.
	errSSOManaged = errors.New("Your organisation manages single sign-on for this team. An admin of the organisation can change it.")
	// errJoinSignOutFailed is the 503 when a team joined but the sessions that should have ended did not. Joining again can't retry it.
	errJoinSignOutFailed = errors.New("Your team joined the organisation, but we couldn't sign everyone else on it out. An admin of the organisation can turn required single sign-on on again to retry.")
)

func (s *Server) requireOrganisationAdmin(r *http.Request, orgID string) error {
	orgs, _ := s.orgStore()
	u, _ := userFromContext(r.Context())
	admin, err := orgs.IsOrganisationAdmin(r.Context(), orgID, u.ID)
	if err != nil {
		return err
	}
	if !admin {
		return &httpError{status: http.StatusForbidden, err: errNotOrganisationSSOAdmin}
	}
	return nil
}

// organisationSSOAdmin answers the active team and its organisation when the caller is an admin of it, and writes the refusal otherwise.
func (s *Server) organisationSSOAdmin(w http.ResponseWriter, r *http.Request) (teamID, orgID string, ok bool) {
	ts, _ := s.teamStore()
	team, err := ts.GetTeam(r.Context(), s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		//failopen:allow organisationSSOAdmin open=false 0326-the-error-that-became-an-answer.md -- the refusal is already written, so false stops the handler
		return "", "", false
	}
	if team.OrganisationID == nil {
		writeError(w, http.StatusBadRequest, errNoOrganisation)
		return "", "", false
	}
	if err := s.requireOrganisationAdmin(r, *team.OrganisationID); err != nil {
		writeAuthzErr(w, err)
		//failopen:allow organisationSSOAdmin open=false 0326-the-error-that-became-an-answer.md -- the refusal is already written, so false stops the handler
		return "", "", false
	}
	return team.ID, *team.OrganisationID, true
}

func (s *Server) writeOrganisationSSO(w http.ResponseWriter, r *http.Request, orgID string) {
	st, _ := s.ssoStore()
	view, err := s.ssoView(st.SSOConnectionByOrganisation(r.Context(), orgID))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) getOrganisationSSO(w http.ResponseWriter, r *http.Request) {
	if _, orgID, ok := s.organisationSSOAdmin(w, r); ok {
		s.writeOrganisationSSO(w, r, orgID)
	}
}

func (s *Server) putOrganisationSSO(w http.ResponseWriter, r *http.Request) {
	teamID, orgID, ok := s.organisationSSOAdmin(w, r)
	if !ok {
		return
	}
	c, err := s.decodeSSOConnection(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	st, _ := s.ssoStore()
	c.OrganisationID = orgID
	if err := st.SaveOrganisationSSO(r.Context(), c); err != nil {
		writeSentinelErr(w, err)
		return
	}
	details := map[string]any{"provider": c.Provider, "domain": c.HDDomain}
	// Read back, because a new domain or provider also ends the requirement, and a blank admin email keeps the stored one.
	if saved, err := st.SSOConnectionByOrganisation(r.Context(), orgID); err == nil {
		details["enforced"], details["adminSubject"] = saved.Enforced, saved.AdminSubject
	}
	s.recordAudit(r, teamID, auditActionOrganisationSSOUpdate, store.AuditOutcomeSuccess, "organisation", orgID, details)
	s.writeOrganisationSSO(w, r, orgID)
}

// putOrganisationSSOEnforced requires the connection of every team in the organisation, or stops requiring it.
func (s *Server) putOrganisationSSOEnforced(w http.ResponseWriter, r *http.Request) {
	teamID, orgID, ok := s.organisationSSOAdmin(w, r)
	if !ok {
		return
	}
	var body v1EnforcedRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	st, _ := s.ssoStore()
	if err := st.SetOrganisationSSOEnforced(r.Context(), orgID, body.Enforced); err != nil {
		writeSentinelErr(w, err)
		return
	}
	conn, err := st.SSOConnectionByOrganisation(r.Context(), orgID)
	// Before the sign-out, which can fail with the requirement already on.
	s.recordAudit(r, teamID, auditActionOrganisationSSOEnforce, store.AuditOutcomeSuccess, "organisation", orgID,
		map[string]any{"domain": conn.HDDomain, "enforced": body.Enforced})
	if body.Enforced {
		var members []auth.TeamMember
		if err == nil {
			members, err = s.organisationMembers(r.Context(), orgID)
		}
		if err == nil {
			err = s.signOutSSOBound(r, conn, members)
		}
		if err != nil {
			log.Printf("503: requiring SSO in organisation %s: signing its people out: %v", orgID, err)
			writeError(w, http.StatusServiceUnavailable, errSSOSignOutFailed)
			return
		}
	}
	s.writeOrganisationSSO(w, r, orgID)
}

// organisationMembers is every membership in the organisation's teams, so somebody on two of them is in it twice.
func (s *Server) organisationMembers(ctx context.Context, orgID string) ([]auth.TeamMember, error) {
	ts, _ := s.teamStore()
	orgs, _ := s.orgStore()
	teams, err := orgs.OrganisationTeams(ctx, orgID)
	if err != nil {
		return nil, err
	}
	var out []auth.TeamMember
	for _, t := range teams {
		members, err := ts.ListMembers(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, members...)
	}
	return out, nil
}

// signOutJoiningTeam ends the sessions of the people an organisation's required connection binds on a team that just joined it.
func (s *Server) signOutJoiningTeam(r *http.Request, teamID string) error {
	st, ok := s.ssoStore()
	if !ok {
		return nil
	}
	conn, err := st.SSOConnectionInForce(r.Context(), teamID)
	if errors.Is(err, auth.ErrSSONotConfigured) || (err == nil && conn.OrganisationID == "") {
		return nil
	}
	if err != nil {
		return err
	}
	ts, _ := s.teamStore()
	members, err := ts.ListMembers(r.Context(), teamID)
	if err != nil {
		return err
	}
	return s.signOutSSOBound(r, conn, members)
}

func (s *Server) putOrganisationSSOMachineSignIn(w http.ResponseWriter, r *http.Request) {
	teamID, orgID, ok := s.organisationSSOAdmin(w, r)
	if !ok {
		return
	}
	days, err := decodeSSOMachineDays(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	st, _ := s.ssoStore()
	conn, err := st.SSOConnectionByOrganisation(r.Context(), orgID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	err = st.SetOrganisationSSOSignInLimit(r.Context(), orgID, days)
	if errors.Is(err, auth.ErrSSOSignInLimit) {
		writeError(w, http.StatusBadRequest, errSSOMachineDays)
		return
	}
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if days != conn.SignInLimitDays {
		s.recordAudit(r, teamID, auditActionOrganisationSSOMachineLimit, store.AuditOutcomeSuccess, "organisation", orgID,
			map[string]int{"old": conn.SignInLimitDays, "new": days})
	}
	s.writeOrganisationSSO(w, r, orgID)
}

// deleteOrganisationSSO drops the organisation's connection, which puts each team back on its own.
func (s *Server) deleteOrganisationSSO(w http.ResponseWriter, r *http.Request) {
	teamID, orgID, ok := s.organisationSSOAdmin(w, r)
	if !ok {
		return
	}
	st, _ := s.ssoStore()
	// Read first so the audit row says what the organisation gave up.
	conn, err := st.SSOConnectionByOrganisation(r.Context(), orgID)
	if errors.Is(err, auth.ErrSSONotConfigured) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err == nil {
		err = st.DeleteOrganisationSSO(r.Context(), orgID)
	}
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, teamID, auditActionOrganisationSSORemove, store.AuditOutcomeSuccess, "organisation", orgID,
		ssoOverrideAudit{Domain: conn.HDDomain, Enforced: conn.Enforced})
	w.WriteHeader(http.StatusNoContent)
}

// startOrganisationSSOVerify sends the admin to the organisation's provider for the test sign-in.
func (s *Server) startOrganisationSSOVerify(w http.ResponseWriter, r *http.Request) {
	_, orgID, ok := s.organisationSSOAdmin(w, r)
	if !ok {
		return
	}
	st, _ := s.ssoStore()
	conn, err := st.SSOConnectionByOrganisation(r.Context(), orgID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.redirectToSSOVerify(w, r, conn.Provider, organisationVerifyPrefix+orgID)
}

// ssoManagedBy is the organisation whose required connection a team uses in place of its own, or nil.
func (s *Server) ssoManagedBy(ctx context.Context, teamID string) (*orgTeamView, error) {
	st, _ := s.ssoStore()
	c, err := st.SSOConnectionInForce(ctx, teamID)
	if errors.Is(err, auth.ErrSSONotConfigured) || (err == nil && c.OrganisationID == "") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	orgs, _ := s.orgStore()
	org, err := orgs.GetOrganisation(ctx, c.OrganisationID)
	if err != nil {
		return nil, err
	}
	return &orgTeamView{ID: org.ID, Name: org.Name}, nil
}

// requireTeamSSOEditor is requireTeamManager for a write to the team's own connection, refused while the organisation's is in force.
func (s *Server) requireTeamSSOEditor(r *http.Request, ts auth.TeamStore, teamID string) error {
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		return err
	}
	by, err := s.ssoManagedBy(r.Context(), teamID)
	if err != nil {
		return err
	}
	if by != nil {
		return &httpError{status: http.StatusConflict, err: errSSOManaged}
	}
	return nil
}

// organisationRequiresSSO says whether an organisation requires single sign-on, for the screens that name it.
func (s *Server) organisationRequiresSSO(ctx context.Context, orgID string) (bool, error) {
	st, ok := s.ssoStore()
	if !ok {
		return false, nil
	}
	c, err := st.SSOConnectionByOrganisation(ctx, orgID)
	if errors.Is(err, auth.ErrSSONotConfigured) {
		return false, nil
	}
	return c.Enforced, err
}

// deleteOrganisationSSOOverride is deleteTeamSSOOverride for an organisation whose admin is locked out with everybody else.
func (s *Server) deleteOrganisationSSOOverride(w http.ResponseWriter, r *http.Request) {
	admin, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	st, ok := s.ssoStore()
	orgs, hasOrgs := s.orgStore()
	if !ok || !hasOrgs {
		writeError(w, http.StatusNotImplemented, errAdminUnavailable)
		return
	}
	orgID := r.PathValue("id")
	before, err := st.SSOConnectionByOrganisation(r.Context(), orgID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	teams, err := orgs.OrganisationTeams(r.Context(), orgID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := st.DeleteOrganisationSSO(r.Context(), orgID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// A trail belongs to a team, so each one whose sign-in this changed gets the row. An organisation every team has left has only the superadmin's.
	owners := []string{admin.ID}
	if len(teams) > 0 {
		owners = nil
		for _, t := range teams {
			owners = append(owners, t.ID)
		}
	}
	for _, owner := range owners {
		s.auditEvent(r, owner, admin.ID, admin.Email, auditActionAdminSSOOverride, store.AuditOutcomeSuccess, "organisation", orgID,
			ssoOverrideAudit{Domain: before.HDDomain, Enforced: before.Enforced})
	}
	writeJSON(w, http.StatusOK, ssoConnectionView{})
}
