// The shared half of a social login: mint a state, check it against the cookie
// on the way back, exchange the code, link or create the account, issue a
// session. Everything provider-specific sits behind OAuthProvider and the
// provider name, which also picks the state cookie and the audit action. Adding
// a provider is a field on Auth, two routes and a constructor.
package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// oauthStateCookie is the stem; the provider name is appended so two flows open in two tabs cannot overwrite each other.
const oauthStateCookie = "dagweave_oauth_state"

// The __Host- prefix is here for the reason the session cookie has it: a sibling subdomain that can plant the state can pin the callback's check.
func (s *Server) oauthStateCookieName(provider string) string {
	name := oauthStateCookie + "_" + provider
	if s.Auth.SecureCookie {
		return hostPrefix + name
	}
	return name
}

// OAuthProvider is the seam over one provider's side of the login: build the
// authorize URL, and turn a returned code into an identity. A real
// implementation wraps golang.org/x/oauth2; tests supply a fake so the state
// checking, account linking and session issue are covered without a network call.
type OAuthProvider interface {
	AuthCodeURL(state string) string
	Identity(ctx context.Context, code string) (providerUserID, email string, err error)
}

// oauthProvider returns the provider wired under a name, or nil when that login is not configured here.
func (s *Server) oauthProvider(provider string) OAuthProvider {
	switch provider {
	case auth.ProviderGitHub:
		return s.Auth.GitHub
	case auth.ProviderGoogle:
		return s.Auth.Google
	case auth.ProviderOIDC:
		return s.Auth.oidc()
	case auth.ProviderSAML:
		return s.Auth.saml()
	}
	return nil
}

// The constants stay per provider, so a typo is still a compile error at the point that matters.
func auditActionOAuth(provider string) string {
	switch provider {
	case auth.ProviderGoogle:
		return auditActionOAuthGoogle
	case auth.ProviderOIDC:
		return auditActionOAuthOIDC
	case auth.ProviderSAML:
		return auditActionOAuthSAML
	}
	return auditActionOAuthGitHub
}

// errNoAccount is the refusal a browser lands on, so it says where to ask for an account.
var errNoAccount = errors.New("There's no account for this email. Ask an admin of this dagweave for an invite.")

// randomState returns an unguessable URL-safe state token.
func randomState() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Server) oauthStateCookieFor(provider, state string) *http.Cookie {
	return &http.Cookie{
		Name:     s.oauthStateCookieName(provider),
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.Auth.SecureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   600, // ten minutes to complete the round trip
	}
}

func (s *Server) clearOAuthStateCookie(provider string) *http.Cookie {
	c := s.oauthStateCookieFor(provider, "")
	c.MaxAge = -1
	return c
}

// oauthLogin starts the dance: mint a state, remember it in a cookie, and redirect to the provider.
func (s *Server) oauthLogin(provider string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.oauthProvider(provider)
		if p == nil {
			writeSignInError(w, r, http.StatusNotFound, errors.New("This sign-in option isn't set up here."))
			return
		}
		state, err := randomState()
		if err != nil {
			writeSignInError(w, r, http.StatusInternalServerError, err)
			return
		}
		http.SetCookie(w, s.oauthStateCookieFor(provider, state))
		// An invite page's button carries its token, so the callback can land back on that invite.
		invite := s.oauthInviteCookieFor("")
		if token := r.URL.Query().Get("invite"); token != "" && len(token) <= 256 {
			invite = s.oauthInviteCookieFor(token)
		}
		http.SetCookie(w, invite)
		http.SetCookie(w, s.oauthDeviceCookieFor(normalizeUserCode(r.URL.Query().Get("device"))))
		http.SetCookie(w, s.oauthNextCookieFor(sameOriginPath(r.URL.Query().Get("next"))))
		// A team's GitHub org asks GitHub to read membership; a personal sign-in never does.
		if org := auth.NormalizeDomain(r.URL.Query().Get("org")); provider == auth.ProviderGitHub && org != "" {
			op, isOrg := p.(githubOrgProvider)
			if !isOrg || !githubOrgPattern.MatchString(org) {
				writeSignInError(w, r, http.StatusBadRequest, errSSOOrgInvalid)
				return
			}
			http.SetCookie(w, s.oauthOrgCookieFor(org))
			http.Redirect(w, r, op.OrgAuthCodeURL(state), http.StatusFound)
			return
		}
		http.SetCookie(w, s.oauthOrgCookieFor(""))
		http.Redirect(w, r, p.AuthCodeURL(state), http.StatusFound)
	}
}

