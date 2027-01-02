package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/time/rate"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/mailer"
	"github.com/dagweave/dagweave/store"
)

// sessionCookie is the name of the cookie carrying the opaque session token. The
// token itself is never returned in a response body.
const sessionCookie = "dagweave_session"

// hostPrefix is RFC 6265bis's __Host- marker. A cookie wearing it is one the
// browser will only accept from a Secure, path-/, Domain-less Set-Cookie, which
// stops a document on a sibling subdomain writing a Domain= cookie of the same
// name that the server then cannot tell from the real one.
const hostPrefix = "__Host-"

// sessionCookieName is the session cookie's name for this deployment: prefixed
// whenever the cookie is Secure, bare on the http dev path where a browser would
// reject the prefixed form outright. Read and write both go through here, so the
// two never disagree. Flipping COOKIE_SECURE renames the cookie and therefore
// ends every live session once.
func (s *Server) sessionCookieName() string {
	if s.Auth.SecureCookie {
		return hostPrefix + sessionCookie
	}
	return sessionCookie
}

// cookieMaxAge keeps the login cookie alive as long as the session itself.
const cookieMaxAge = int(auth.DefaultSessionTTL / 1e9) // seconds

// minPasswordLen is the minimum accepted password length at signup.
const minPasswordLen = 8

// maxEmailLen is RFC 5321's cap on a forward path. Login accepts the address
// before anything has validated its shape and then hands it to the failed-login
// audit record, so without this a 1 MiB string out of the request body becomes a
// 1 MiB row, over and over, from an unauthenticated caller.
const maxEmailLen = 254

// errUnauthorized is the generic 401 body. Login failures reuse it so a caller
// cannot tell an unknown email from a wrong password.
var errUnauthorized = errors.New("unauthorized")

// errSignInUnavailable is the 503 body when the store couldn't say who the caller is. The cause goes to the log.
var errSignInUnavailable = errors.New("sign-in isn't working on our side right now. Try again in a minute")

// failedToAsk is true for any error other than the misses named: the store was never
// reached, so no refusal can be read off it.
func failedToAsk(err error, misses ...error) bool {
	if err == nil {
		return false
	}
	for _, miss := range misses {
		if errors.Is(err, miss) {
			return false
		}
	}
	return true
}

// signInUnavailable logs why the caller couldn't be identified and returns the body they get instead.
func signInUnavailable(where string, err error) error {
	log.Printf("503: %s: %v", where, err)
	return errSignInUnavailable
}

// Auth bundles the session service and user store the API needs when auth is
// enabled, plus the cookie hardening flag. It is nil when AUTH_ENABLED is unset,
// in which case no auth routes are registered and no request is gated.
type Auth struct {
	Sessions *auth.Sessions
	Store    auth.Store
	// SecureCookie sets the Secure flag on the session cookie. True in
	// production (HTTPS); allowed false for local http dev where a Secure cookie
	// would not round-trip.
	SecureCookie bool
	// SignupClosed leaves POST /api/auth/signup unmounted and stops a social
	// sign-in minting an account, so the only ways in are a superadmin letting an
	// address in and a team invite. The zero value is open signup.
	SignupClosed bool
	// GitHub, when set, enables "Sign in with GitHub". Nil leaves the GitHub
	// OAuth routes unregistered.
	GitHub OAuthProvider
	// Google, when set, enables Google sign-in and is the client a team's SSO
	// connection runs through. Nil leaves both routes unregistered.
	Google OAuthProvider
	// OIDC, when set, enables sign-in through the operator's own OpenID Connect
	// provider, and is the client a team's OIDC connection runs through.
	OIDC OAuthProvider
	// InstanceOIDC is where the in-app setup page keeps its client. The provider it builds
	// goes live without a restart (see oidc()); OIDC, when set from the environment, wins.
	InstanceOIDC auth.InstanceOIDCStore
	// InstanceAdminEmail is the seeded first account, which can open the setup page as well
	// as the ADMIN_EMAILS superadmins, since the chart sets only this one.
	InstanceAdminEmail string
	oidcMu             sync.RWMutex
	oidcLive           OAuthProvider
	oidcLiveErr        error
	// SAML, when set, enables sign-in through the operator's own SAML 2.0
	// identity provider, and is the client a team's SAML connection runs through.
	SAML OAuthProvider
	// bootMu guards the providers named in the environment that go live once their identity provider answers.
	bootMu   sync.RWMutex
	envOIDC  bootProvider
	samlBoot bootProvider
	// EmailVerification turns on the onboarding verification gate and flows
	// (EMAIL_VERIFICATION_ENABLED). Off by default, in which case signup never
	// sends a verification email, /api/auth/me reports emailVerified as-is (true
	// is never required), and the workflow gate is a no-op. When on, Tokens, Mailer
	// and BaseURL must all be set (main wires them together).
	EmailVerification bool
	// Tokens is the verification/reset token store. It is the same concrete auth
	// store as Store, type-asserted to the optional VerificationStore seam.
	Tokens auth.VerificationStore
	// Mailer sends the verification and reset links. Defaults to the console
	// mailer (logs the link) so dev works with no provider.
	Mailer mailer.Mailer
	// BaseURL is the app origin used to build the emailed links, e.g.
	// https://your-server.dagweave.com. Empty falls back to the request's own origin.
	BaseURL string
	// AdminEmails is the set of superadmin emails (normalised, lowercased) read at
	// startup from ADMIN_EMAILS. A logged-in user whose verified email is in this
	// set may reach the cross-team admin surface; everyone else is treated as if
	// the surface does not exist (404). Empty (the default) means there are no
	// superadmins and the admin routes always 404. There is no DB column.
	AdminEmails map[string]bool
	// OperatorEmail is where notices for whoever runs the deployment go, such as a
	// team asking for more than its limits allow (OPERATOR_EMAIL). Empty sends them to
	// every AdminEmails address instead, so a self-hosted deployment with only that set
	// still hears about an ask.
	OperatorEmail string
	// MFA turns on opt-in app-based two-factor auth (MFA_ENABLED). Off by default,
	// in which case the enroll/confirm/disable routes are unregistered, login never
	// branches into a step-up, and /api/auth/me reports mfaEnabled as-is. When on,
	// MFAStore must be set (main wires the same concrete auth store through the
	// MFAStore seam). Only password login is covered.
	MFA bool
	// MFAStore holds the TOTP factor + recovery codes + pending step-up tokens. It
	// is the same concrete auth store as Store, type-asserted to the optional
	// MFAStore seam.
	MFAStore auth.MFAStore
	// Issuer is the label an authenticator app shows for the account (the otpauth://
	// issuer). Defaults to "dagweave" when empty.
	Issuer string
	// WebAuthn is the configured Relying Party for passkey (WebAuthn) MFA.
	// Non-nil only when MFA is on and the RP config (WEBAUTHN_RP_ID +
	// WEBAUTHN_RP_ORIGINS, or a dev default derived from the base-URL/origins
	// wiring) resolves. When nil the passkey routes are inert (a clear 404) even
	// with MFA_ENABLED on, and main logs a warning. Passkeys are a second factor
	// reusing the TOTP step-up flow; passwordless-primary login is not supported.
	WebAuthn *webauthn.WebAuthn
}

