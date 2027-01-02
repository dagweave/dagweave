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
	"sync"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// errSSODomainRequired refuses a blank domain before it can reach the store as an empty unique key.
var errSSODomainRequired = errors.New("Enter the email domain you sign in from.")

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
	// ManagedBy is the organisation whose required connection stands in for this team's own.
	ManagedBy *orgTeamView `json:"managedBy,omitempty"`
}

// ssoView is a connection as the settings panes read it. It takes a store read's two results, and no connection is an empty view.
func (s *Server) ssoView(c auth.SSOConnection, err error) (ssoConnectionView, error) {
	if errors.Is(err, auth.ErrSSONotConfigured) {
		return ssoConnectionView{TestGroups: []string{}, Providers: s.ssoProviders(), MachineSignInDays: auth.DefaultSSOSignInLimitDays}, nil
	}
	if err != nil {
		return ssoConnectionView{}, err
	}
	groups := c.TestGroups
	if groups == nil {
		groups = []string{}
	}
	return ssoConnectionView{
		Provider:     c.Provider,
		TestGroups:   groups,
		Providers:    s.ssoProviders(),
		Domain:       c.HDDomain,
		AdminSubject: c.AdminSubject,
		Verified:     c.VerifiedAt != nil,
		Enforced:     c.Enforced,

		MachineSignInDays: c.SignInLimitDays,
	}, nil
}

// ssoProviderView is one provider the server has a client for. Issuer is the discovered one, so an admin sees which identity provider it really is.
type ssoProviderView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Issuer string `json:"issuer,omitempty"`
	// Redirects are the addresses to register with the provider, in the order the pane labels them.
	Redirects []string `json:"redirects,omitempty"`
}

// ssoRoutesOn says whether this server has a provider a team can connect, which mounts the web and v1 SSO routes.
func (s *Server) ssoRoutesOn() bool {
	return s.Auth != nil && (s.Auth.Google != nil || s.githubOrgOn() || s.Auth.oidcFromEnv() || s.Auth.oidc() != nil || s.Auth.InstanceOIDC != nil || s.Auth.samlWanted())
}

func (s *Server) ssoProviders() []ssoProviderView {
	var out []ssoProviderView
	if s.Auth.Google != nil {
		out = append(out, ssoProviderView{ID: auth.ProviderGoogle, Name: "Google Workspace", Redirects: redirectsOf(s.Auth.Google)})
	}
	if p := s.Auth.oidc(); p != nil {
		v := ssoProviderView{ID: auth.ProviderOIDC, Name: s.oidcName(), Redirects: redirectsOf(s.Auth.OIDC)}
		if p, ok := p.(interface{ issuerURL() string }); ok {
			v.Issuer = p.issuerURL()
		}
		out = append(out, v)
	}
	if s.githubOrgOn() {
		out = append(out, ssoProviderView{ID: auth.ProviderGitHub, Name: "GitHub organisation", Redirects: redirectsOf(s.Auth.GitHub)})
	}
	if p := s.Auth.saml(); p != nil {
		v := ssoProviderView{ID: auth.ProviderSAML, Name: s.samlName(), Redirects: redirectsOf(s.Auth.SAML)}
		if p, ok := p.(interface{ issuerURL() string }); ok {
			v.Issuer = p.issuerURL()
		}
		out = append(out, v)
	}
	return out
}