// oauthNextCookie holds the page the person was on across the provider round trip, as the
// password form keeps it by refreshing in place. A signed-out /admin?team=<id> comes back to the same page.
const oauthNextCookie = "dagweave_oauth_next"

func (s *Server) oauthNextCookieName() string {
	if s.Auth.SecureCookie {
		return hostPrefix + oauthNextCookie
	}
	return oauthNextCookie
}

// oauthNextCookieFor carries path for ten minutes, or clears the cookie when path is empty.
func (s *Server) oauthNextCookieFor(path string) *http.Cookie {
	c := s.oauthStateCookieFor("", url.QueryEscape(path))
	c.Name = s.oauthNextCookieName()
	if path == "" {
		c.MaxAge = -1
	}
	return c
}

// sameOriginPath returns p when it is a path on this site and "" otherwise, so the callback
// cannot be made to send somebody to another origin.
func sameOriginPath(p string) string {
	if len(p) < 2 || len(p) > 512 || p[0] != '/' || p[1] == '/' || p[1] == '\\' || strings.ContainsAny(p, "\r\n") {
		return ""
	}
	return p
}

// oauthInviteCookie holds an invite token across the provider round trip.
const oauthInviteCookie = "dagweave_oauth_invite"

func (s *Server) oauthInviteCookieName() string {
	if s.Auth.SecureCookie {
		return hostPrefix + oauthInviteCookie
	}
	return oauthInviteCookie
}

// oauthInviteCookieFor carries token for ten minutes, or clears the cookie when token is empty.
func (s *Server) oauthInviteCookieFor(token string) *http.Cookie {
	c := s.oauthStateCookieFor("", token)
	c.Name = s.oauthInviteCookieName()
	if token == "" {
		c.MaxAge = -1
	}
	return c
}

// invitedAddress reports whether token is a pending invite for email. The provider
// has already proved email is the caller's, so closed signup lets that address make
// its account here, the way the invite page's own form does.
func (s *Server) invitedAddress(r *http.Request, token, email string) (bool, error) {
	is, ok := s.inviteStore()
	if token == "" || !ok {
		return false, nil
	}
	inv, err := is.InviteByHash(r.Context(), auth.HashToken(token))
	if failedToAsk(err, auth.ErrInviteNotFound, authz.ErrUndefinedRole) {
		return false, err
	}
	return err == nil && auth.NormalizeEmail(inv.Email) == auth.NormalizeEmail(email), nil
}

