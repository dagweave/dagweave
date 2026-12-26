package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// installTokenName is what the team token the chart generates is called in the app.
const installTokenName = "chart install"

// SeedInstallTeam sets up a self-hosted install's first team from the chart, so
// automation can call the API without anyone opening a browser. teamID is the team
// that owns the install's own connector, or "" when there is none, which makes it
// the seeded admin's personal team. teamName replaces only the name that team was
// given by default, so a rename in the app sticks. token is added once as a team
// token with every scope; once it is revoked in the app it is not added again.
//
// An admin the chart names later, when ADMIN_EMAIL changes, is made an owner of the
// connector's team and defaults there, so they sign in to the install that runs
// and not an empty team of their own beside it.
func (s *Server) SeedInstallTeam(ctx context.Context, adminEmail, teamID, teamName, token string) error {
	if teamID == "" && teamName == "" && token == "" {
		return nil
	}
	if token != "" && (!strings.HasPrefix(token, auth.APITokenPrefix) || len(token) < len(auth.APITokenPrefix)+32) {
		return fmt.Errorf("TEAM_API_TOKEN must be %s followed by at least 32 characters", auth.APITokenPrefix)
	}
	teams, okTeams := s.teamStore()
	tokens, okTokens := s.apiTokenStore()
	if !okTeams || !okTokens {
		return errors.New("TEAM_NAME and TEAM_API_TOKEN need a store with teams and API tokens")
	}
	admin, err := s.Auth.Store.UserByEmail(ctx, adminEmail)
	if err != nil {
		return fmt.Errorf("TEAM_NAME and TEAM_API_TOKEN need ADMIN_EMAIL to name the team's owner: %w", err)
	}
	if err := auth.EnsurePersonalTeam(ctx, teams, admin); err != nil {
		return err
	}
	if teamID == "" {
		teamID = admin.ID
	}
	if teamID != admin.ID {
		if err := joinInstallTeam(ctx, teams, admin, teamID); err != nil {
			return err
		}
	} else if teamName != "" {
		team, err := teams.GetTeam(ctx, admin.ID)
		if err != nil {
			return err
		}
		if team.Name == auth.PersonalTeamName(admin.Email) {
			if err := teams.RenameTeam(ctx, admin.ID, teamName); err != nil {
				return err
			}
		}
	}
	if token == "" {
		return nil
	}
	existing, err := tokens.ListTeamTokens(ctx, teamID)
	if err != nil {
		return err
	}
	for _, t := range existing {
		if t.Name == installTokenName {
			return nil
		}
	}
	_, err = tokens.CreateAPIToken(ctx, auth.APIToken{
		Kind:      auth.APITokenKindTeam,
		CreatedBy: admin.ID,
		TeamID:    teamID,
		Name:      installTokenName,
		TokenHash: auth.HashToken(token),
		Scopes:    slices.Clone(apiScopeList),
		CreatedAt: time.Now(),
	})
	return err
}

// joinInstallTeam makes admin an owner of the install's team if they are not in it
// yet, keeping the role of one who already is, and starts their sessions there while
// their default is still their own team. A default switched to another team in the
// app sticks.
func joinInstallTeam(ctx context.Context, teams auth.TeamStore, admin auth.User, teamID string) error {
	_, err := teams.GetMembership(ctx, teamID, admin.ID)
	if errors.Is(err, auth.ErrMemberNotFound) {
		err = teams.AddMember(ctx, auth.TeamMember{TeamID: teamID, UserID: admin.ID, Role: auth.RoleOwner, CreatedAt: time.Now()})
	}
	if err != nil {
		return err
	}
	if admin.DefaultTeamID != nil && *admin.DefaultTeamID != admin.ID {
		return nil
	}
	return teams.SetDefaultTeam(ctx, admin.ID, teamID)
}
