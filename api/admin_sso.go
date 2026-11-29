// The way back in when a team locks itself out of its own account. It sits behind
// requireSuperadmin, and dropping the connection puts the team's members back on
// passwords, which stay dormant on the row instead of being deleted.
package api

import (
	"net/http"

	"github.com/dagweave/dagweave/store"
)

// The domain and whether it was live at the time, because the audit row is the only record left after the delete.
type ssoOverrideAudit struct {
	Domain   string `json:"domain"`
	Enforced bool   `json:"enforced"`
}

func (s *Server) deleteTeamSSOOverride(w http.ResponseWriter, r *http.Request) {
	admin, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	st, ok := s.ssoStore()
	if !ok {
		writeError(w, http.StatusNotImplemented, errAdminUnavailable)
		return
	}
	teamID := r.PathValue("id")
	before, err := st.SSOConnectionByTeam(r.Context(), teamID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := st.DeleteSSOConnection(r.Context(), teamID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.auditEvent(r, teamID, admin.ID, admin.Email, auditActionAdminSSOOverride,
		store.AuditOutcomeSuccess, "team", teamID, ssoOverrideAudit{
			Domain:   before.HDDomain,
			Enforced: before.Enforced,
		})
	writeJSON(w, http.StatusOK, ssoConnectionView{})
}