// oauthCallback finishes it: check the state against the cookie, exchange the
// code, link or create the account, issue a session, send the browser back.
func (s *Server) oauthCallback(provider string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A GitHub App has one redirect URI, so an install that asks for authorization lands here too; the claim page takes it.
		if provider == auth.ProviderGitHub && r.URL.Query().Get("installation_id") != "" {
			http.Redirect(w, r, "/github/setup?"+r.URL.RawQuery, http.StatusFound)
			return
		}
		p := s.oauthProvider(provider)
		if p == nil {
			writeSignInError(w, r, http.StatusNotFound, errors.New("This sign-in option isn't set up here."))
			return
		}
		c, err := r.Cookie(s.oauthStateCookieName(provider))
		state := r.URL.Query().Get("state")
		if err != nil || c.Value == "" || state == "" || c.Value != state {
			writeSignInError(w, r, http.StatusBadRequest, errors.New("That sign-in didn't go through. Go back and sign in again."))
			return
		}
		http.SetCookie(w, s.clearOAuthStateCookie(provider))

		code := r.URL.Query().Get("code")
		if code == "" {
			writeSignInError(w, r, http.StatusBadRequest, errors.New("That sign-in didn't go through. Go back and sign in again."))
			return
		}
		invite := ""
		if c, err := r.Cookie(s.oauthInviteCookieName()); err == nil {
			invite = c.Value
			http.SetCookie(w, s.oauthInviteCookieFor(""))
		}
		device := ""
		if c, err := r.Cookie(s.oauthDeviceCookieName()); err == nil {
			device = c.Value
			http.SetCookie(w, s.oauthDeviceCookieFor(""))
		}
		afterSignIn := ""
		if c, err := r.Cookie(s.oauthNextCookieName()); err == nil {
			afterSignIn, _ = url.QueryUnescape(c.Value)
			afterSignIn = sameOriginPath(afterSignIn)
			http.SetCookie(w, s.oauthNextCookieFor(""))
		}
		githubOrg := ""
		if c, err := r.Cookie(s.oauthOrgCookieName()); err == nil && provider == auth.ProviderGitHub {
			githubOrg = c.Value
			http.SetCookie(w, s.oauthOrgCookieFor(""))
		}
		var providerUserID, email string
		// The Workspace domain Google reports on this sign-in, empty for a personal account.
		var hd string
		// Only an OpenID Connect or SAML provider carries groups on the sign-in itself, and so does a GitHub org's teams.
		var groups []string
		var refreshToken string
		// The connections in force for that GitHub organisation, all of which one sign-in satisfies.
		var orgConns []auth.SSOConnection
		if githubOrg != "" {
			var oc githubOrgClaims
			var status int
			oc, orgConns, status, err = s.githubOrgSignIn(r.Context(), p, code, githubOrg)
			if err != nil {
				writeSignInError(w, r, status, err)
				return
			}
			if !oc.Member {
				s.auditEvent(r, store.GlobalOwner, "", auth.NormalizeEmail(oc.Email), auditActionOAuth(provider),
					store.AuditOutcomeFailure, "", "", map[string]string{"reason": "not_org_member"})
				writeSignInError(w, r, http.StatusForbidden, errNotOrgMember(githubOrg))
				return
			}
			providerUserID, email, groups = oc.Sub, oc.Email, oc.Teams
		} else if cp, ok := p.(oidcClaimer); ok {
			var c oidcClaims
			c, err = cp.loginClaims(r.Context(), code)
			providerUserID, email, groups, refreshToken = c.Sub, c.Email, c.Groups, c.RefreshToken
		} else if g, ok := p.(googleSignIner); ok {
			providerUserID, email, hd, err = g.signIn(r.Context(), code)
		} else {
			providerUserID, email, err = p.Identity(r.Context(), code)
		}
		if err != nil {
			writeSignInError(w, r, http.StatusBadGateway, err)
			return
		}
		invited, err := s.invitedAddress(r, invite, email)
		if err != nil {
			writeSignInError(w, r, http.StatusServiceUnavailable, signInUnavailable("oauth: reading the invite", err))
			return
		}
		admitted, err := s.ssoAdmits(r.Context(), provider, email, groups)
		if err != nil {
			writeSignInError(w, r, http.StatusServiceUnavailable, signInUnavailable("oauth: reading the team's group mapping", err))
			return
		}
		var enforcedOrgConns []auth.SSOConnection
		for _, c := range orgConns {
			if c.Enforced {
				enforcedOrgConns = append(enforcedOrgConns, c)
			}
		}
		// The team lets in whoever sits in a team it mapped, as it does for an OpenID Connect group.
		if !admitted {
			if admitted, err = s.mappedGroupHit(r.Context(), enforcedOrgConns, groups); err != nil {
				writeSignInError(w, r, http.StatusServiceUnavailable, signInUnavailable("oauth: reading the team's group mapping", err))
				return
			}
		}
		var u auth.User
		var created bool
		if s.Auth.SignupClosed && !invited && !admitted {
			u, err = auth.LinkOAuthUser(r.Context(), s.Auth.Store, provider, providerUserID, email)
		} else {
			u, created, err = auth.LinkOrCreateOAuthUser(r.Context(), s.Auth.Store, provider, providerUserID, email)
		}
		// Before the refusals, because they refuse a request and not an account: the
		// row is already written by the time any of them fires. The provider action
		// below is recorded on every sign-in and so cannot say which one was a signup.
		if created {
			s.recordAccountCreated(r, u, provider)
		}
		// The unconfirmed address is the caller's to fix, and no retry of ours will help them.
		if errors.Is(err, auth.ErrOAuthEmailUnverified) {
			writeSignInError(w, r, http.StatusBadRequest, err)
			return
		}
		// Signup is closed and nobody let this address in, so there is nothing to sign into.
		if errors.Is(err, auth.ErrNoAccount) {
			s.auditEvent(r, store.GlobalOwner, "", auth.NormalizeEmail(email), auditActionOAuth(provider),
				store.AuditOutcomeFailure, "", "", map[string]string{"reason": "no_account"})
			s.tellDeviceNoAccount(device)
			writeSignInError(w, r, http.StatusForbidden, errNoAccount)
			return
		}
		// The only other sentinel this can carry is ErrUserNotFound off a row the link step has already read.
		if err != nil {
			writeSignInError(w, r, http.StatusInternalServerError, err)
			return
		}
		// The same row the password signup mints, ahead of the refusals below because the account already exists.
		if ts, ok := s.teamStore(); s.TeamsEnabled && ok {
			if err := auth.EnsurePersonalTeam(r.Context(), ts, u); err != nil {
				writeSignInError(w, r, http.StatusInternalServerError, err)
				return
			}
		}
		// An enforced team has one way in, and any other provider is refused.
		conn, on, err := s.ssoEnforcedFor(r.Context(), u)
		if err != nil {
			writeSignInError(w, r, http.StatusServiceUnavailable, signInUnavailable("oauth: reading the team's sign-in rule", err))
			return
		}
		// A GitHub org's people have one way in too: through the org, which is the only sign-in that checked.
		if on && (conn.Provider != provider || (conn.Provider == auth.ProviderGitHub && (len(orgConns) == 0 || orgConns[0].HDDomain != conn.HDDomain))) {
			s.auditEvent(r, u.ID, u.ID, u.Email, auditActionOAuth(provider),
				store.AuditOutcomeFailure, "", "", map[string]string{"reason": "sso_enforced"})
			writeSignInError(w, r, http.StatusForbidden, s.ssoEnforcedError(conn))
			return
		}
		// An address on the domain is not enough: a personal Google account can be registered with one.
		if on && conn.Provider == auth.ProviderGoogle && auth.NormalizeDomain(hd) != conn.HDDomain {
			s.auditEvent(r, u.ID, u.ID, u.Email, auditActionOAuth(provider),
				store.AuditOutcomeFailure, "", "", map[string]string{"reason": "wrong_workspace_domain"})
			writeSignInError(w, r, http.StatusForbidden, fmt.Errorf("Your team signs in with Google Workspace accounts on %s. Sign in with your company Google Workspace account instead.", conn.HDDomain))
			return
		}
		if carriesGroups(provider) {
			s.syncOIDCGroups(r, provider, u, groups)
		}
		for _, c := range enforcedOrgConns {
			s.syncSSOTeams(r, u, c, claimGroups(groups), c.HDDomain)
		}
		// After the syncs, which may be what makes them a member.
		s.recordSSOLogin(r.Context(), provider, u, hd, orgConns)
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionOAuth(provider), store.AuditOutcomeSuccess, "", "", nil)
		// A social login issues a session directly and does not step up to TOTP,
		// even for somebody who has one enrolled: the provider ran its own second
		// factor and this path never sees a password. Deferred, as it was for GitHub.
		token, err := s.Auth.Sessions.IssueVia(r.Context(), u.ID, provider)
		if err != nil {
			writeSignInError(w, r, http.StatusInternalServerError, err)
			return
		}
		if refreshToken != "" {
			s.keepRefreshToken(r.Context(), auth.HashToken(token), u.Email, refreshToken)
		}
		http.SetCookie(w, s.sessionCookieFor(token))
		next := "/"
		if invite != "" {
			next = "/invite?token=" + url.QueryEscape(invite)
		} else if device != "" {
			next = "/device?code=" + url.QueryEscape(device)
		} else if afterSignIn != "" {
			next = afterSignIn
		}
		http.Redirect(w, r, next, http.StatusFound)
	}
}
