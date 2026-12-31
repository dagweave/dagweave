// The team-facing half of Google SSO: read the connection, save the domain and
// the address its directory is read as, and turn enforcement on once a round
// trip has proved it. Owner and admin only, like every other team policy route.
// This is the config surface that verification and the superadmin override act on.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// errSSODomainRequired refuses a blank domain before it can reach the store as an empty unique key.
var errSSODomainRequired = errors.New("Enter the email domain your team signs in from.")

// errSSOSubjectClaims refuses a directory account on a connection whose groups come on the sign-in.
var errSSOSubjectClaims = errors.New("This connection takes its groups from the sign-in, so it has no admin email.")

// errSSOSubjectDomain refuses an address Google would refuse to impersonate on every call.
var errSSOSubjectDomain = errors.New("The admin email has to be on your Workspace domain.")

// errSSOMachineDays refuses anything but a whole number of days in range, a missing one included.
var errSSOMachineDays = errors.New("Choose a limit from 1 to 30 days, or 0 for never.")

// ssoStore narrows Auth.Store to the SSO seam, absent on a deployment without one.
func (s *Server) ssoStore() (auth.SSOStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	st, ok := s.Auth.Store.(auth.SSOStore)
	return st, ok
}

type ssoConnectionView struct {
	Provider string `json:"provider"`
	Domain   string `json:"domain"`
	// The address the directory is read as. Blank leaves the group sync off.
	AdminSubject string `json:"adminSubject"`
	Verified     bool   `json:"verified"`
	Enforced     bool   `json:"enforced"`
	// MachineSignInDays is how long a member's machines stay connected without a sign-in; 0 is never refused.
	MachineSignInDays int `json:"machineSignInDays"`
	// TestGroups is what the last verification sign-in put in the group claim, for the mapping step.
	TestGroups []string `json:"testGroups"`
	// Providers is what this server can run, so the pane offers only those.
	Providers []ssoProviderView `json:"providers"`
}

// ssoProviderView is one provider the server has a client for. Issuer is the discovered one, so an admin sees which identity provider it really is.
type ssoProviderView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Issuer string `json:"issuer,omitempty"`
}

// ssoRoutesOn says whether this server has a provider a team can connect, which mounts the web and v1 SSO routes.
func (s *Server) ssoRoutesOn() bool {
	return s.Auth != nil && (s.Auth.Google != nil || s.githubOrgOn() || s.Auth.oidcFromEnv() || s.Auth.oidc() != nil || s.Auth.InstanceOIDC != nil || s.Auth.samlWanted())
}

func (s *Server) ssoProviders() []ssoProviderView {
	var out []ssoProviderView
	if s.Auth.Google != nil {
		out = append(out, ssoProviderView{ID: auth.ProviderGoogle, Name: "Google Workspace"})
	}
	if p := s.Auth.oidc(); p != nil {
		v := ssoProviderView{ID: auth.ProviderOIDC, Name: s.oidcName()}
		if p, ok := p.(interface{ issuerURL() string }); ok {
			v.Issuer = p.issuerURL()
		}
		out = append(out, v)
	}
	if s.githubOrgOn() {
		out = append(out, ssoProviderView{ID: auth.ProviderGitHub, Name: "GitHub organisation"})
	}
	if p := s.Auth.saml(); p != nil {
		v := ssoProviderView{ID: auth.ProviderSAML, Name: s.samlName()}
		if p, ok := p.(interface{ issuerURL() string }); ok {
			v.Issuer = p.issuerURL()
		}
		out = append(out, v)
	}
	return out
}

// oidcButton is the label for the login screen, empty when this server has no OpenID Connect client.
func (s *Server) oidcButton() string {
	if s.Auth == nil || s.Auth.oidc() == nil {
		return ""
	}
	return s.oidcName()
}

// getSSOConnection answers 200 with an empty view when a team has none, so the settings pane can draw itself either way.
func (s *Server) getSSOConnection(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	st, ok := s.ssoStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrSSONotConfigured)
		return
	}
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	c, err := st.SSOConnectionByTeam(r.Context(), teamID)
	if errors.Is(err, auth.ErrSSONotConfigured) {
		writeJSON(w, http.StatusOK, ssoConnectionView{TestGroups: []string{}, Providers: s.ssoProviders(), MachineSignInDays: auth.DefaultSSOSignInLimitDays})
		return
	}
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	groups := c.TestGroups
	if groups == nil {
		groups = []string{}
	}
	writeJSON(w, http.StatusOK, ssoConnectionView{
		Provider:     c.Provider,
		TestGroups:   groups,
		Providers:    s.ssoProviders(),
		Domain:       c.HDDomain,
		AdminSubject: c.AdminSubject,
		Verified:     c.VerifiedAt != nil,
		Enforced:     c.Enforced,

		MachineSignInDays: c.SignInLimitDays,
	})
}

