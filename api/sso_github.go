// GitHub as a team's identity provider: the team names a GitHub organisation,
// and its members sign in through it. The org is the whole proof. An address
// domain cannot be, because GitHub members sign in from whatever address they
// like. The connection's domain column holds the org login, which has no dot and
// so never collides with a Workspace domain. GitHub teams in the org play the
// part Workspace groups do: an admin maps a team slug to a dagweave group.
package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"

	"github.com/dagweave/dagweave/auth"
)

// A GitHub login: letters, digits and single hyphens, no leading hyphen, 39 at most. Lowercased by NormalizeDomain before it gets here.
var githubOrgPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,37}[a-z0-9])?$`)

// errSSOOrgInvalid refuses a connection that is not the name of a GitHub organisation.
var errSSOOrgInvalid = errors.New("Enter the name of your GitHub organisation, like acme.")

// errSSOSubjectGitHub refuses a directory account on a connection whose teams come on the sign-in.
var errSSOSubjectGitHub = errors.New("A GitHub connection reads its teams from the sign-in, so it has no admin email.")

// oauthOrgCookie holds the organisation a GitHub sign-in is for across the round trip.
const oauthOrgCookie = "dagweave_oauth_github_org"

func (s *Server) oauthOrgCookieName() string {
	if s.Auth.SecureCookie {
		return hostPrefix + oauthOrgCookie
	}
	return oauthOrgCookie
}

// oauthOrgCookieFor carries org for ten minutes, or clears the cookie when org is empty.
func (s *Server) oauthOrgCookieFor(org string) *http.Cookie {
	c := s.oauthStateCookieFor("", org)
	c.Name = s.oauthOrgCookieName()
	if org == "" {
		c.MaxAge = -1
	}
	return c
}

// githubOrgOn reports whether this server's GitHub client can answer for an organisation.
func (s *Server) githubOrgOn() bool {
	if s.Auth == nil {
		return false
	}
	_, ok := s.Auth.GitHub.(githubOrgProvider)
	return ok
}

// githubOrgSignIn is the GitHub callback for somebody who came through org. It
// returns the identity, the team slugs, and the connection that owns the org. The
// status is the one to refuse with when the error is not nil.
func (s *Server) githubOrgSignIn(ctx context.Context, p OAuthProvider, code, org string) (githubOrgClaims, auth.SSOConnection, int, error) {
	st, ok := s.ssoStore()
	op, isOrg := p.(githubOrgProvider)
	if !ok || !isOrg {
		return githubOrgClaims{}, auth.SSOConnection{}, http.StatusForbidden, errSSOOrgOff(org)
	}
	conn, err := st.SSOConnectionByDomain(ctx, org)
	if errors.Is(err, auth.ErrSSONotConfigured) || (err == nil && (conn.Provider != auth.ProviderGitHub || conn.VerifiedAt == nil)) {
		return githubOrgClaims{}, conn, http.StatusForbidden, errSSOOrgOff(org)
	}
	if err != nil {
		return githubOrgClaims{}, conn, http.StatusServiceUnavailable, signInUnavailable("oauth: reading the organisation's connection", err)
	}
	c, err := op.orgClaims(ctx, code, org, false)
	if err != nil {
		return c, conn, http.StatusBadGateway, err
	}
	return c, conn, http.StatusOK, nil
}

func errSSOOrgOff(org string) error {
	return fmt.Errorf("Signing in through the %s GitHub organisation isn't set up here.", org)
}

// errNotOrgMember is what somebody sees when GitHub does not count them in the org.
func errNotOrgMember(org string) error {
	return fmt.Errorf("You aren't an active member of the %s GitHub organisation, so you can't sign in through it.", org)
}

// githubTeamBinds reports whether an enforced GitHub connection has put u in one of its mapped teams, which is the proof an
// organisation connection has that this person is the org's to manage. Sign-in is the only thing that fills those groups.
func (s *Server) githubTeamBinds(ctx context.Context, u auth.User, c auth.SSOConnection) (bool, error) {
	if c.Provider != auth.ProviderGitHub {
		return false, nil
	}
	sync, ok := s.Auth.Store.(auth.SyncStore)
	if !ok {
		return false, nil
	}
	held, err := sync.GroupIDsForUser(ctx, c.TeamID, u.ID)
	if err != nil || len(held) == 0 {
		return false, err
	}
	groups, err := sync.ListGroups(ctx, c.TeamID)
	if err != nil {
		return false, err
	}
	for _, g := range groups {
		if g.Source != auth.GroupSourceIDP || g.IDPGroupID == "" {
			continue
		}
		for _, id := range held {
			if id == g.ID {
				return true, nil
			}
		}
	}
	return false, nil
}

// syncGitHubOrgTeams reconciles the signer-in's team and groups against their GitHub teams. A
// failure is logged and the sign-in goes ahead, as the OpenID Connect sync does.
func (s *Server) syncGitHubOrgTeams(r *http.Request, u auth.User, c auth.SSOConnection, teams []string) {
	ctx := r.Context()
	sync, ok := s.Auth.Store.(auth.SyncStore)
	if !ok {
		return
	}
	res, err := auth.SyncMembership(ctx, roleSyncStore{sync, s}, claimGroups(teams), c, c.TeamID, u.ID, c.HDDomain, u.Email, s.revokeFor(r))
	if err != nil {
		log.Printf("sso: github team sync for %s in %s: %v", u.ID, c.TeamID, err)
	}
	if res.Removed {
		s.auditSyncRemoval(r, c.TeamID, u.ID)
	}
}