// oidc is the OpenID Connect provider now answering sign-ins: the environment's, else the one an instance admin set up.
func (a *Auth) oidc() OAuthProvider {
	if a.OIDC != nil {
		return a.OIDC
	}
	a.bootMu.RLock()
	env := a.envOIDC
	a.bootMu.RUnlock()
	if env.wanted {
		return env.p
	}
	a.oidcMu.RLock()
	defer a.oidcMu.RUnlock()
	return a.oidcLive
}

func (a *Auth) setLiveOIDC(p OAuthProvider) {
	a.oidcMu.Lock()
	a.oidcLive = p
	a.oidcLiveErr = nil
	a.oidcMu.Unlock()
}

// oidcFromEnv reports whether OIDC_ISSUER names the provider, answering or not, which wins over the setup page.
func (a *Auth) oidcFromEnv() bool {
	if a.OIDC != nil {
		return true
	}
	a.bootMu.RLock()
	defer a.bootMu.RUnlock()
	return a.envOIDC.wanted
}

// saml is the SAML provider now answering sign-ins, nil while its identity provider has not answered.
func (a *Auth) saml() OAuthProvider {
	if a.SAML != nil {
		return a.SAML
	}
	a.bootMu.RLock()
	defer a.bootMu.RUnlock()
	return a.samlBoot.p
}

// samlWanted reports whether SAML is set up, so its routes mount while its identity provider is still being reached.
func (a *Auth) samlWanted() bool {
	if a.SAML != nil {
		return true
	}
	a.bootMu.RLock()
	defer a.bootMu.RUnlock()
	return a.samlBoot.wanted
}

// isInstanceAdmin is who may open the setup page: a superadmin, or the verified account the install seeded.
func (s *Server) isInstanceAdmin(u auth.User) bool {
	if s.isSuperadmin(u) {
		return true
	}
	return s.Auth != nil && s.Auth.InstanceAdminEmail != "" && u.EmailVerified &&
		auth.NormalizeEmail(u.Email) == auth.NormalizeEmail(s.Auth.InstanceAdminEmail)
}

// requireInstanceAdmin answers a bare 404 to anyone else, as requireSuperadmin does.
func (s *Server) requireInstanceAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok, err := s.currentUser(r)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, signInUnavailable("resolving the session", err))
			return
		}
		if !ok || !s.isInstanceAdmin(u) {
			http.NotFound(w, r)
			return
		}
		next(w, r.WithContext(contextWithUser(r.Context(), u)))
	}
}

// isSuperadmin reports whether u is a configured superadmin: auth is on, at least
// one ADMIN_EMAILS entry exists, u's email matches one, and the address is
// verified. The verified bit stops a squatter claiming an allowlisted address
// nobody has registered yet, so it is required whether or not
// EMAIL_VERIFICATION_ENABLED is on; signup declines to hand it out free on these
// addresses for the same reason. GitHub OAuth and SeedAdmin both set it, so an
// operator with verification off still has a way in. This is the only gate for
// the cross-team admin surface; the frontend flag it feeds is cosmetic.
func (s *Server) isSuperadmin(u auth.User) bool {
	if s.Auth == nil || len(s.Auth.AdminEmails) == 0 {
		return false
	}
	if !u.EmailVerified {
		return false
	}
	return s.Auth.AdminEmails[auth.NormalizeEmail(u.Email)]
}

// requireSuperadmin gates a handler behind a valid session that belongs to a
// configured superadmin. A non-superadmin, anonymous or an ordinary logged-in
// user, gets a bare 404, byte-identical to an unregistered route, so the
// endpoint's existence is never revealed (so not a 403). On success the user is
// injected into the context exactly like requireAuth, so the handler and its
// audit record can read the actor.
func (s *Server) requireSuperadmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok, err := s.currentUser(r)
		// The admin paths ship in the web bundle, so a 503 gives away nothing the 404 hides.
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, signInUnavailable("resolving the session", err))
			return
		}
		if !ok || !s.isSuperadmin(u) {
			http.NotFound(w, r)
			return
		}
		next(w, r.WithContext(contextWithUser(r.Context(), u)))
	}
}

// verificationOn reports whether the onboarding email-verification feature is
// active. It is the single guard every verification/gate call site checks, so
// the default (Auth nil, or the flag off) is a byte-identical no-op.
func (s *Server) verificationOn() bool {
	return s.Auth != nil && s.Auth.EmailVerification && s.Auth.Tokens != nil && s.Auth.Mailer != nil
}

// mfaOn reports whether opt-in app-based MFA is active. It is the single guard
// every MFA call site checks, so the default (Auth nil, or the flag off) is a
// byte-identical no-op: no login step-up, no enroll routes.
func (s *Server) mfaOn() bool {
	return s.Auth != nil && s.Auth.MFA && s.Auth.MFAStore != nil
}

// webauthnOn reports whether passkey (WebAuthn) MFA is active: MFA is on AND a
// Relying Party is configured. It is the single guard every passkey handler
// checks, so an MFA-on deployment with no RP config leaves the passkey routes as
// clean 404s (passwordless-primary login is deferred).
func (s *Server) webauthnOn() bool {
	return s.mfaOn() && s.Auth.WebAuthn != nil
}

// userCtxKey is the context key under which the authenticated user is stored.
type userCtxKey struct{}

func contextWithUser(ctx context.Context, u auth.User) context.Context {
	if e := accessEntryFrom(ctx); e != nil {
		e.userID = u.ID
	}
	return context.WithValue(ctx, userCtxKey{}, u)
}

// userFromContext returns the authenticated user placed by requireAuth, if any.
func userFromContext(ctx context.Context) (auth.User, bool) {
	u, ok := ctx.Value(userCtxKey{}).(auth.User)
	return u, ok
}

// activeTeamCtxKey is the context key carrying the request's active team id,
// when a team switcher has pinned one. Absent in .1-.4,
// where the resolver falls back to the personal team.
type activeTeamCtxKey struct{}

func contextWithActiveTeam(ctx context.Context, teamID string) context.Context {
	return context.WithValue(ctx, activeTeamCtxKey{}, teamID)
}

// activeTeamFromContext returns the pinned active team id, if any.
func activeTeamFromContext(ctx context.Context) (string, bool) {
	tid, ok := ctx.Value(activeTeamCtxKey{}).(string)
	return tid, ok
}

// impersonation carries the superadmin impersonation overlay for a request:
// the real admin behind the session (the user in context is the impersonated
// target) and when the time-boxed window closes. Its presence is the single flag
// the two read-mostly enforcement layers and the audit attribution key off.
type impersonation struct {
	realAdminID    string
	realAdminEmail string
	expiresAt      time.Time
}

// impersonationCtxKey is the context key under which the impersonation overlay is
// stashed by requireAuth when the session is an impersonation session.
type impersonationCtxKey struct{}

func contextWithImpersonation(ctx context.Context, imp impersonation) context.Context {
	return context.WithValue(ctx, impersonationCtxKey{}, imp)
}

// impersonationFromContext returns the impersonation overlay placed by requireAuth,
// if the request runs under a live superadmin impersonation.
func impersonationFromContext(ctx context.Context) (impersonation, bool) {
	imp, ok := ctx.Value(impersonationCtxKey{}).(impersonation)
	return imp, ok
}