// putSSOConnection saves the Workspace domain and the address the Admin SDK is
// read as. Changing the domain drops the proof and any enforcement resting on it.
// Nothing else writes admin_subject, so a blank one here is what leaves the group
// sync switched off on a deployment.
func (s *Server) putSSOConnection(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	st, ok := s.ssoStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrSSONotConfigured)
		return
	}
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var body struct {
		Provider     string `json:"provider"`
		Domain       string `json:"domain"`
		AdminSubject string `json:"adminSubject"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	domain := auth.NormalizeDomain(body.Domain)
	if domain == "" {
		writeError(w, http.StatusBadRequest, errSSODomainRequired)
		return
	}
	provider := body.Provider
	if provider == "" {
		provider = auth.ProviderGoogle
	}
	// Google stays saveable without a client, as before; OIDC needs the operator's client to sign in through, and GitHub one that can read an org.
	githubOrg := provider == auth.ProviderGitHub
	if provider != auth.ProviderGoogle && (!(carriesGroups(provider) || githubOrg) || s.oauthProvider(provider) == nil || (githubOrg && !s.githubOrgOn())) {
		writeError(w, http.StatusBadRequest, errSSOProviderOff)
		return
	}
	if githubOrg && !githubOrgPattern.MatchString(domain) {
		writeError(w, http.StatusBadRequest, errSSOOrgInvalid)
		return
	}
	subject := strings.ToLower(strings.TrimSpace(body.AdminSubject))
	if githubOrg && subject != "" {
		writeError(w, http.StatusBadRequest, errSSOSubjectGitHub)
		return
	}
	// The directory read is Google's; an OIDC or SAML provider sends its groups on the sign-in.
	if carriesGroups(provider) && subject != "" {
		writeError(w, http.StatusBadRequest, errSSOSubjectClaims)
		return
	}
	// Delegation reads the directory as somebody inside the domain, so an address outside it can only fail.
	if subject != "" && !strings.HasSuffix(subject, "@"+domain) {
		writeError(w, http.StatusBadRequest, errSSOSubjectDomain)
		return
	}
	// The store keeps the stored subject when this is blank, so saving the domain alone does not switch the sync off.
	if err := st.SaveSSOConnection(r.Context(), auth.SSOConnection{TeamID: teamID, Provider: provider, HDDomain: domain, AdminSubject: subject}); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.getSSOConnection(w, r)
}

// putSSOEnforced turns enforcement on or off. The store refuses it while the domain is unproved, and so does the schema.
func (s *Server) putSSOEnforced(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	st, ok := s.ssoStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrSSONotConfigured)
		return
	}
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var body struct {
		Enforced bool `json:"enforced"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := st.SetSSOEnforced(r.Context(), teamID, body.Enforced); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// Sessions from before enforcement would otherwise run their thirty days, so members it binds are signed out; the caller stays in.
	if body.Enforced {
		caller, _ := userFromContext(r.Context())
		// Both auth stores implement it, and auth/tokens.go asserts that.
		vs, _ := s.Auth.Store.(auth.VerificationStore)
		conn, err := st.SSOConnectionByTeam(r.Context(), teamID)
		var members []auth.TeamMember
		if err == nil {
			members, err = ts.ListMembers(r.Context(), teamID)
		}
		for i := 0; err == nil && i < len(members); i++ {
			if members[i].UserID == caller.ID {
				continue
			}
			u, readErr := s.Auth.Store.UserByID(r.Context(), members[i].UserID)
			switch {
			case errors.Is(readErr, auth.ErrUserNotFound):
				// No account behind the membership, so no session to end.
			case readErr != nil:
				err = readErr
			default:
				bound := inSSODomain(u.Email, conn)
				if !bound {
					bound, err = s.githubTeamBinds(r.Context(), u, conn)
				}
				if bound {
					err = vs.DeleteUserSessions(r.Context(), u.ID)
				}
			}
		}
		if err != nil {
			log.Printf("503: enforcing SSO on team %s: signing its members out: %v", teamID, err)
			writeError(w, http.StatusServiceUnavailable, errSSOSignOutFailed)
			return
		}
	}
	s.getSSOConnection(w, r)
}

