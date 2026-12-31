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
// returns the identity, the team slugs, and the connections in force for the org. The
// status is the one to refuse with when the error is not nil.
func (s *Server) githubOrgSignIn(ctx context.Context, p OAuthProvider, code, org string) (githubOrgClaims, []auth.SSOConnection, int, error) {
	st, ok := s.ssoStore()
	op, isOrg := p.(githubOrgProvider)
	if !ok || !isOrg {
		return githubOrgClaims{}, nil, http.StatusForbidden, errSSOOrgOff(org)
	}
	inForce, err := st.SSOConnectionsInForceByDomain(ctx, org)
	if err != nil {
		return githubOrgClaims{}, nil, http.StatusServiceUnavailable, signInUnavailable("oauth: reading the organisation's connection", err)
	}
	var conns []auth.SSOConnection
	for _, c := range inForce {
		if c.Provider == auth.ProviderGitHub && c.VerifiedAt != nil {
			conns = append(conns, c)
		}
	}
	if len(conns) == 0 {
		return githubOrgClaims{}, nil, http.StatusForbidden, errSSOOrgOff(org)
	}
	c, err := op.orgClaims(ctx, code, org, false)
	if err != nil {
		return c, nil, http.StatusBadGateway, err
	}
	return c, conns, http.StatusOK, nil
}

func errSSOOrgOff(org string) error {
	return fmt.Errorf("Signing in through the %s GitHub organisation isn't set up here.", org)
}

// errNotOrgMember is what somebody sees when GitHub does not count them in the org.
func errNotOrgMember(org string) error {
	return fmt.Errorf("You aren't an active member of the %s GitHub organisation, so you can't sign in through it.", org)
}

// githubTeamBinds reports whether a GitHub connection has put u in one of its mapped teams, for putSSOEnforced.
func (s *Server) githubTeamBinds(ctx context.Context, u auth.User, c auth.SSOConnection) (bool, error) {
	if c.Provider != auth.ProviderGitHub {
		return false, nil
	}
	return s.ssoBinds(ctx, u, c)
}
