package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// adminTeamsCap bounds a search, so a one-letter query cannot list every team with its members.
const adminTeamsCap = 20

// auditActionAdminTeamsView records a superadmin reading teams and their members'
// addresses. Recorded on every read, successful or not, because what it exposes
// is a list of real people's email addresses.
const auditActionAdminTeamsView = "admin.teams.view"

type adminTeamMember struct {
	UserID string `json:"userId"`
	Email  string `json:"email"`
	Role   string `json:"role"`
}

// adminTeam is what the admin screen shows for one team: enough to tell whose it is
// and who is in it.
type adminTeam struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Personal bool              `json:"personal"`
	Members  []adminTeamMember `json:"members"`
	// Set when the team has a sign-on connection, which is what Remove SSO drops.
	SSO *adminTeamSSO `json:"sso,omitempty"`
	// Set when the team is in an organisation, whose own connection stands in for the team's while it is required.
	Organisation *adminTeamOrganisation `json:"organisation,omitempty"`
}

type adminTeamOrganisation struct {
	ID   string        `json:"id"`
	Name string        `json:"name"`
	SSO  *adminTeamSSO `json:"sso,omitempty"`
}

type adminTeamSSO struct {
	Domain   string `json:"domain"`
	Enforced bool   `json:"enforced"`
	Provider string `json:"provider"`
	// ProviderName is what the screen calls Provider.
	ProviderName string `json:"providerName"`
}

func (s *Server) adminSSO(c auth.SSOConnection) *adminTeamSSO {
	out := &adminTeamSSO{Domain: c.HDDomain, Enforced: c.Enforced, Provider: c.Provider, ProviderName: "identity provider"}
	var client any
	switch c.Provider {
	case "", auth.ProviderGoogle:
		out.Provider, out.ProviderName = auth.ProviderGoogle, "Google"
	case auth.ProviderGitHub:
		out.ProviderName = "GitHub organisation"
	case auth.ProviderOIDC:
		client = s.Auth.oidc()
	case auth.ProviderSAML:
		client = s.Auth.saml()
	}
	if p, ok := client.(interface{ displayName() string }); ok {
		out.ProviderName = p.displayName()
	}
	return out
}

// adminFindTeams is GET /api/admin/teams?q=. q matches a team id exactly, a team
// name as a case-insensitive substring, or a member's full email address. A partial
// address is not searched, because no store method lists users; personal teams
// were named after their owner's address, so most of those still match by name.
func (s *Server) adminFindTeams(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	s.auditTeamsView(r, "", q)
	ts, _ := s.teamStore()
	briefs, ok := s.Auth.Store.(auth.AdminStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, errAdminUnavailable)
		return
	}
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"teams": []adminTeam{}, "cap": adminTeamsCap})
		return
	}
	ctx := r.Context()
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] && len(ids) < adminTeamsCap {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if strings.Contains(q, "@") {
		u, err := s.Auth.Store.UserByEmail(ctx, auth.NormalizeEmail(q))
		if failedToAsk(err, auth.ErrUserNotFound) {
			writeError(w, http.StatusServiceUnavailable, storeUnavailable("admin teams: the member lookup", err))
			return
		}
		if err == nil {
			teams, err := ts.ListTeamsForUser(ctx, u.ID)
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, storeUnavailable("admin teams: the member's teams", err))
				return
			}
			for _, t := range teams {
				add(t.ID)
			}
		}
	}
	all, err := briefs.ListTeamBriefs(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("admin teams: listing teams", err))
		return
	}
	needle := strings.ToLower(q)
	for _, b := range all {
		if b.ID == q || strings.Contains(strings.ToLower(b.Name), needle) {
			add(b.ID)
		}
	}
	out := make([]adminTeam, 0, len(ids))
	for _, id := range ids {
		t, err := s.adminTeamByID(ctx, ts, id)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, storeUnavailable("admin teams: reading a team", err))
			return
		}
		out = append(out, t)
	}
	writeJSON(w, http.StatusOK, map[string]any{"teams": out, "cap": adminTeamsCap})
}

// adminGetTeam is GET /api/admin/teams/{id}, which the link in an ask's email opens.
func (s *Server) adminGetTeam(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.auditTeamsView(r, id, "")
	ts, _ := s.teamStore()
	t, err := s.adminTeamByID(r.Context(), ts, id)
	if errors.Is(err, auth.ErrTeamNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("admin teams: reading a team", err))
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) auditTeamsView(r *http.Request, teamID, query string) {
	actorID := ""
	if u, ok := userFromContext(r.Context()); ok {
		actorID = u.ID
	}
	s.recordAudit(r, actorID, auditActionAdminTeamsView, store.AuditOutcomeSuccess, "team", teamID, map[string]string{"query": query})
}

func (s *Server) adminTeamByID(ctx context.Context, ts auth.TeamStore, id string) (adminTeam, error) {
	t, err := ts.GetTeam(ctx, id)
	if err != nil {
		return adminTeam{}, err
	}
	members, err := ts.ListMembers(ctx, id)
	if err != nil {
		return adminTeam{}, err
	}
	out := adminTeam{ID: t.ID, Name: t.Name, Personal: t.Personal, Members: []adminTeamMember{}}
	for _, m := range members {
		u, err := s.Auth.Store.UserByID(ctx, m.UserID)
		// A membership can outlive its user row; the id still says who it was.
		if failedToAsk(err, auth.ErrUserNotFound) {
			return adminTeam{}, err
		}
		out.Members = append(out.Members, adminTeamMember{UserID: m.UserID, Email: u.Email, Role: m.Role.String()})
	}
	if st, ok := s.ssoStore(); ok {
		conn, err := st.SSOConnectionByTeam(ctx, id)
		if failedToAsk(err, auth.ErrSSONotConfigured) {
			return adminTeam{}, err
		}
		if err == nil {
			out.SSO = s.adminSSO(conn)
		}
	}
	if orgs, ok := s.orgStore(); ok && t.OrganisationID != nil {
		org, err := orgs.GetOrganisation(ctx, *t.OrganisationID)
		if err != nil {
			return adminTeam{}, err
		}
		out.Organisation = &adminTeamOrganisation{ID: org.ID, Name: org.Name}
		if st, ok := s.ssoStore(); ok {
			conn, err := st.SSOConnectionByOrganisation(ctx, org.ID)
			if failedToAsk(err, auth.ErrSSONotConfigured) {
				return adminTeam{}, err
			}
			if err == nil {
				out.Organisation.SSO = s.adminSSO(conn)
			}
		}
	}
	return out, nil
}