// putSSOMachineSignIn sets how long members' machines stay connected without a
// sign-in. It does not need enforcement, so the limit can be set first.
func (s *Server) putSSOMachineSignIn(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	st, ok := s.ssoStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrSSONotConfigured)
		return
	}
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	// A pointer, because a missing or null days must not read as 0, which is never.
	var body struct {
		Days *int `json:"days"`
	}
	err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body)
	if err != nil || body.Days == nil {
		writeError(w, http.StatusBadRequest, errSSOMachineDays)
		return
	}
	conn, err := st.SSOConnectionByTeam(r.Context(), teamID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	err = st.SetSSOSignInLimit(r.Context(), teamID, *body.Days)
	if errors.Is(err, auth.ErrSSOSignInLimit) {
		writeError(w, http.StatusBadRequest, errSSOMachineDays)
		return
	}
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if *body.Days != conn.SignInLimitDays {
		s.recordAudit(r, teamID, auditActionSSOMachineLimit, store.AuditOutcomeSuccess, "team", teamID,
			map[string]int{"old": conn.SignInLimitDays, "new": *body.Days})
	}
	s.getSSOConnection(w, r)
}

// errSSOSignOutFailed is the 503 when enforcement went on but the sessions it should have ended did not.
var errSSOSignOutFailed = errors.New("Single sign-on is now required, but we couldn't sign your team's other sessions out. Turn it on again to retry.")

// deleteSSOConnection drops a team's own connection, which puts its members back on passwords.
func (s *Server) deleteSSOConnection(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	st, ok := s.ssoStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrSSONotConfigured)
		return
	}
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	// Read first so the audit row says which domain the team gave up.
	conn, _ := st.SSOConnectionByTeam(r.Context(), teamID)
	if err := st.DeleteSSOConnection(r.Context(), teamID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, teamID, auditActionSSORemove, store.AuditOutcomeSuccess, "team", teamID,
		map[string]string{"domain": conn.HDDomain})
	w.WriteHeader(http.StatusNoContent)
}

// errSSOEnforced tells somebody with the right password why it is not enough any more.
var errSSOEnforced = errors.New("Your team signs in with Google. Use Continue with Google instead.")

// ssoEnforcedError is errSSOEnforced naming the provider the connection actually uses.
func (s *Server) ssoEnforcedError(c auth.SSOConnection) error {
	var name string
	switch c.Provider {
	case auth.ProviderOIDC:
		name = s.oidcName()
	case auth.ProviderSAML:
		name = s.samlName()
	case auth.ProviderGitHub:
		return fmt.Errorf("Your team signs in through its %s GitHub organisation. Open /api/auth/github?org=%s instead.", c.HDDomain, c.HDDomain)
	default:
		return errSSOEnforced
	}
	return fmt.Errorf("Your team signs in with %s. Use Continue with %s instead.", name, name)
}

// samlButton is the label for the login screen, empty when this server has no SAML service provider.
func (s *Server) samlButton() string {
	if s.Auth == nil || s.Auth.saml() == nil {
		return ""
	}
	return s.samlName()
}

// samlName is what the sign-in button calls the deployment's SAML identity provider.
func (s *Server) samlName() string {
	if p, ok := s.Auth.saml().(interface{ displayName() string }); ok {
		return p.displayName()
	}
	return "your identity provider"
}

// oidcName is what the sign-in button calls the deployment's OpenID Connect provider.
func (s *Server) oidcName() string {
	if p, ok := s.Auth.oidc().(interface{ displayName() string }); ok {
		return p.displayName()
	}
	return "your identity provider"
}