// redirectsOf is empty for a provider that can't say.
func redirectsOf(p OAuthProvider) []string {
	if p, ok := p.(interface{ redirects() []string }); ok {
		return p.redirects()
	}
	return nil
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
	view, err := s.ssoView(st.SSOConnectionByTeam(r.Context(), teamID))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if view.ManagedBy, err = s.ssoManagedBy(r.Context(), teamID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// decodeSSOConnection reads the provider, domain and admin email a save carries, for a team or an organisation. Every error is the caller's.
func (s *Server) decodeSSOConnection(r *http.Request) (auth.SSOConnection, error) {
	var body struct {
		Provider     string `json:"provider"`
		Domain       string `json:"domain"`
		AdminSubject string `json:"adminSubject"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		return auth.SSOConnection{}, err
	}
	domain := auth.NormalizeDomain(body.Domain)
	if domain == "" {
		return auth.SSOConnection{}, errSSODomainRequired
	}
	provider := body.Provider
	if provider == "" {
		provider = auth.ProviderGoogle
	}
	// Google stays saveable without a client, as before; OIDC needs the operator's client to sign in through, and GitHub one that can read an org.
	githubOrg := provider == auth.ProviderGitHub
	if provider != auth.ProviderGoogle && (!(carriesGroups(provider) || githubOrg) || s.oauthProvider(provider) == nil || (githubOrg && !s.githubOrgOn())) {
		return auth.SSOConnection{}, errSSOProviderOff
	}
	if githubOrg && !githubOrgPattern.MatchString(domain) {
		return auth.SSOConnection{}, errSSOOrgInvalid
	}
	subject := strings.ToLower(strings.TrimSpace(body.AdminSubject))
	if githubOrg && subject != "" {
		return auth.SSOConnection{}, errSSOSubjectGitHub
	}
	// The directory read is Google's; an OIDC or SAML provider sends its groups on the sign-in.
	if carriesGroups(provider) && subject != "" {
		return auth.SSOConnection{}, errSSOSubjectClaims
	}
	// Delegation reads the directory as somebody inside the domain, so an address outside it can only fail.
	if subject != "" && !strings.HasSuffix(subject, "@"+domain) {
		return auth.SSOConnection{}, errSSOSubjectDomain
	}
	return auth.SSOConnection{Provider: provider, HDDomain: domain, AdminSubject: subject}, nil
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
	if err := s.requireTeamSSOEditor(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	c, err := s.decodeSSOConnection(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	c.TeamID = teamID
	// The store keeps the stored subject when this is blank, so saving the domain alone does not switch the sync off.
	if err := st.SaveSSOConnection(r.Context(), c); err != nil {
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
	if err := s.requireTeamSSOEditor(r, ts, teamID); err != nil {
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
		conn, err := st.SSOConnectionByTeam(r.Context(), teamID)
		var members []auth.TeamMember
		if err == nil {
			members, err = ts.ListMembers(r.Context(), teamID)
		}
		if err == nil {
			err = s.signOutSSOBound(r, conn, members)
		}
		if err != nil {
			log.Printf("503: enforcing SSO on team %s: signing its members out: %v", teamID, err)
			writeError(w, http.StatusServiceUnavailable, errSSOSignOutFailed)
			return
		}
	}
	s.getSSOConnection(w, r)
}

// signOutSSOBound ends every session of the members a connection binds, except the caller's.
func (s *Server) signOutSSOBound(r *http.Request, conn auth.SSOConnection, members []auth.TeamMember) error {
	caller, _ := userFromContext(r.Context())
	// Both auth stores implement these, and auth/tokens.go asserts the first.
	es, _ := s.Auth.Store.(auth.EndedSessionStore)
	bs, _ := s.Auth.Store.(auth.SSOBindStore)
	seen := map[string]bool{caller.ID: true}
	for _, m := range members {
		if seen[m.UserID] {
			continue
		}
		seen[m.UserID] = true
		u, err := s.Auth.Store.UserByID(r.Context(), m.UserID)
		if errors.Is(err, auth.ErrUserNotFound) {
			// No account behind the membership, so no session to end.
			continue
		}
		if err != nil {
			return err
		}
		bound, err := auth.SSOBinds(r.Context(), bs, conn, u)
		if err != nil {
			return err
		}
		if bound {
			if err := es.EndSessionsForSSO(r.Context(), u.ID, auth.SSOEnding{Provider: conn.Provider, Organisation: conn.OrganisationID != ""}); err != nil {
				return err
			}
		}
	}
	return nil
}

// decodeSSOMachineDays reads the limit a save carries. The store holds it to its range.
func decodeSSOMachineDays(r *http.Request) (int, error) {
	// A pointer, because a missing or null days must not read as 0, which is never.
	var body struct {
		Days *int `json:"days"`
	}
	err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body)
	if err != nil || body.Days == nil {
		return 0, errSSOMachineDays
	}
	return *body.Days, nil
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
	if err := s.requireTeamSSOEditor(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	days, err := decodeSSOMachineDays(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	conn, err := st.SSOConnectionByTeam(r.Context(), teamID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	err = st.SetSSOSignInLimit(r.Context(), teamID, days)
	if errors.Is(err, auth.ErrSSOSignInLimit) {
		writeError(w, http.StatusBadRequest, errSSOMachineDays)
		return
	}
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if days != conn.SignInLimitDays {
		s.recordAudit(r, teamID, auditActionSSOMachineLimit, store.AuditOutcomeSuccess, "team", teamID,
			map[string]int{"old": conn.SignInLimitDays, "new": days})
	}
	s.getSSOConnection(w, r)
}

// errSSOSignOutFailed is the 503 when enforcement went on but the sessions it should have ended did not.
var errSSOSignOutFailed = errors.New("Single sign-on is now required, but we couldn't sign everyone else out. Turn it on again to retry.")

// deleteSSOConnection drops a team's own connection, which puts its members back on passwords.
func (s *Server) deleteSSOConnection(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	st, ok := s.ssoStore()
	if !ok {
		writeError(w, http.StatusNotFound, auth.ErrSSONotConfigured)
		return
	}
	teamID := r.PathValue("id")
	if err := s.requireTeamSSOEditor(r, ts, teamID); err != nil {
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

// connectionInForce is the connection a team's members sign in through: its organisation's
// while that one is required, otherwise the team's own. It is empty when there is none.
func (s *Server) connectionInForce(ctx context.Context, teamID string) (auth.SSOConnection, error) {
	st, ok := s.ssoStore()
	if !ok {
		return auth.SSOConnection{}, nil
	}
	c, err := st.SSOConnectionInForce(ctx, teamID)
	if errors.Is(err, auth.ErrSSONotConfigured) {
		return auth.SSOConnection{}, nil
	}
	return c, err
}

// ssoBinds reports whether u has to sign in through c once it is required.
func (s *Server) ssoBinds(ctx context.Context, u auth.User, c auth.SSOConnection) (bool, error) {
	st, ok := s.Auth.Store.(auth.SSOBindStore)
	if !ok {
		return false, nil
	}
	return auth.SSOBinds(ctx, st, c, u)
}

// ssoTeams is every team c signs people in to: its own, or all of its organisation's.
func (s *Server) ssoTeams(ctx context.Context, c auth.SSOConnection) ([]string, error) {
	st, ok := s.Auth.Store.(auth.OrganisationStore)
	if c.OrganisationID == "" || !ok {
		return []string{c.TeamID}, nil
	}
	teams, err := st.OrganisationTeams(ctx, c.OrganisationID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(teams))
	for _, t := range teams {
		ids = append(ids, t.ID)
	}
	return ids, nil
}

// syncSSOTeams reconciles u's membership of every team c signs people in to. A
// failure is logged and the other teams still sync, so a store blip does not
// lock a company out.
func (s *Server) syncSSOTeams(r *http.Request, u auth.User, c auth.SSOConnection, dir auth.GroupDirectory, subject string) {
	st, ok := s.Auth.Store.(auth.SyncStore)
	if !ok {
		return
	}
	teamIDs, err := s.ssoTeams(r.Context(), c)
	if err != nil {
		log.Printf("sso: group sync for %s: listing the teams of organisation %s: %v", u.ID, c.OrganisationID, err)
		return
	}
	for _, teamID := range teamIDs {
		res, err := auth.SyncMembership(r.Context(), roleSyncStore{st, s}, dir, c, teamID, u.ID, subject, u.Email, s.revokeFor(r))
		if err != nil {
			log.Printf("sso: group sync for %s in %s: %v", u.ID, teamID, err)
		}
		if res.Removed {
			s.auditSyncRemoval(r, teamID, u.ID)
		}
	}
}

// ssoEnforcedFor reports whether a password or GitHub sign-in has to be refused
// for a user, and the connection that refuses it. A team that has not turned
// enforcement on does not count, and neither does a team with no connection.
// Where a team's organisation requires its own connection, that one is asked.
//
// Only ErrSSONotConfigured says there is no connection. Any other error is a read
// that did not happen. It comes back as the error with on still true, so a caller
// that skips the error still refuses: this is the only control on that path, and
// a Postgres blip must not read as consent. A build with no SSO seam at
// all is a fact about the deployment and not a failed read, so it still lets
// the password through.
//
// A connection binds only the people auth.SSOBinds names, because that is all its
// proof covers. Anybody else on the team was added by a manager without
// being asked, and counting them would let that manager shut any account out.
func (s *Server) ssoEnforcedFor(ctx context.Context, u auth.User) (auth.SSOConnection, bool, error) {
	ts, ok := s.teamStore()
	if !ok {
		return auth.SSOConnection{}, false, nil
	}
	teams, err := ts.ListTeamsForUser(ctx, u.ID)
	if err != nil {
		return auth.SSOConnection{}, true, err
	}
	for _, t := range teams {
		c, err := s.connectionInForce(ctx, t.ID)
		if err != nil {
			return auth.SSOConnection{}, true, err
		}
		if !c.Enforced {
			continue
		}
		bound, err := s.ssoBinds(ctx, u, c)
		if err != nil {
			return auth.SSOConnection{}, true, err
		}
		if bound {
			return c, true, nil
		}
	}
	return auth.SSOConnection{}, false, nil
}

// recordSSOSignIn restarts the single sign-on clock of a member on every team c signs
// people in to. A failed write is logged and the sign-in goes ahead.
func (s *Server) recordSSOSignIn(ctx context.Context, c auth.SSOConnection, userID string) {
	st, ok := s.ssoStore()
	if !ok {
		return
	}
	var err error
	if c.OrganisationID != "" {
		err = st.RecordOrganisationSSOSignIn(ctx, c.OrganisationID, userID, s.clock())
	} else {
		err = st.RecordSSOSignIn(ctx, c.TeamID, userID, s.clock())
	}
	// Somebody in the domain who is on no team has no clock to restart.
	if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
		log.Printf("sso: recording the sign-in of %s in %s%s: %v", userID, c.OrganisationID, c.TeamID, err)
	}
}

// recordSSOLogin records a sign-in against each verified connection in force that
// it satisfies. hd is Google's hosted domain: Workspace accounts count.
func (s *Server) recordSSOLogin(ctx context.Context, provider string, u auth.User, hd string, orgConns []auth.SSOConnection) {
	// A GitHub organisation sign-in names its connections; a GitHub sign-in without one went through none.
	for _, c := range orgConns {
		s.recordSSOSignIn(ctx, c, u.ID)
	}
	st, ok := s.ssoStore()
	at := strings.LastIndex(u.Email, "@")
	if !ok || at < 0 || provider == auth.ProviderGitHub {
		return
	}
	conns, err := st.SSOConnectionsInForceByDomain(ctx, u.Email[at+1:])
	if err != nil {
		log.Printf("sso: recording the sign-in of %s: reading the connections: %v", u.ID, err)
		return
	}
	for _, c := range conns {
		if c.VerifiedAt == nil || c.Provider != provider {
			continue
		}
		if provider == auth.ProviderGoogle && (hd == "" || auth.NormalizeDomain(hd) != c.HDDomain) {
			continue
		}
		s.recordSSOSignIn(ctx, c, u.ID)
	}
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
	conns, err := st.SSOConnectionsInForceByDomain(r.Context(), body.Email[at+1:])
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("discover: reading the domain's connection", err))
		return
	}
	// Only an enforced connection changes the way in; a configured one still takes a password. A GitHub org is no address domain.
	for _, c := range conns {
		if c.Enforced && c.Provider != auth.ProviderGitHub {
			writeJSON(w, http.StatusOK, discoverResponse{Method: "sso", Provider: c.Provider})
			return
		}
	}
	writeJSON(w, http.StatusOK, password)
}

// auditSyncRemoval records that a group sync removed userID from teamID. The row has no actor: they did not remove themselves.
func (s *Server) auditSyncRemoval(r *http.Request, teamID, userID string) {
	s.auditEvent(r, teamID, "", "", auditActionTeamMemberRemove, store.AuditOutcomeSuccess, "user", userID,
		map[string]string{"source": "group_sync"})
}

// ssoGroupRecheck bounds how long a removal takes to bite. It mirrors sessionTouchInterval, which throttles last_seen_at the same way.
const ssoGroupRecheck = 15 * time.Minute

// askOnce is a directory asked at most once, however many teams are synced from it.
type askOnce func() ([]string, error)

func (a askOnce) GroupsFor(context.Context, string, string) ([]string, error) { return a() }

// syncSSOGroups reconciles the caller's membership when their session has not
// been checked for fifteen minutes. It runs on the request path:
// sessions last thirty days, so a login-only check would let somebody removed
// from a Google group keep working for a month. A fresh session costs nothing, a
// stale one costs one Admin SDK call, and a failure is logged and swallowed
// because a Google outage must not log everybody out.
func (s *Server) syncSSOGroups(r *http.Request, teamID string) {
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
	conn, err := s.connectionInForce(r.Context(), teamID)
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
	if oidc {
		groups, err := s.refreshOIDCGroups(r.Context(), hash, sess.OIDCRefreshToken)
		if err != nil {
			log.Printf("sso: oidc group recheck for %s in %s: %v", u.ID, teamID, err)
		} else {
			s.syncSSOTeams(r, u, conn, claimGroups(groups), conn.HDDomain)
			// The provider still vouches for them, whatever the membership sync made of it.
			s.recordSSOSignIn(r.Context(), conn, u.ID)
		}
	} else {
		dir := askOnce(sync.OnceValues(func() ([]string, error) {
			return s.Directory.GroupsFor(r.Context(), conn.AdminSubject, u.Email)
		}))
		s.syncSSOTeams(r, u, conn, dir, conn.AdminSubject)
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