// impersonationContext reads the session cookie and, when it is a live superadmin
// impersonation session (impersonator set and the short window not yet passed),
// returns the real admin behind it. It reads the cookie directly (not the request
// context) so it also guards the public routes that never run requireAuth. Empty
// when auth is off, there is no session, the session is ordinary, or it has expired.
// An error means the store couldn't say which.
func (s *Server) impersonationContext(r *http.Request) (impersonation, bool, error) {
	if s.Auth == nil {
		return impersonation{}, false, nil
	}
	c, err := r.Cookie(s.sessionCookieName())
	if err != nil || c.Value == "" {
		return impersonation{}, false, nil
	}
	sess, err := s.Auth.Store.SessionByTokenHash(r.Context(), auth.HashToken(c.Value))
	if failedToAsk(err, auth.ErrSessionNotFound) {
		return impersonation{}, false, err
	}
	if err != nil || sess.ImpersonatorUserID == nil || sess.ImpersonationExpiresAt == nil {
		return impersonation{}, false, nil
	}
	if !time.Now().Before(*sess.ImpersonationExpiresAt) {
		return impersonation{}, false, nil
	}
	admin, err := s.Auth.Store.UserByID(r.Context(), *sess.ImpersonatorUserID)
	if failedToAsk(err, auth.ErrUserNotFound) {
		return impersonation{}, false, err
	}
	if err != nil {
		return impersonation{}, false, nil
	}
	return impersonation{realAdminID: admin.ID, realAdminEmail: admin.Email, expiresAt: *sess.ImpersonationExpiresAt}, true, nil
}

// requireNotImpersonating blocks a route while a superadmin impersonation session
// is active (403). It guards the sensitive mutations that bypass authorize(): the
// auth/MFA/password/passkey, team/member/invite, and workflow publish routes.
// An impersonator can never change the target's credentials, roles, team,
// or resources. The impersonation stop and logout paths are never
// wrapped, so they can still end the session. A no-op when auth is off.
func (s *Server) requireNotImpersonating(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, ok, err := s.impersonationContext(r)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, signInUnavailable("reading the session for impersonation", err))
			return
		}
		if ok {
			writeError(w, http.StatusForbidden, errImpersonationReadOnly)
			return
		}
		next(w, r)
	}
}

// ownerID resolves the store owner (the team that owns the request's resources).
// Auth off: the empty GlobalOwner sentinel, so the store behaves as if
// ownership did not exist. Auth on, teams off (the default): the user's id,
// unchanged. Auth on, teams on: the session's active team when pinned, else the
// user's id, which equals the personal team id by the id-aliasing trick, so a
// solo user's queries return identical rows.
func (s *Server) ownerID(r *http.Request) string {
	return resolveOwner(r.Context(), s.TeamsEnabled)
}

// resolveOwner is the request-scope resolution shared by ownerID and the authz
// ownerResolver: auth-off is the GlobalOwner sentinel; auth-on defaults to the
// user id (the personal team id by aliasing); teams-on prefers a pinned active
// team. Keeping both callers on one function means the embedded checker derives
// an object's owning team exactly the way the store scopes the request.
func resolveOwner(ctx context.Context, teamsEnabled bool) string {
	u, ok := userFromContext(ctx)
	if !ok {
		return ""
	}
	if teamsEnabled {
		if tid, ok := activeTeamFromContext(ctx); ok && tid != "" {
			return tid
		}
	}
	return u.ID
}

// requireAuth gates a handler behind a valid session cookie, injecting the user
// into the request context. It is only wired in when auth is enabled.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok, err := s.currentUser(r)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, signInUnavailable("resolving the session", err))
			return
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, errUnauthorized)
			return
		}
		ctx, err := s.sessionContext(r, u)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, signInUnavailable("resolving the session", err))
			return
		}
		next(w, r.WithContext(ctx))
	}
}

// sessionContext is everything a request carries about who is asking, and the one
// definition of it: the user, a live superadmin impersonation so the read-mostly
// enforcement and the audit attribution can see it (u is already the effective
// target, since the session stores the target as user_id), and a pinned active
// team so resolveOwner can prefer it when TEAMS_ENABLED is on. The team is
// best-effort: no pin leaves the personal team. A pin it couldn't check comes back as an error.
func (s *Server) sessionContext(r *http.Request, u auth.User) (context.Context, error) {
	ctx := contextWithUser(r.Context(), u)
	imp, ok, err := s.impersonationContext(r)
	if err != nil {
		return nil, err
	}
	if ok {
		ctx = contextWithImpersonation(ctx, imp)
	}
	tid, err := s.activeTeamID(r, u)
	if err != nil {
		return nil, err
	}
	if tid != "" {
		ctx = contextWithActiveTeam(ctx, tid)
	}
	return ctx, nil
}

// sessionRequest attaches that context to a request on a route mounted with no
// session middleware, for the handlers there that still have to know who is
// asking. It reads a session where there is one and never demands one, so the
// open surface stays open, and it hands back r untouched when there is nothing to
// read, which is the auth-off case and the anonymous one. An error is a session
// the store couldn't read.
func (s *Server) sessionRequest(r *http.Request) (*http.Request, error) {
	if s.Auth == nil {
		return r, nil
	}
	u, ok, err := s.currentUser(r)
	if err != nil || !ok {
		return r, err
	}
	ctx, err := s.sessionContext(r, u)
	if err != nil {
		return r, err
	}
	return r.WithContext(ctx), nil
}

// activeTeamID reads the session's pinned active team or, with no pin, the team the
// account last switched to. Empty when there is neither, and an error when the store couldn't say.
//
// Membership is re-checked on every read and not trusted from when the pin
// was written. Otherwise removing someone from a team leaves their live
// sessions resolving ownerID to it, so they keep reading and writing the
// team's rows until the session expires. The /api/v1 token path checks the same
// thing in stillMember.
func (s *Server) activeTeamID(r *http.Request, u auth.User) (string, error) {
	// A token has no session. Its team is the one authenticateAPIToken pinned, membership already checked.
	if _, ok := apiTokenFromContext(r.Context()); ok {
		team, _ := activeTeamFromContext(r.Context())
		return team, nil
	}
	c, err := r.Cookie(s.sessionCookieName())
	if err != nil || c.Value == "" {
		return "", nil
	}
	sess, err := s.Auth.Store.SessionByTokenHash(r.Context(), auth.HashToken(c.Value))
	if failedToAsk(err, auth.ErrSessionNotFound) {
		return "", err
	}
	if err != nil {
		return "", nil
	}
	// A session nobody has switched starts on the team the account last switched to, and is checked below like any pin.
	if _, teams := s.teamStore(); teams && (sess.ActiveTeamID == nil || *sess.ActiveTeamID == "") && u.DefaultTeamID != nil && *u.DefaultTeamID != u.ID {
		sess.ActiveTeamID = u.DefaultTeamID
	}
	if sess.ActiveTeamID == nil || *sess.ActiveTeamID == "" {
		return "", nil
	}
	// A personal team is the user's own id, and has no membership row.
	if *sess.ActiveTeamID == sess.UserID {
		return *sess.ActiveTeamID, nil
	}
	ts, ok := s.teamStore()
	if !ok {
		// With teams off the pin is the only team there is, and there's no roster to check it against.
		return *sess.ActiveTeamID, nil
	}
	// Before the membership read, so a directory removal takes effect here and not at the next login.
	s.syncSSOGroups(r, *sess.ActiveTeamID)
	_, err = ts.GetMembership(r.Context(), *sess.ActiveTeamID, sess.UserID)
	if failedToAsk(err, auth.ErrMemberNotFound) {
		return "", err
	}
	if err != nil {
		return "", nil
	}
	return *sess.ActiveTeamID, nil
}