// ssoEnforcedFor reports whether a password or GitHub sign-in has to be refused
// for a user, and the connection that refuses it. A team that has not turned
// enforcement on does not count, and neither does a team with no connection.
//
// Only ErrSSONotConfigured says there is no connection. Any other error is a read
// that did not happen. It comes back as the error with on still true, so a caller
// that skips the error still refuses: this is the only control on that path, and
// a Postgres blip must not read as consent. A build with no SSO seam at
// all is a fact about the deployment and not a failed read, so it still lets
// the password through.
//
// A connection binds only addresses in its own domain, because that is all the
// domain proof covers. Anybody else on the team was added by a manager without
// being asked, and counting them would let that manager shut any account out.
func (s *Server) ssoEnforcedFor(ctx context.Context, u auth.User) (auth.SSOConnection, bool, error) {
	st, ok := s.ssoStore()
	if !ok {
		return auth.SSOConnection{}, false, nil
	}
	ts, ok := s.teamStore()
	if !ok {
		return auth.SSOConnection{}, false, nil
	}
	teams, err := ts.ListTeamsForUser(ctx, u.ID)
	if err != nil {
		return auth.SSOConnection{}, true, err
	}
	for _, t := range teams {
		c, err := st.SSOConnectionByTeam(ctx, t.ID)
		if errors.Is(err, auth.ErrSSONotConfigured) {
			continue
		}
		if err != nil {
			return auth.SSOConnection{}, true, err
		}
		if c.Enforced && inSSODomain(u.Email, c) {
			return c, true, nil
		}
		// A GitHub org has no address domain to bind by, so it binds the people its own teams put in the team.
		if c.Enforced {
			bound, err := s.githubTeamBinds(ctx, u, c)
			if err != nil {
				return auth.SSOConnection{}, true, err
			}
			if bound {
				return c, true, nil
			}
		}
	}
	return auth.SSOConnection{}, false, nil
}

// inSSODomain reports whether an address is one the connection's domain proof covers.
func inSSODomain(email string, c auth.SSOConnection) bool {
	at := strings.LastIndex(email, "@")
	return at >= 0 && c.HDDomain != "" && auth.NormalizeDomain(email[at+1:]) == c.HDDomain
}

// recordSSOSignIn restarts a member's single sign-on clock. A failed write is
// logged and the sign-in goes ahead.
func (s *Server) recordSSOSignIn(ctx context.Context, teamID, userID string) {
	st, ok := s.ssoStore()
	if !ok {
		return
	}
	// Somebody in the domain who is not on the team has no clock to restart.
	if err := st.RecordSSOSignIn(ctx, teamID, userID, s.clock()); err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
		log.Printf("sso: recording the sign-in of %s in %s: %v", userID, teamID, err)
	}
}

// recordSSOLogin records a sign-in against the team whose verified connection
// it went through. hd is Google's hosted domain: Workspace accounts count.
func (s *Server) recordSSOLogin(ctx context.Context, provider string, u auth.User, hd string, orgConn *auth.SSOConnection) {
	// An organisation sign-in names its connection; a GitHub sign-in without one went through none.
	if orgConn != nil {
		s.recordSSOSignIn(ctx, orgConn.TeamID, u.ID)
		return
	}
	st, ok := s.ssoStore()
	at := strings.LastIndex(u.Email, "@")
	if !ok || at < 0 || provider == auth.ProviderGitHub {
		return
	}
	conn, err := st.SSOConnectionByDomain(ctx, u.Email[at+1:])
	if errors.Is(err, auth.ErrSSONotConfigured) {
		return
	}
	if err != nil {
		log.Printf("sso: recording the sign-in of %s: reading the connection: %v", u.ID, err)
		return
	}
	if conn.VerifiedAt == nil || conn.Provider != provider {
		return
	}
	if provider == auth.ProviderGoogle && (hd == "" || auth.NormalizeDomain(hd) != conn.HDDomain) {
		return
	}
	s.recordSSOSignIn(ctx, conn.TeamID, u.ID)
}

// discoverResponse tells the login screen which second step to draw for an address.
type discoverResponse struct {
	Method   string `json:"method"`
	Provider string `json:"provider,omitempty"`
}

// discoverLoginMethod answers which way in an address uses, so the login screen
// can ask for a password or send them to Google. It is unauthenticated by
// definition: it runs before anybody has a session. That makes it a user
// enumeration surface; the mitigation is the
// per-IP throttle here and nothing narrower, because a per-address budget would
// let anyone lock a real user out of reaching their own login method.
func (s *Server) discoverLoginMethod(w http.ResponseWriter, r *http.Request) {
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	password := discoverResponse{Method: "password"}
	st, ok := s.ssoStore()
	if !ok {
		writeJSON(w, http.StatusOK, password)
		return
	}
	at := strings.LastIndex(body.Email, "@")
	if at < 0 || at == len(body.Email)-1 {
		writeJSON(w, http.StatusOK, password)
		return
	}
	c, err := st.SSOConnectionByDomain(r.Context(), body.Email[at+1:])
	if failedToAsk(err, auth.ErrSSONotConfigured) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("discover: reading the domain's connection", err))
		return
	}
	// Only an enforced connection changes the way in; a configured one still takes a password. A GitHub org is no address domain.
	if err != nil || !c.Enforced || c.Provider == auth.ProviderGitHub {
		writeJSON(w, http.StatusOK, password)
		return
	}
	writeJSON(w, http.StatusOK, discoverResponse{Method: "sso", Provider: c.Provider})
}

