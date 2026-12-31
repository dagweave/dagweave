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

// oidcConnectionFor is the enforced, verified OIDC or SAML connection an address's domain belongs to, if any.
func (s *Server) oidcConnectionFor(ctx context.Context, email string) (auth.SSOConnection, bool, error) {
	st, ok := s.ssoStore()
	at := strings.LastIndex(email, "@")
	if !ok || at < 0 {
		return auth.SSOConnection{}, false, nil
	}
	c, err := st.SSOConnectionByDomain(ctx, email[at+1:])
	if errors.Is(err, auth.ErrSSONotConfigured) {
		return auth.SSOConnection{}, false, nil
	}
	if err != nil {
		return auth.SSOConnection{}, false, err
	}
	return c, carriesGroups(c.Provider) && c.VerifiedAt != nil && c.Enforced, nil
}

// ssoAdmits reports whether an OIDC or SAML sign-in carries a group the address's team has mapped.
func (s *Server) ssoAdmits(ctx context.Context, provider, email string, groups []string) (bool, error) {
	if !carriesGroups(provider) || email == "" || len(groups) == 0 {
		return false, nil
	}
	conn, ok, err := s.oidcConnectionFor(ctx, email)
	// Only the team's own provider speaks for its groups; the other one is refused at enforcement anyway.
	if err != nil || !ok || conn.Provider != provider {
		return false, err
	}
	return s.mappedGroupHit(ctx, conn.TeamID, groups)
}

// mappedGroupHit reports whether any of groups is one the team has mapped to a dagweave group.
func (s *Server) mappedGroupHit(ctx context.Context, teamID string, groups []string) (bool, error) {
	sync, ok := s.Auth.Store.(auth.SyncStore)
	if !ok {
		return false, nil
	}
	mapped, err := sync.ListGroups(ctx, teamID)
	if err != nil {
		return false, err
	}
	for _, g := range mapped {
		if g.Source != auth.GroupSourceIDP || g.IDPGroupID == "" {
			continue
		}
		for _, name := range groups {
			if strings.ToLower(strings.TrimSpace(name)) == g.IDPGroupID {
				return true, nil
			}
		}
	}
	return false, nil
}

// keepRefreshToken stores the sign-in's refresh token on its session, but only
// for a team whose enforced OIDC connection owns the roster, which is the only
// case the recheck reads it.
func (s *Server) keepRefreshToken(ctx context.Context, sessionHash, email, refreshToken string) {
	if _, ok, err := s.oidcConnectionFor(ctx, email); err != nil || !ok {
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

// syncOIDCGroups reconciles the signer-in's team and groups against the claim. A
// failure is logged and the sign-in goes ahead, as the Google sync does, so a
// store blip does not lock a company out.
func (s *Server) syncOIDCGroups(r *http.Request, u auth.User, groups []string) {
	ctx := r.Context()
	conn, ok, err := s.oidcConnectionFor(ctx, u.Email)
	if err != nil {
		log.Printf("sso: oidc group sync for %s: reading the connection: %v", u.ID, err)
		return
	}
	sync, isSync := s.Auth.Store.(auth.SyncStore)
	if !ok || !isSync {
		return
	}
	res, err := auth.SyncMembership(ctx, roleSyncStore{sync, s}, claimGroups(groups), conn, conn.TeamID, u.ID, conn.HDDomain, u.Email, s.revokeFor(r))
	if err != nil {
		log.Printf("sso: oidc group sync for %s in %s: %v", u.ID, conn.TeamID, err)
	}
	if res.Removed {
		s.auditSyncRemoval(r, conn.TeamID, u.ID)
	}
}