// currentUser reads and verifies the session cookie and loads the user. It
// reports false for a missing, invalid, expired, or dangling session, and an
// error when the store couldn't say which.
func (s *Server) currentUser(r *http.Request) (auth.User, bool, error) {
	c, err := r.Cookie(s.sessionCookieName())
	if err != nil || c.Value == "" {
		return auth.User{}, false, nil
	}
	uid, err := s.Auth.Sessions.Verify(r.Context(), c.Value)
	if failedToAsk(err, auth.ErrSessionNotFound, auth.ErrSessionExpired) {
		return auth.User{}, false, err
	}
	if err != nil {
		return auth.User{}, false, nil
	}
	u, err := s.Auth.Store.UserByID(r.Context(), uid)
	if failedToAsk(err, auth.ErrUserNotFound) {
		return auth.User{}, false, err
	}
	if err != nil {
		return auth.User{}, false, nil
	}
	return u, true, nil
}

type signedOutView struct {
	Provider     string `json:"provider"`
	Organisation bool   `json:"organisation"`
}

// endedBySSO is why this cookie's session ended, nil unless a sign-on requirement ended it.
func (s *Server) endedBySSO(r *http.Request) *signedOutView {
	es, ok := s.Auth.Store.(auth.EndedSessionStore)
	c, err := r.Cookie(s.sessionCookieName())
	if !ok || err != nil || c.Value == "" {
		return nil
	}
	why, err := es.SSOEndedSession(r.Context(), auth.HashToken(c.Value))
	if err != nil {
		// Only the explanation is lost, so the answer stays a plain 401.
		if !errors.Is(err, auth.ErrSessionNotFound) {
			log.Printf("me: reading why a session ended: %v", err)
		}
		return nil
	}
	return &signedOutView{Provider: why.Provider, Organisation: why.Organisation}
}

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// userResponse is the public shape of a user; the password hash never leaves the
// server. EmailVerified drives the frontend "verify your email" banner and is
// always present (false until confirmed); with verification off it is never
// acted on.
type userResponse struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"emailVerified"`
	// MFAEnabled drives the security panel's "two-factor is on" state and the
	// entry point. Always present when auth is on; only acted on when the server
	// has MFA enabled.
	MFAEnabled bool `json:"mfaEnabled"`
	// TOTPEnabled is the authenticator app alone. MFAEnabled is also true for a
	// passkey, and the panel asked a passkey-only user for an app code they never had.
	// Only /api/auth/me fills it.
	TOTPEnabled bool `json:"totpEnabled"`
	// IsSuperadmin lets the UI conditionally reveal the admin entry point. It is
	// cosmetic: the /api/admin/* routes enforce the same check server-side, so a
	// forged true buys nothing. Omitted from the JSON for the common (false) case.
	IsSuperadmin bool `json:"isSuperadmin,omitempty"`
	// IsInstanceAdmin reveals the Setup entry. Cosmetic, like IsSuperadmin: the routes check it again.
	IsInstanceAdmin bool `json:"isInstanceAdmin,omitempty"`
	// Impersonating (and the two email fields) drive the app-wide impersonation
	// banner. When true this response describes the target the admin is acting as;
	// ImpersonatedEmail is that target and RealAdminEmail is the admin behind the
	// session. All omitted for an ordinary (non-impersonated) user.
	Impersonating     bool   `json:"impersonating,omitempty"`
	ImpersonatedEmail string `json:"impersonatedEmail,omitempty"`
	RealAdminEmail    string `json:"realAdminEmail,omitempty"`
	// When the impersonation ends, so the banner can say how long is left.
	ImpersonationExpiresAt *time.Time `json:"impersonationExpiresAt,omitempty"`
}

// userResponse builds the public user shape for the current request, stamping the
// superadmin flag from the server's ADMIN_EMAILS set.
func (s *Server) userResponse(u auth.User) userResponse {
	return userResponse{
		ID:              u.ID,
		Email:           u.Email,
		EmailVerified:   u.EmailVerified,
		MFAEnabled:      u.MFAEnabled,
		IsSuperadmin:    s.isSuperadmin(u),
		IsInstanceAdmin: s.isInstanceAdmin(u),
	}
}

// signup creates an account, or does nothing at all when the address already has
// one, and answers the same either way. Replying 409 "email already registered"
// for the second case would hand out the fact that login spends a decoy argon2
// hash to hide and password reset returns a uniform 200 to hide. What differs is
// the mail, which only the mailbox owner reads: a verification link to a new
// address, a "someone tried to sign up as you" notice to a taken one.
//
// A signup on a taken address cannot log anyone in, so a signup on a fresh one
// must not either, or Set-Cookie becomes the oracle the status code no longer is.
// Both land on the same bare 200 and the caller goes to log in.
//
// The per-mailbox throttle is charged before the two cases split: charging only
// the taken one would let the 429 tell the attacker what the 200 stopped telling
// them.
func (s *Server) signup(w http.ResponseWriter, r *http.Request) {
	// Throttle per source IP to cap automated account-creation abuse.
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	creds, err := decodeCredentials(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Reject anything that is not a bare, well-formed address (the normalized
	// email must round-trip through the parser unchanged, with no display name or
	// garbage), so junk and duplicate-lookalike identities never get created.
	if addr, err := mail.ParseAddress(creds.Email); err != nil || addr.Address != creds.Email {
		writeError(w, http.StatusBadRequest, errors.New("That doesn't look like an email address. Check it and try again."))
		return
	}
	if len(creds.Password) < minPasswordLen {
		writeError(w, http.StatusBadRequest, errors.New("Use a password of at least 8 characters."))
		return
	}
	// Its own per-mailbox budget: reset's is what the owner's way back in is sent from.
	if !s.authLimit().bySignupEmail.allow(creds.Email) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	// Hashing before the store read is what costs both cases the same argon2 work.
	hash, err := auth.Hash(creds.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	id, err := auth.NewUserID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Flag off: nobody is ever asked, so a false would read as a refusal when the flag is turned on.
	verified := !s.verificationOn()
	// The free bit is not free on an address that carries the admin surface, which isSuperadmin then refuses.
	if s.Auth.AdminEmails[creds.Email] {
		verified = false
	}
	u := auth.User{ID: id, Email: creds.Email, PasswordHash: hash, EmailVerified: verified}
	if err := s.Auth.Store.CreateUser(r.Context(), u); err != nil {
		if errors.Is(err, auth.ErrEmailTaken) {
			s.signupOnTakenEmail(r, creds.Email)
			writeSignupAccepted(w)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Ahead of everything below, because everything below can fail the request and
	// leave this row standing. An account nothing recorded is the whole of
	s.recordAccountCreated(r, u, signupPathPassword)
	// The row this account is priced off, minted now instead of at the next boot's SeedTeams.
	if ts, ok := s.teamStore(); s.TeamsEnabled && ok {
		if err := auth.EnsurePersonalTeam(r.Context(), ts, u); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	// Send the verification link on signup when the feature is on. A mail failure
	// must not block account creation (the user can resend), so it is logged and
	// swallowed.
	if s.verificationOn() {
		if err := s.sendVerification(r, u); err != nil {
			log.Printf("send verification for %s: %v", u.Email, err)
		}
	}
	writeSignupAccepted(w)
}

// writeSignupAccepted is signup's only reply. Both cases go through here, so
// there is one place to read to confirm they send the same bytes: no body, hence
// no content type, hence nothing to drift apart.
func writeSignupAccepted(w http.ResponseWriter) {
	w.WriteHeader(http.StatusOK)
}

// signupOnTakenEmail handles a signup naming an address that already has an
// account. It creates nothing and touches nothing, so the existing password
// stands, and tells the account's owner by mail, which is the one channel the
// caller cannot read unless the address really is theirs.
func (s *Server) signupOnTakenEmail(r *http.Request, email string) {
	u, err := s.Auth.Store.UserByEmail(r.Context(), email)
	if err != nil {
		log.Printf("signup on taken email: lookup failed: %v", err)
		return
	}
	// Scoped to the account's own team, the shape login uses for a bad password.
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionSignup, store.AuditOutcomeFailure, "", "",
		map[string]string{"reason": "email_taken"})
	if !s.verificationOn() {
		return
	}
	plaintext, err := s.issueToken(r.Context(), u.ID, auth.TokenKindReset, auth.DefaultResetTTL)
	if err != nil {
		log.Printf("issue reset token for %s: %v", u.Email, err)
		return
	}
	link := fmt.Sprintf("%s/reset?token=%s", s.baseURL(r), url.QueryEscape(plaintext))
	if err := s.Auth.Mailer.SendDuplicateSignup(r.Context(), u.Email, link); err != nil {
		log.Printf("send duplicate-signup notice for %s: %v", u.Email, err)
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	// Throttle per source IP before any store read or hash, so credential
	// stuffing from one host is capped regardless of the target account.
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	creds, err := decodeCredentials(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// The per-account budget is charged after the check, by refuseLogin.
	// Generic 401 for both an unknown email and a wrong password so neither can
	// be distinguished.
	u, err := s.Auth.Store.UserByEmail(r.Context(), creds.Email)
	// An outage says nothing about the address, so it isn't charged to it or audited as unknown.
	if failedToAsk(err, auth.ErrUserNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("login: reading the account", err))
		return
	}
	if err != nil {
		// Run a decoy hash so an unknown email costs the same argon2 work as a
		// wrong password; otherwise the timing gap enumerates valid accounts.
		auth.VerifyDecoy(creds.Password)
		// No account, so no owning team: scope to the global sentinel for a
		// system/admin security view. The attempted email aids monitoring.
		s.auditEvent(r, store.GlobalOwner, "", creds.Email, auditActionLogin,
			store.AuditOutcomeFailure, "", "", map[string]string{"reason": "unknown_email"})
		s.refuseLogin(w, creds.Email)
		return
	}
	ok, err := auth.Verify(u.PasswordHash, creds.Password)
	if err != nil || !ok {
		// A failed attempt against a real account, scoped to that account's team
		// so its owner can see it.
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogin,
			store.AuditOutcomeFailure, "", "", map[string]string{"reason": "bad_password"})
		s.refuseLogin(w, creds.Email)
		return
	}
	// A right password on an unconfirmed address is still not a login.
	if s.verificationOn() && !u.EmailVerified {
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogin,
			store.AuditOutcomeFailure, "", "", map[string]string{"reason": "email_unverified"})
		s.refuseLogin(w, creds.Email)
		return
	}
	// After the hash, so nobody can ask which addresses are SSO-enforced without already holding the password.
	conn, on, err := s.ssoEnforcedFor(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("login: reading the team's sign-in rule", err))
		return
	}
	if on {
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogin,
			store.AuditOutcomeFailure, "", "", map[string]string{"reason": "sso_enforced"})
		writeError(w, http.StatusForbidden, s.ssoEnforcedError(conn))
		return
	}
	// Password is correct. When MFA is on and this user has confirmed a second
	// factor, do not issue a session yet: mint a short-lived pending step-up token
	// and require a TOTP/recovery code at POST /api/auth/login/mfa. Only this
	// password path does that; the GitHub OAuth login issues a session directly.
	if s.mfaOn() && u.MFAEnabled {
		s.beginMFAStepUp(w, r, u)
		return
	}
	var details any
	// MFA_ENABLED off lets an enrolled account in on its password alone, so log it instead of downgrading silently.
	if u.MFAEnabled {
		log.Printf("login: %s has a second factor enrolled, but MFA_ENABLED is off, so the password alone signed them in", u.ID)
		details = map[string]string{"secondFactor": "skipped_mfa_disabled"}
	}
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogin, store.AuditOutcomeSuccess, "", "", details)
	s.issueSession(w, r, u)
}

// refuseLogin answers a login whose password did not check out, and is the only
// place the per-account bucket is spent. Charging after the check, not before,
// keeps the bucket from being a remote off switch: a third party who knows an
// address can empty it, but the owner's correct password never asks it for
// permission.
//
// All three failure paths come through here, charging the same key in the same
// order, because charging only the account that exists would make the 429 the
// enumeration oracle the uniform 401 is here to deny. email must be the
// normalised address the store was queried with, or case variants get a bucket
// each and the limit is bypassed.
//
// The third path is the unverified account. It arrives having given the right
// password, which might suggest asking the budget first. It does not: whether to
// ask turns on whether a stranger can spend the bucket, and here one can, because
// the stranger who just signed up on a free address picked that password
// himself. So the unverified case is charged exactly like a wrong guess, and it
// costs no one a lockout, since an unverified account has no password login to
// be locked out of.
func (s *Server) refuseLogin(w http.ResponseWriter, email string) {
	if !s.authLimit().byEmail.allow(email) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	writeError(w, http.StatusUnauthorized, errUnauthorized)
}

// errTooManyAttempts is the uniform 429 body for a throttled login/signup.
var errTooManyAttempts = errors.New("Too many tries. Wait a few seconds and try again.")

// Login/signup throttle: a short burst of rapid attempts, then ~1 every 3s
// sustained, applied independently per source IP and (login) per account. The
// key space is bounded exactly like the webhook limiter since the IP and email
// keys are attacker-controlled.
const (
	authRatePerSec = rate.Limit(1.0 / 3.0)
	authBurst      = 8
	authLimiterMax = 8192
)

// authLimiter throttles the login/signup surface, keyed separately by source IP
// and by account email. All four are memory-bounded keyedLimiters.
//
// byIP carries the argon2 argument. Login runs a full 64 MiB derivation on every
// request that gets past it (a decoy one when the address has no account), and
// byEmail is asked only afterwards, so the per-IP bucket is the only thing
// standing between an unauthenticated caller and a hash. Loosen it and the CPU
// ceiling moves with it.
//
// byResetEmail is a separate per-account budget from byEmail. Both are drainable
// by anyone who knows an address, so sharing them would let a login attack
// silence a victim's reset mail and a reset flood spend the failure budget their
// own typos are answered from.
//
// byVerifyEmail is separate for the same reason: the resend path and the signup
// path both send to an address anyone can type, so sharing a bucket would let a
// signup flood silence a real user's resend and a resend flood silence their
// signup mail.
//
// bySignupEmail is separate from byResetEmail for the same reason. Anyone can
// type any address into signup, so sharing the bucket would let a signup flood
// empty what the owner's reset link is sent from. The two are the same size, so
// the address absorbs a mailbox flood on each, not one across both.
type authLimiter struct {
	byIP          *keyedLimiter
	byEmail       *keyedLimiter
	byResetEmail  *keyedLimiter
	bySignupEmail *keyedLimiter
	byVerifyEmail *keyedLimiter
}

func newAuthLimiter() *authLimiter {
	return &authLimiter{
		byIP:          newKeyedLimiter(authRatePerSec, authBurst, authLimiterMax),
		byEmail:       newKeyedLimiter(authRatePerSec, authBurst, authLimiterMax),
		byResetEmail:  newKeyedLimiter(authRatePerSec, authBurst, authLimiterMax),
		bySignupEmail: newKeyedLimiter(authRatePerSec, authBurst, authLimiterMax),
		byVerifyEmail: newKeyedLimiter(authRatePerSec, authBurst, authLimiterMax),
	}
}

// authLimit returns the process-wide login/signup throttle, building it once.
func (s *Server) authLimit() *authLimiter {
	s.authThrottleOnce.Do(func() { s.authThrottle = newAuthLimiter() })
	return s.authThrottle
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	// Resolve the user before revoking so the event records who logged out. The
	// route is public (no requireAuth), so a missing or invalid session leaves
	// nothing to audit.
	u, ok, err := s.currentUser(r)
	// Clearing the cookie needs no store, so an outage costs only the audit row.
	if err != nil {
		log.Printf("logout: reading the session to audit it: %v", err)
	}
	if ok {
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogout, store.AuditOutcomeSuccess, "", "", nil)
	}
	if c, err := r.Cookie(s.sessionCookieName()); err == nil && c.Value != "" {
		_ = s.Auth.Sessions.Revoke(r.Context(), c.Value)
	}
	http.SetCookie(w, s.clearCookie())
	w.WriteHeader(http.StatusOK)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	u, ok, err := s.currentUser(r)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("resolving the session", err))
		return
	}
	if !ok {
		if why := s.endedBySSO(r); why != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": errUnauthorized.Error(), "signedOut": why})
			return
		}
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	resp := s.userResponse(u)
	if u.MFAEnabled && s.Auth.MFAStore != nil {
		_, err := s.Auth.MFAStore.TOTPSecret(r.Context(), u.ID)
		if failedToAsk(err, auth.ErrMFANotEnrolled) {
			log.Printf("me: reading %s's authenticator: %v", u.ID, err)
		}
		resp.TOTPEnabled = err == nil
	}
	imp, impersonating, err := s.impersonationContext(r)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("reading the session for impersonation", err))
		return
	}
	// Surface a live impersonation so the SPA can raise the "you are impersonating"
	// banner. u is the effective target; the overlay carries the real admin.
	if impersonating {
		resp.Impersonating = true
		resp.ImpersonatedEmail = u.Email
		resp.RealAdminEmail = imp.realAdminEmail
		resp.ImpersonationExpiresAt = &imp.expiresAt
	}
	writeJSON(w, http.StatusOK, resp)
}

// issueSession mints a session for u, sets the cookie, and returns the user.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, u auth.User) {
	token, err := s.Auth.Sessions.Issue(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	http.SetCookie(w, s.sessionCookieFor(token))
	writeJSON(w, http.StatusOK, s.userResponse(u))
}

func (s *Server) sessionCookieFor(token string) *http.Cookie {
	return &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.Auth.SecureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   cookieMaxAge,
	}
}

// sessionCookieForImpersonation reissues the same session cookie for a short-lived
// impersonation session, tightening MaxAge to the impersonation window so the
// browser also drops it when the window closes (the server enforces the same cap
// via the session's expiry). HttpOnly/Secure/SameSite are unchanged.
func (s *Server) sessionCookieForImpersonation(token string) *http.Cookie {
	c := s.sessionCookieFor(token)
	c.MaxAge = int(impersonationTTL / time.Second)
	return c
}

func (s *Server) clearCookie() *http.Cookie {
	return &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.Auth.SecureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	}
}

// decodeCredentials parses and lightly validates an email/password body.
func decodeCredentials(r *http.Request) (credentials, error) {
	var creds credentials
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&creds); err != nil {
		return credentials{}, errors.New("invalid request body")
	}
	creds.Email = auth.NormalizeEmail(creds.Email)
	if creds.Email == "" {
		return credentials{}, errors.New("email is required")
	}
	if len(creds.Email) > maxEmailLen {
		return credentials{}, errors.New("that email address is too long")
	}
	if creds.Password == "" {
		return credentials{}, errors.New("password is required")
	}
	return creds, nil
}

// --- Email verification + password reset -------------

// errEmailUnverified is the gate denial: an unverified user hit the onboarding
// cap (a 2nd workflow or an 11th node). The message tells them how to proceed;
// verifiedGateCode is the machine-readable code the frontend keys the resend
// prompt off.
var errEmailUnverified = errors.New("verify your email to build more. Check your inbox, or resend the link")

// verifiedGateCode is returned in the error JSON's "code" field on a gate denial
// so the SPA can show the resend prompt without string-matching the message.
const verifiedGateCode = "email_unverified"

// Onboarding gate caps for an unverified user: exactly one workflow, of at most
// ten nodes. Verified users are never gated here.
const (
	maxUnverifiedWorkflows = 1
	maxUnverifiedNodes     = 10
)

// enforceVerificationGate is the server-side onboarding gate. It returns
// errEmailUnverified when an unverified user would exceed a cap,
// errStoreUnavailable when the cap could not be checked, and nil otherwise. It is
// a no-op (nil) whenever verification is off or the user is verified, so with the
// flag off it never blocks anything. isCreate applies the one-workflow cap; the
// node cap applies to every save (create and update).
func (s *Server) enforceVerificationGate(r *http.Request, body []byte, isCreate bool) error {
	if !s.verificationOn() {
		return nil
	}
	u, ok := userFromContext(r.Context())
	if !ok || u.EmailVerified {
		return nil
	}
	if nodeCountOf(body) > maxUnverifiedNodes {
		return errEmailUnverified
	}
	if isCreate {
		n, err := s.ownedWorkflowCount(s.ownerID(r))
		if err != nil {
			return storeUnavailable("creating a workflow: the workflow count", err)
		}
		if n >= maxUnverifiedWorkflows {
			return errEmailUnverified
		}
	}
	return nil
}

// writeGateErr replies 403 with the gate error plus a machine-readable code so
// the SPA can surface the resend-verification prompt without string-matching.
func writeGateErr(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error": err.Error(),
		"code":  verifiedGateCode,
	})
}

// nodeCountOf counts the nodes in raw IR, tolerating malformed input (returns 0)
// the same way nameOf/folderOf do.
func nodeCountOf(raw []byte) int {
	var v struct {
		Nodes []json.RawMessage `json:"nodes"`
	}
	_ = json.Unmarshal(raw, &v)
	return len(v.Nodes)
}

// baseURL is the app origin used to build emailed links. A configured BaseURL
// (APP_BASE_URL) wins; otherwise it is derived from the request so dev and
// self-host work with no extra config.
//
// The Host header is the caller's to write, and a reset link built from it is
// a working token aimed wherever they said. So the derived origin is only used
// when ALLOWED_ORIGINS names it, and a deployment that declared its origins gets
// the first of those instead of whatever arrived. With neither set there is
// nothing to check against and the request wins, which is the zero-config case
// main already warns about at boot.
func (s *Server) baseURL(r *http.Request) string {
	if s.Auth.BaseURL != "" {
		return strings.TrimRight(s.Auth.BaseURL, "/")
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	derived := scheme + "://" + r.Host
	if declared := s.allowedOrigins(); len(declared) > 0 && !originAllowed(derived, declared) {
		return strings.TrimRight(declared[0], "/")
	}
	return derived
}

// sendVerification mints a verify token for u and emails the link. The link
// targets the SPA's /verify landing, which posts the token back to the API.
//
// Any earlier unspent link dies first. Each one signs its holder in, so leaving
// the old ones alive means a resend piles up working keys in the mailbox rather
// than replacing the one already there. Newest mail wins.
func (s *Server) sendVerification(r *http.Request, u auth.User) error {
	if err := s.Auth.Tokens.InvalidateUserTokens(r.Context(), u.ID, auth.TokenKindVerify); err != nil {
		return err
	}
	plaintext, err := s.issueToken(r.Context(), u.ID, auth.TokenKindVerify, auth.DefaultVerifyTTL)
	if err != nil {
		return err
	}
	link := fmt.Sprintf("%s/verify?token=%s", s.baseURL(r), url.QueryEscape(plaintext))
	return s.Auth.Mailer.SendVerification(r.Context(), u.Email, link)
}

// issueToken persists a token of kind for userID and returns the plaintext to
// embed in a link.
func (s *Server) issueToken(ctx context.Context, userID, kind string, ttl time.Duration) (string, error) {
	plaintext, hash, err := auth.GenerateToken()
	if err != nil {
		return "", err
	}
	now := time.Now()
	err = s.Auth.Tokens.CreateToken(ctx, auth.UserToken{
		TokenHash: hash,
		UserID:    userID,
		Kind:      kind,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	})
	if err != nil {
		return "", err
	}
	return plaintext, nil
}

// tokenFromRequest reads the token from the query string (GET link click) or the
// JSON body's "token" field (SPA POST).
func tokenFromRequest(r *http.Request) string {
	if t := strings.TrimSpace(r.URL.Query().Get("token")); t != "" {
		return t
	}
	var body struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body)
	return strings.TrimSpace(body.Token)
}

// verifyEmail consumes a verification token, confirms the address and signs the
// user in. Registered for GET (one-click link) and POST (SPA). Feature-gated:
// with verification off the routes are not registered, so this never runs.
//
// Password login is refused for unverified accounts, so this link is the only
// door into a new one. It is a credential, and the handler treats it as one.
// Spending it is atomic, or two clicks on the same link both get a session.
// The session is only minted on POST, since GET does not pass under the CSRF
// header and a GET that logs you in is a way to push a victim's browser into
// somebody else's account. An already-verified user has the token burnt and
// gets nothing: a link found in a mailbox months later should not still be a
// way in, and that account has a password login to use instead.
func (s *Server) verifyEmail(w http.ResponseWriter, r *http.Request) {
	plaintext := tokenFromRequest(r)
	if plaintext == "" {
		writeError(w, http.StatusBadRequest, errors.New("a token is required"))
		return
	}
	hash := auth.HashToken(plaintext)
	// Every read that can fail comes before the link is spent, so an outage leaves the link working for the retry.
	tok, err := s.Auth.Tokens.TokenByHash(r.Context(), hash)
	if failedToAsk(err, auth.ErrTokenNotFound, auth.ErrTokenUsed, auth.ErrTokenExpired) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("verify: reading the link", err))
		return
	}
	if err != nil || tok.Kind != auth.TokenKindVerify {
		writeError(w, http.StatusBadRequest, errLinkInvalid)
		return
	}
	u, err := s.Auth.Store.UserByID(r.Context(), tok.UserID)
	if failedToAsk(err, auth.ErrUserNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("verify: reading the account", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, errLinkInvalid)
		return
	}
	ssoEnforced := false
	var ssoConn auth.SSOConnection
	if r.Method == http.MethodPost && !u.EmailVerified {
		if ssoConn, ssoEnforced, err = s.ssoEnforcedFor(r.Context(), u); err != nil {
			writeError(w, http.StatusServiceUnavailable, signInUnavailable("verify: reading the team's sign-in rule", err))
			return
		}
	}
	// Spent in one statement, so two clicks racing on the same link cannot both get past here.
	_, err = s.Auth.Tokens.ConsumeToken(r.Context(), hash, auth.TokenKindVerify)
	if failedToAsk(err, auth.ErrTokenNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("verify: spending the link", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, errLinkInvalid)
		return
	}
	if u.EmailVerified {
		writeJSON(w, http.StatusOK, verifyResponse{EmailVerified: true, AlreadyVerified: true})
		return
	}
	// Unauthenticated: the read above answers one 400 for every bad link, and a status of its own here would report who has an account.
	if err := s.Auth.Tokens.SetEmailVerified(r.Context(), tok.UserID); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusOK, verifyResponse{EmailVerified: true})
		return
	}
	// After the link is spent, as at login, so only its holder learns the team is SSO-enforced.
	if ssoEnforced {
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogin,
			store.AuditOutcomeFailure, "", "", map[string]string{"reason": "sso_enforced"})
		writeError(w, http.StatusForbidden, s.ssoEnforcedError(ssoConn))
		return
	}
	token, err := s.Auth.Sessions.Issue(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogin, store.AuditOutcomeSuccess, "", "",
		map[string]string{"method": "verification_link"})
	http.SetCookie(w, s.sessionCookieFor(token))
	writeJSON(w, http.StatusOK, verifyResponse{EmailVerified: true, SignedIn: true, NoPassword: u.PasswordHash == ""})
}

// verifyResponse is what the /verify landing reads. SignedIn says a session
// cookie came back with it, so the page can send the user into the app and not
// to the login form. AlreadyVerified is the stale-link case, where the
// address got confirmed some other way and there is no session.
type verifyResponse struct {
	EmailVerified   bool `json:"emailVerified"`
	SignedIn        bool `json:"signedIn,omitempty"`
	AlreadyVerified bool `json:"alreadyVerified,omitempty"`
	// NoPassword marks an account somebody let in, so the page can offer a way back that is not this link.
	NoPassword bool `json:"noPassword,omitempty"`
}

// errLinkInvalid answers every unusable token: unknown, expired, spent, wrong
// kind. One message, so a caller cannot work out which one it was.
var errLinkInvalid = errors.New("This link has expired or was already used. Ask for a new one.")

// resendVerification re-sends the verification link to the signed-in user. It
// requires a session (wired behind requireAuth). A verified user gets a 200
// no-op so the button is harmless.
func (s *Server) resendVerification(w http.ResponseWriter, r *http.Request) {
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	if u.EmailVerified {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := s.sendVerification(r, u); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// verificationResendRequest re-sends a verification link to an address nobody is
// signed in as. The authenticated resendVerification above cannot help the person
// who needs this most: signup issues no session (login is refused until the
// address is confirmed), so somebody whose first mail was delayed, filtered or
// deleted would have no route back.
//
// Uniform 200 whatever happens, exactly like passwordResetRequest below: an
// unknown address, a known and already-verified one, and a known unverified one
// are indistinguishable to the caller. Nothing here reveals which addresses have
// accounts, and nothing is audited for an address with no account.
func (s *Server) verificationResendRequest(w http.ResponseWriter, r *http.Request) {
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	email := auth.NormalizeEmail(body.Email)
	if email == "" || len(email) > maxEmailLen {
		writeError(w, http.StatusBadRequest, errors.New("email is required"))
		return
	}
	// Per-address as well as per-IP, so one mailbox cannot be bombed from many hosts.
	if !s.authLimit().byVerifyEmail.allow(email) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	// Off entirely when verification is off: there is no link to send.
	if s.verificationOn() {
		if u, err := s.Auth.Store.UserByEmail(r.Context(), email); err == nil && !u.EmailVerified {
			if err := s.sendVerification(r, u); err != nil {
				log.Printf("resend verification for %s: %v", u.Email, err)
			}
		}
	}
	w.WriteHeader(http.StatusOK)
}

// passwordResetRequest emails a reset link. It always replies 200 regardless of
// whether the email is registered, so it never reveals which addresses have
// accounts.
func (s *Server) passwordResetRequest(w http.ResponseWriter, r *http.Request) {
	// Unauthenticated and every accepted call spends mail quota.
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	// Trimming alone misses the user: the stores key on the lowercased address.
	email := auth.NormalizeEmail(body.Email)
	if email == "" || len(email) > maxEmailLen {
		writeError(w, http.StatusBadRequest, errors.New("email is required"))
		return
	}
	// Also by target address, so one mailbox cannot be bombed from many hosts.
	if !s.authLimit().byResetEmail.allow(email) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	if u, err := s.Auth.Store.UserByEmail(r.Context(), email); err == nil {
		if plaintext, err := s.issueToken(r.Context(), u.ID, auth.TokenKindReset, auth.DefaultResetTTL); err == nil {
			link := fmt.Sprintf("%s/reset?token=%s", s.baseURL(r), url.QueryEscape(plaintext))
			if err := s.Auth.Mailer.SendPasswordReset(r.Context(), u.Email, link); err != nil {
				log.Printf("send password reset for %s: %v", u.Email, err)
			}
			s.auditEvent(r, u.ID, u.ID, u.Email, auditActionResetRequest, store.AuditOutcomeSuccess, "", "", nil)
		} else {
			log.Printf("issue reset token for %s: %v", u.Email, err)
		}
	}
	// The response is uniform 200 whether or not the email exists; an unknown
	// email is not audited (no account, and it would aid enumeration).
	w.WriteHeader(http.StatusOK)
}

// passwordResetConfirm consumes a reset token, sets the new password, and
// revokes every existing session so a leaked session cannot outlive the change.
//
// A finished reset also confirms the address. Whoever clicked the link controls
// the mailbox, which is what the verification link proves. Without this, an
// unverified user who forgot their password would reset it and still not be able
// to log in, with nothing on screen to say why.
func (s *Server) passwordResetConfirm(w http.ResponseWriter, r *http.Request) {
	// Unauthenticated, and a success rewrites a credential and drops every session.
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	if len(body.Password) < minPasswordLen {
		writeError(w, http.StatusBadRequest, errors.New("Use a password of at least 8 characters."))
		return
	}
	tok, err := s.Auth.Tokens.TokenByHash(r.Context(), auth.HashToken(strings.TrimSpace(body.Token)))
	if failedToAsk(err, auth.ErrTokenNotFound, auth.ErrTokenUsed, auth.ErrTokenExpired) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("reset: reading the link", err))
		return
	}
	if err != nil || tok.Kind != auth.TokenKindReset {
		writeError(w, http.StatusBadRequest, errors.New("This link has expired or was already used. Ask for a new one."))
		return
	}
	hash, err := auth.Hash(body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Same as verify: the uniform 400 above is what keeps this route from reporting who has an account.
	if err := s.Auth.Tokens.UpdatePassword(r.Context(), tok.UserID, hash); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	_ = s.Auth.Tokens.UseToken(r.Context(), tok.TokenHash)
	_ = s.Auth.Tokens.SetEmailVerified(r.Context(), tok.UserID)
	_ = s.Auth.Tokens.DeleteUserSessions(r.Context(), tok.UserID)
	s.auditEvent(r, tok.UserID, tok.UserID, "", auditActionResetComplete, store.AuditOutcomeSuccess, "", "", nil)
	w.WriteHeader(http.StatusOK)
}

// changePassword replaces the signed-in user's password, proving the current one
// first so a session left open on somebody else's desk cannot take the account.
// Like a reset it drops every session the account has, then signs this browser
// back in on a fresh one, so the person changing it is the only one still in.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	caller, _ := userFromContext(r.Context())
	// Per account, as login is: a stolen session guessing the current password is the attack.
	if !s.authLimit().byEmail.allow(caller.Email) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	u, err := s.Auth.Store.UserByID(r.Context(), caller.ID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("changing the password: reading the account", err))
		return
	}
	if u.PasswordHash == "" {
		writeError(w, http.StatusBadRequest, errors.New("This account has no password to change, because it signs in with Google or GitHub. Sign out and use Forgot password to set one."))
		return
	}
	ok, err := auth.Verify(u.PasswordHash, body.CurrentPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		s.auditEvent(r, u.ID, u.ID, u.Email, auditActionPasswordChange, store.AuditOutcomeFailure, "", "",
			map[string]string{"reason": "bad_password"})
		writeError(w, http.StatusBadRequest, errors.New("That isn't your current password."))
		return
	}
	if len(body.NewPassword) < minPasswordLen {
		writeError(w, http.StatusBadRequest, errors.New("Use a password of at least 8 characters."))
		return
	}
	hash, err := auth.Hash(body.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Tokens is only wired with verification on, and the store under it is the same one.
	pw := s.Auth.Store.(auth.VerificationStore)
	if err := pw.UpdatePassword(r.Context(), u.ID, hash); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// A reset link mailed before the change would otherwise still set a password.
	_ = pw.InvalidateUserTokens(r.Context(), u.ID, auth.TokenKindReset)
	_ = pw.DeleteUserSessions(r.Context(), u.ID)
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionPasswordChange, store.AuditOutcomeSuccess, "", "", nil)
	s.issueSession(w, r, u)
}

// ownedWorkflowCount returns how many workflows the owner owns, the number the
// verification gate caps for an unverified user.
func (s *Server) ownedWorkflowCount(owner string) (int, error) {
	if owner == store.GlobalOwner {
		return 0, nil
	}
	list, err := s.Store.List(owner)
	return len(list), err
}