// auditSyncRemoval records that a group sync removed userID from teamID. The row has no actor: they did not remove themselves.
func (s *Server) auditSyncRemoval(r *http.Request, teamID, userID string) {
	s.auditEvent(r, teamID, "", "", auditActionTeamMemberRemove, store.AuditOutcomeSuccess, "user", userID,
		map[string]string{"source": "group_sync"})
}

// ssoGroupRecheck bounds how long a removal takes to bite. It mirrors sessionTouchInterval, which throttles last_seen_at the same way.
const ssoGroupRecheck = 15 * time.Minute

// syncSSOGroups reconciles the caller's membership when their session has not
// been checked for fifteen minutes. It runs on the request path:
// sessions last thirty days, so a login-only check would let somebody removed
// from a Google group keep working for a month. A fresh session costs nothing, a
// stale one costs one Admin SDK call, and a failure is logged and swallowed
// because a Google outage must not log everybody out.
func (s *Server) syncSSOGroups(r *http.Request, teamID string) {
	st, ok := s.ssoStore()
	if !ok {
		return
	}
	sync, ok := s.Auth.Store.(auth.SyncStore)
	if !ok {
		return
	}
	c, err := r.Cookie(s.sessionCookieName())
	if err != nil || c.Value == "" {
		return
	}
	hash := auth.HashToken(c.Value)
	sess, err := s.Auth.Store.SessionByTokenHash(r.Context(), hash)
	if err != nil {
		return
	}
	now := time.Now()
	if sess.GroupsCheckedAt != nil && now.Sub(*sess.GroupsCheckedAt) < ssoGroupRecheck {
		return
	}
	conn, err := st.SSOConnectionByTeam(r.Context(), teamID)
	// Only a connection people sign in with owns the roster; short of that the team still holds members the directory has never heard of.
	if err != nil || conn.VerifiedAt == nil || !conn.Enforced {
		return
	}
	// Google is asked as the admin the team named. An OIDC session asks its own provider with the refresh token its sign-in was given.
	oidc := conn.Provider == auth.ProviderOIDC && sess.SignInProvider == auth.ProviderOIDC && sess.OIDCRefreshToken != ""
	if !oidc && (conn.Provider != auth.ProviderGoogle || conn.AdminSubject == "" || s.Directory == nil) {
		return
	}
	u, err := s.Auth.Store.UserByID(r.Context(), sess.UserID)
	if err != nil {
		return
	}
	dir, subject := s.Directory, conn.AdminSubject
	if oidc {
		groups, err := s.refreshOIDCGroups(r.Context(), hash, sess.OIDCRefreshToken)
		dir, subject = claimGroups(groups), conn.HDDomain
		if err != nil {
			log.Printf("sso: oidc group recheck for %s in %s: %v", u.ID, teamID, err)
			dir = nil
		} else {
			// The provider still vouches for them, whatever the membership sync below makes of it.
			s.recordSSOSignIn(r.Context(), teamID, u.ID)
		}
	}
	if dir != nil {
		res, err := auth.SyncMembership(r.Context(), roleSyncStore{sync, s}, dir, conn, teamID, u.ID, subject, u.Email, s.revokeFor(r))
		if err != nil {
			log.Printf("sso: group sync for %s in %s: %v", u.ID, teamID, err)
		}
		if res.Removed {
			s.auditSyncRemoval(r, teamID, u.ID)
		}
	}
	// The stamp goes down even on a failure, so a directory that is down is retried on a cadence and not on every request.
	if toucher, ok := s.Auth.Store.(interface {
		TouchSessionGroups(context.Context, string, time.Time) error
	}); ok {
		if err := toucher.TouchSessionGroups(r.Context(), hash, now); err != nil {
			log.Printf("sso: stamping the group check for %s: %v", u.ID, err)
		}
	}
}
