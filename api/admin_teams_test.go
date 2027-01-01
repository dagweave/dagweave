package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// teamsServer has a superadmin, Ben on his personal team named after his
// address, and Acme, a shared team he and Cara are on.
func teamsServer(t *testing.T) (*Server, *auth.MemoryStore, *store.Memory, map[string]auth.User) {
	t.Helper()
	s, as, ms := auditedAdminServer(t)
	ctx := context.Background()
	users := map[string]auth.User{}
	for _, email := range []string{"ben@acme.example.com", "cara@acme.example.com"} {
		mkAdminUser(t, as, email)
		u, err := as.UserByEmail(ctx, email)
		if err != nil {
			t.Fatalf("lookup %s: %v", email, err)
		}
		users[email] = u
	}
	m, j := users["ben@acme.example.com"], users["cara@acme.example.com"]
	for _, tm := range []auth.Team{
		{ID: m.ID, Name: m.Email, Personal: true},
		{ID: "team-acme", Name: "Acme"},
	} {
		if err := as.CreateTeam(ctx, tm); err != nil {
			t.Fatalf("CreateTeam %s: %v", tm.Name, err)
		}
	}
	for _, mb := range []auth.TeamMember{
		{TeamID: m.ID, UserID: m.ID, Role: auth.RoleOwner},
		{TeamID: "team-acme", UserID: m.ID, Role: auth.RoleOwner},
		{TeamID: "team-acme", UserID: j.ID, Role: auth.RoleEditor},
	} {
		if err := as.AddMember(ctx, mb); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
	}
	return s, as, ms, users
}

func findTeams(t *testing.T, s *Server, as *auth.MemoryStore, email, q string) (int, []adminTeam) {
	t.Helper()
	w := do(t, s, http.MethodGet, "/api/admin/teams?q="+url.QueryEscape(q), "", issueCookie(t, s, as, email))
	var got struct {
		Teams []adminTeam `json:"teams"`
	}
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode %s: %v", w.Body, err)
		}
	}
	return w.Code, got.Teams
}

func teamIDs(teams []adminTeam) map[string]bool {
	out := map[string]bool{}
	for _, tm := range teams {
		out[tm.ID] = true
	}
	return out
}

// A superadmin finds a team by any part of its name, by a member's address, or by
// its id, and sees the plan and who is on it.
func TestASuperadminFindsATeamByNameMemberOrID(t *testing.T) {
	s, as, _, users := teamsServer(t)
	m := users["ben@acme.example.com"]

	code, byName := findTeams(t, s, as, "admin@test", "ACME")
	if code != http.StatusOK || len(byName) != 2 || !teamIDs(byName)["team-acme"] || !teamIDs(byName)[m.ID] {
		t.Fatalf("by name = %d %+v, want Acme and the personal team named acme.example.com", code, byName)
	}

	_, byMember := findTeams(t, s, as, "admin@test", "Cara@Acme.example.com")
	if len(byMember) != 1 || byMember[0].ID != "team-acme" {
		t.Fatalf("by member = %+v, want Acme alone", byMember)
	}
	acme := byMember[0]
	if acme.Name != "Acme" || acme.Personal || len(acme.Members) != 2 {
		t.Errorf("Acme = %+v, want shared, two members", acme)
	}
	roles := map[string]string{}
	for _, mb := range acme.Members {
		roles[mb.Email] = mb.Role
	}
	if roles["ben@acme.example.com"] != "owner" || roles["cara@acme.example.com"] != "editor" {
		t.Errorf("members = %+v, want each address with its role", acme.Members)
	}

	_, byID := findTeams(t, s, as, "admin@test", m.ID)
	if len(byID) != 1 || byID[0].ID != m.ID || !byID[0].Personal {
		t.Errorf("by id = %+v, want the personal team", byID)
	}

	if _, none := findTeams(t, s, as, "admin@test", "nobody@acme.example.com"); len(none) != 0 {
		t.Errorf("an unknown address found %+v", none)
	}
}

// The link in an ask's email opens one team by id.
func TestASuperadminOpensOneTeamByID(t *testing.T) {
	s, as, ms, _ := teamsServer(t)
	c := issueCookie(t, s, as, "admin@test")

	w := do(t, s, http.MethodGet, "/api/admin/teams/team-acme", "", c)
	var got adminTeam
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Name != "Acme" || len(got.Members) != 2 {
		t.Fatalf("GET team = %d %s, want Acme with its members", w.Code, w.Body)
	}
	if w := do(t, s, http.MethodGet, "/api/admin/teams/no-such-team", "", c); w.Code != http.StatusNotFound {
		t.Errorf("an unknown team = %d, want 404", w.Code)
	}
	admin, _ := as.UserByEmail(context.Background(), "admin@test")
	rows, err := ms.ListAudit(store.AuditFilter{OwnerID: admin.ID, Action: auditActionAdminTeamsView, Limit: 5})
	if err != nil || len(rows) == 0 || rows[0].ObjectID == "" {
		t.Errorf("reading a team left no audit row naming it: %+v (%v)", rows, err)
	}
}

