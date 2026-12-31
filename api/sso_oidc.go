// What an OpenID Connect sign-in does that a Google one cannot: the groups ride
// on the token, so a verified, enforced connection fills its mapped dagweave
// groups at every sign-in, and somebody in a mapped group can get an account on a
// deployment with signup closed, because the team let that group in.
package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/dagweave/dagweave/auth"
)

// oidcClaimer is the provider half that returns the whole sign-in, groups included.
type oidcClaimer interface {
	loginClaims(ctx context.Context, code string) (oidcClaims, error)
}

// oidcRefresher reads the claims again from a refresh token, with no new sign-in.
type oidcRefresher interface {
	refreshClaims(ctx context.Context, refreshToken string) (oidcClaims, error)
}

// carriesGroups is a provider whose sign-in brings its groups along, so a team's mapping can be read off it.
func carriesGroups(provider string) bool {
	return provider == auth.ProviderOIDC || provider == auth.ProviderSAML
}

// claimGroups answers the directory question from the token, which already holds the answer.
type claimGroups []string

func (c claimGroups) GroupsFor(context.Context, string, string) ([]string, error) { return c, nil }

// oidcConnectionsFor is every verified, enforced connection in force for an address's domain that signs in through
// provider, which is OIDC or SAML. Another provider's groups say nothing about its mappings.
func (s *Server) oidcConnectionsFor(ctx context.Context, provider, email string) ([]auth.SSOConnection, error) {
	st, ok := s.ssoStore()
	at := strings.LastIndex(email, "@")
	if !ok || at < 0 || !carriesGroups(provider) {
		return nil, nil
	}
	inForce, err := st.SSOConnectionsInForceByDomain(ctx, email[at+1:])
	if err != nil {
		return nil, err
	}
	var out []auth.SSOConnection
	for _, c := range inForce {
		if c.Provider == provider && c.VerifiedAt != nil && c.Enforced {
			out = append(out, c)
		}
	}
	return out, nil
}

// ssoAdmits reports whether an OIDC or SAML sign-in carries a group that a team the address's domain signs in to has mapped.
func (s *Server) ssoAdmits(ctx context.Context, provider, email string, groups []string) (bool, error) {
	if len(groups) == 0 {
		return false, nil
	}
	conns, err := s.oidcConnectionsFor(ctx, provider, email)
	if err != nil {
		return false, err
	}
	return s.mappedGroupHit(ctx, conns, groups)
}

// mappedGroupHit reports whether any of groups is mapped, for one of conns, by a team it signs people in to.
func (s *Server) mappedGroupHit(ctx context.Context, conns []auth.SSOConnection, groups []string) (bool, error) {
	st, ok := s.Auth.Store.(auth.MappedGroupStore)
	if !ok {
		return false, nil
	}
	for _, c := range conns {
		teamIDs, err := s.ssoTeams(ctx, c)
		if err != nil {
			return false, err
		}
		for _, teamID := range teamIDs {
			mapped, err := auth.MappedGroups(ctx, st, c, teamID)
			if err != nil {
				return false, err
			}
			for _, g := range mapped {
				for _, name := range groups {
					if strings.ToLower(strings.TrimSpace(name)) == g.IDPGroupID {
						return true, nil
					}
				}
			}
		}
	}
	return false, nil
}

// keepRefreshToken stores the sign-in's refresh token on its session, but only
// for a team whose enforced OIDC connection owns the roster, which is the only
// case the recheck reads it.
func (s *Server) keepRefreshToken(ctx context.Context, sessionHash, email, refreshToken string) {
	if conns, err := s.oidcConnectionsFor(ctx, auth.ProviderOIDC, email); err != nil || len(conns) == 0 {
		return
	}
	s.storeRefreshToken(ctx, sessionHash, refreshToken)
}

func (s *Server) storeRefreshToken(ctx context.Context, sessionHash, refreshToken string) {
	keeper, ok := s.Auth.Store.(interface {
		SetSessionRefreshToken(context.Context, string, string) error
	})
	if !ok {
		return
	}
	if err := keeper.SetSessionRefreshToken(ctx, sessionHash, refreshToken); err != nil {
		log.Printf("sso: keeping the oidc refresh token: %v", err)
	}
}

// refreshOIDCGroups reads the session's groups again through its refresh token,
// keeping the new refresh token when the provider rotates it.
func (s *Server) refreshOIDCGroups(ctx context.Context, sessionHash, refreshToken string) ([]string, error) {
	p, ok := s.Auth.oidc().(oidcRefresher)
	if !ok {
		return nil, errors.New("the OIDC provider cannot refresh")
	}
	c, err := p.refreshClaims(ctx, refreshToken)
	if err != nil {
		return nil, err
	}
	if c.RefreshToken != "" && c.RefreshToken != refreshToken {
		s.storeRefreshToken(ctx, sessionHash, c.RefreshToken)
	}
	return c.Groups, nil
}

// syncOIDCGroups reconciles the signer-in's teams and groups against the claim. A
// failure is logged and the sign-in goes ahead, as the Google sync does.
func (s *Server) syncOIDCGroups(r *http.Request, provider string, u auth.User, groups []string) {
	conns, err := s.oidcConnectionsFor(r.Context(), provider, u.Email)
	if err != nil {
		log.Printf("sso: %s group sync for %s: reading the connections: %v", provider, u.ID, err)
		return
	}
	for _, c := range conns {
		s.syncSSOTeams(r, u, c, claimGroups(groups), c.HDDomain)
	}
}