// Member addresses are cross-team, so everybody else gets the admin surface's bare 404.
func TestOnlyASuperadminCanReadTeams(t *testing.T) {
	s, as, _, users := teamsServer(t)
	for _, email := range []string{"ben@acme.example.com", "alice@test"} {
		if code, _ := findTeams(t, s, as, email, "Acme"); code != http.StatusNotFound {
			t.Errorf("%s searching teams = %d, want 404", email, code)
		}
		if w := do(t, s, http.MethodGet, "/api/admin/teams/"+users["ben@acme.example.com"].ID, "", issueCookie(t, s, as, email)); w.Code != http.StatusNotFound {
			t.Errorf("%s opening a team = %d, want 404", email, w.Code)
		}
	}
}

// The opened team carries the Google sign-in Remove SSO would drop.
func TestAnOpenedTeamShowsItsSSO(t *testing.T) {
	s, as, _, _ := teamsServer(t)
	ctx := context.Background()
	c := issueCookie(t, s, as, "admin@test")
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "team-acme", Provider: "google", HDDomain: "acme.example.com"}); err != nil {
		t.Fatalf("put sso: %v", err)
	}

	w := do(t, s, http.MethodGet, "/api/admin/teams/team-acme", "", c)
	var got adminTeam
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET team: %d %s", w.Code, w.Body)
	}
	if got.SSO == nil || got.SSO.Domain != "acme.example.com" {
		t.Fatalf("sso = %+v, want acme.example.com", got.SSO)
	}
}

func TestAdminTeamNamesTheSignOnProvider(t *testing.T) {
	s, as, _, _ := teamsServer(t)
	ctx := context.Background()
	c := issueCookie(t, s, as, "admin@test")
	org := auth.Organisation{ID: "org-acme", Name: "Acme Group"}
	if err := as.CreateOrganisation(ctx, org, "team-acme", "ben"); err != nil {
		t.Fatalf("create organisation: %v", err)
	}
	get := func() adminTeam {
		t.Helper()
		w := do(t, s, http.MethodGet, "/api/admin/teams/team-acme", "", c)
		var got adminTeam
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatalf("GET team: %d %s", w.Code, w.Body)
		}
		return got
	}
	for _, tc := range []struct{ stored, provider, name string }{
		{"", "google", "Google"},
		{"google", "google", "Google"},
		{"github", "github", "GitHub organisation"},
		// A provider this server no longer has a client for has no name of its own.
		{"oidc", "oidc", "identity provider"},
	} {
		if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "team-acme", Provider: tc.stored, HDDomain: "acme.example.com"}); err != nil {
			t.Fatalf("put team sso: %v", err)
		}
		if err := as.SaveOrganisationSSO(ctx, auth.SSOConnection{OrganisationID: org.ID, Provider: tc.stored, HDDomain: "group.example.com"}); err != nil {
			t.Fatalf("put organisation sso: %v", err)
		}
		got := get()
		if got.SSO == nil || got.Organisation == nil || got.Organisation.SSO == nil {
			t.Fatalf("%q: team %+v, want both connections", tc.stored, got)
		}
		for _, v := range []*adminTeamSSO{got.SSO, got.Organisation.SSO} {
			if v.Provider != tc.provider || v.ProviderName != tc.name {
				t.Errorf("stored %q: %+v, want %s %q", tc.stored, v, tc.provider, tc.name)
			}
		}
	}
}

func TestAdminSSONamesTheServersOwnProvider(t *testing.T) {
	s, _, _, _ := teamsServer(t)
	s.Auth.OIDC = fakeOIDC{}
	s.Auth.SAML = &samlProvider{name: "Acme SAML"}
	for stored, name := range map[string]string{"": "Google", auth.ProviderOIDC: "Okta", auth.ProviderSAML: "Acme SAML"} {
		if got := s.adminSSO(auth.SSOConnection{Provider: stored}); got.ProviderName != name || got.Provider == "" {
			t.Errorf("stored %q: %+v, want %q", stored, got, name)
		}
	}
}
