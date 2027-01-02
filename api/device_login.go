// dagweave login, in the shape of RFC 8628. The CLI starts a flow and polls; a
// person signed in to the browser approves the machine by its code. Approval
// does not mint anything. The poll that collects it mints an ordinary enrolment
// token for a kind=local connector, and the CLI spends that on Enroll exactly as
// `dagweave connect TOKEN` does, so the connector wire is unchanged. The approving
// session has to be a real sign-in, which is how a team's Google rule reaches a
// laptop: pasting a connector token never asks who is holding it.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

const (
	// deviceAuthTTL is how long a person has to approve, the RFC's own example.
	deviceAuthTTL = 10 * time.Minute
	// devicePollInterval is how often the CLI is told to ask.
	devicePollInterval = 5 * time.Second
	// maxMachineName bounds the one free-text field a stranger can send here.
	maxMachineName = 100
)

// A poll every five seconds is a fifth of this, so a well-behaved CLI never meets it.
const (
	deviceRatePerSec = rate.Limit(1)
	deviceBurst      = 20
	deviceLimiterMax = 8192
)

var (
	errDeviceCodeUnknown = errors.New("that code doesn't match a sign-in in progress. Check it against the one in your terminal")
	errDeviceCodeDone    = errors.New("this code has run out or has already been used. Run dagweave login again for a new one")
	errMachineNeedsSSO   = errors.New("your team signs in with Google. Sign out, sign in with Google, then approve this machine")
	errMachineNotMember  = errors.New("you're not a member of this team any more")
	errMachineRole       = errors.New("your role in this team can't run workflows, so it can't connect a machine")
)

func (s *Server) deviceLimit() *keyedLimiter {
	s.deviceThrottleOnce.Do(func() { s.deviceThrottle = newKeyedLimiter(deviceRatePerSec, deviceBurst, deviceLimiterMax) })
	return s.deviceThrottle
}

// normalizeUserCode reads a code the way a person might type it, and answers "" for anything that cannot be one.
func normalizeUserCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
		}
	}
	if b.Len() != store.UserCodeLength {
		return ""
	}
	return b.String()
}

// formatUserCode splits a code in two, which is easier to read off one screen and type into another.
func formatUserCode(code string) string {
	return code[:4] + "-" + code[4:]
}

// writeDeviceError answers the CLI the way RFC 6749 section 5.2 does, which is what RFC 8628 polls expect.
func writeDeviceError(w http.ResponseWriter, code, description string) {
	body := map[string]string{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	writeJSON(w, http.StatusBadRequest, body)
}

// startDeviceLogin is where dagweave login begins. Anyone may call it, like Enroll:
// it hands out nothing until somebody signed in approves the code.
func (s *Server) startDeviceLogin(w http.ResponseWriter, r *http.Request) {
	if !s.deviceLimit().allow("start:" + s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var body struct {
		MachineName string `json:"machine_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil {
		writeDeviceError(w, "invalid_request", "the body must be JSON")
		return
	}
	name := strings.TrimSpace(body.MachineName)
	if name == "" || len(name) > maxMachineName {
		writeDeviceError(w, "invalid_request", "machine_name is required, up to 100 characters")
		return
	}
	code, user, err := s.Connectors.CreateDeviceAuth(name, deviceAuthTTL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	verify := s.publicEndpoint(r) + "/device"
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":               code,
		"user_code":                 formatUserCode(user),
		"verification_uri":          verify,
		"verification_uri_complete": verify + "?code=" + url.QueryEscape(formatUserCode(user)),
		"expires_in":                int(deviceAuthTTL.Seconds()),
		"interval":                  int(devicePollInterval.Seconds()),
	})
}

// pollDeviceLogin is the CLI asking whether anybody has approved it yet. The one
// poll that finds it approved spends it and mints the machine.
func (s *Server) pollDeviceLogin(w http.ResponseWriter, r *http.Request) {
	if !s.deviceLimit().allow("poll:" + s.rateLimitIP(r)) {
		writeDeviceError(w, "slow_down", "")
		return
	}
	var body struct {
		DeviceCode string `json:"device_code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil || body.DeviceCode == "" {
		writeDeviceError(w, "invalid_request", "device_code is required")
		return
	}
	d, err := s.Connectors.ClaimDeviceAuth(store.HashToken(body.DeviceCode))
	if errors.Is(err, store.ErrNotFound) {
		writeDeviceError(w, "invalid_grant", "")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	expired := d.Expired(time.Now())
	switch {
	case d.Status == store.DeviceAuthDenied:
		writeDeviceError(w, "access_denied", "")
		return
	case d.Status == store.DeviceAuthNoAccount:
		writeDeviceError(w, "no_account", errNoAccount.Error())
		return
	case d.Status == store.DeviceAuthSpent:
		writeDeviceError(w, "invalid_grant", "")
		return
	case expired:
		writeDeviceError(w, "expired_token", "")
		return
	case d.Status == store.DeviceAuthPending:
		writeDeviceError(w, "authorization_pending", "")
		return
	}

	// Somebody removed between approving and this poll has no team to put a machine in.
	if _, err := s.machineMember(r.Context(), d.TeamID, d.UserID); err != nil {
		if errors.Is(err, errMachineNotMember) || errors.Is(err, errMachineRole) {
			writeDeviceError(w, "access_denied", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	id, err := s.existingMachine(d.TeamID, d.UserID, d.MachineName)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var token string
	if id != "" {
		// The same person signing the same machine in again keeps its row, so it is not a new machine.
		if s.Dispatcher != nil {
			s.Dispatcher.Revoke(id)
		}
		token, err = s.Connectors.RenewMachine(id)
	} else {
		id, token, err = s.Connectors.CreateMachine(d.TeamID, d.UserID, d.MachineName)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	email := ""
	if u, err := s.Auth.Store.UserByID(r.Context(), d.UserID); err == nil {
		email = u.Email
	}
	s.auditEvent(r, d.TeamID, d.UserID, email, auditActionMachineEnrol, store.AuditOutcomeSuccess, "connector", id,
		map[string]string{"name": d.MachineName})
	writeJSON(w, http.StatusOK, map[string]string{
		"connector_id":     id,
		"enrollment_token": token,
	})
}

// deviceLoginView is what the approval page shows about a code.
type deviceLoginView struct {
	MachineName string `json:"machineName"`
	TeamName    string `json:"teamName"`
	UserCode    string `json:"userCode"`
}

// lookupDeviceLogin shows the signed-in person which machine a code belongs to and which team it would join.
func (s *Server) lookupDeviceLogin(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pendingDeviceAuth(w, r.URL.Query().Get("code"))
	if !ok {
		return
	}
	team := s.ownerID(r)
	name := team
	if ts, ok := s.teamStore(); ok {
		if t, err := ts.GetTeam(r.Context(), team); err == nil {
			name = t.Name
		}
	}
	writeJSON(w, http.StatusOK, deviceLoginView{MachineName: d.MachineName, TeamName: name, UserCode: formatUserCode(d.UserCode)})
}

// pendingDeviceAuth reads a code a person typed, answering 404 or 410 itself when it is no longer one to decide.
func (s *Server) pendingDeviceAuth(w http.ResponseWriter, raw string) (store.DeviceAuth, bool) {
	code := normalizeUserCode(raw)
	if code == "" {
		writeError(w, http.StatusNotFound, errDeviceCodeUnknown)
		return store.DeviceAuth{}, false
	}
	d, err := s.Connectors.DeviceAuthByUserCode(code)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, errDeviceCodeUnknown)
		return store.DeviceAuth{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		//failopen:allow pendingDeviceAuth open=false 0326-the-error-that-became-an-answer.md -- the 500 is already written, so false only stops the caller
		return store.DeviceAuth{}, false
	}
	if d.Status != store.DeviceAuthPending || d.Expired(time.Now()) {
		writeError(w, http.StatusGone, errDeviceCodeDone)
		return store.DeviceAuth{}, false
	}
	return d, true
}

type deviceDecision struct {
	Code string `json:"code"`
}

// approveDeviceLogin lets the machine behind a code run and report workflows as the caller in their active team.
func (s *Server) approveDeviceLogin(w http.ResponseWriter, r *http.Request) {
	var body deviceDecision
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	d, ok := s.pendingDeviceAuth(w, body.Code)
	if !ok {
		return
	}
	u, _ := userFromContext(r.Context())
	team := s.ownerID(r)
	details := map[string]string{"name": d.MachineName, "userCode": d.UserCode}

	conn, enforced, err := s.ssoEnforcedFor(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("device: reading the team's sign-in rule", err))
		return
	}
	provider, err := s.sessionProvider(r)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("device: reading the session", err))
		return
	}
	if enforced && provider != conn.Provider {
		details["reason"] = "sso_enforced"
		s.recordAudit(r, team, auditActionMachineApprove, store.AuditOutcomeDenied, "machine", d.MachineName, details)
		writeError(w, http.StatusForbidden, errMachineNeedsSSO)
		return
	}
	if _, err := s.machineMember(r.Context(), team, u.ID); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errMachineNotMember) || errors.Is(err, errMachineRole) {
			status = http.StatusForbidden
		}
		writeError(w, status, err)
		return
	}
	if err := s.Connectors.DecideDeviceAuth(d.UserCode, store.DeviceAuthApproved, u.ID, team); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, errDeviceCodeDone)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, team, auditActionMachineApprove, store.AuditOutcomeSuccess, "machine", d.MachineName, details)
	w.WriteHeader(http.StatusNoContent)
}

// denyDeviceLogin ends a flow the caller does not recognise, and the CLI stops asking.
func (s *Server) denyDeviceLogin(w http.ResponseWriter, r *http.Request) {
	var body deviceDecision
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	d, ok := s.pendingDeviceAuth(w, body.Code)
	if !ok {
		return
	}
	u, _ := userFromContext(r.Context())
	team := s.ownerID(r)
	if err := s.Connectors.DecideDeviceAuth(d.UserCode, store.DeviceAuthDenied, u.ID, team); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, errDeviceCodeDone)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, team, auditActionMachineDeny, store.AuditOutcomeSuccess, "machine", d.MachineName,
		map[string]string{"name": d.MachineName, "userCode": d.UserCode})
	w.WriteHeader(http.StatusNoContent)
}

// existingMachine is the id of the machine userID already has in teamID under name, or "".
func (s *Server) existingMachine(teamID, userID, name string) (string, error) {
	cs, err := s.Connectors.ListConnectors(teamID)
	if err != nil {
		return "", err
	}
	for _, c := range cs {
		if c.Kind == store.ConnectorKindLocal && c.OwnerUserID == userID && c.Name == name {
			return c.ID, nil
		}
	}
	return "", nil
}

// gateMessage is the sentence inside a refusal, so the CLI can print what the browser would have shown.
func gateMessage(err error) string {
	var he *httpError
	if errors.As(err, &he) {
		return he.err.Error()
	}
	return err.Error()
}

// sessionProvider is the OAuth provider behind the caller's session cookie, blank for anything else.
func (s *Server) sessionProvider(r *http.Request) (string, error) {
	c, err := r.Cookie(s.sessionCookieName())
	if err != nil || c.Value == "" {
		return "", nil
	}
	sess, err := s.Auth.Store.SessionByTokenHash(r.Context(), auth.HashToken(c.Value))
	if err != nil {
		return "", err
	}
	return sess.SignInProvider, nil
}

// machineMember asks whether userID can have a machine in teamID: a member whose
// role may run workflows, since a machine reports runs into the team as them. It
// is asked when a machine is connected and again each time a connected one calls.
func (s *Server) machineMember(ctx context.Context, teamID, userID string) (auth.TeamMember, error) {
	ts, ok := s.teamStore()
	if !s.TeamsEnabled || !ok {
		return auth.TeamMember{}, nil
	}
	mem, err := ts.GetMembership(ctx, teamID, userID)
	if errors.Is(err, auth.ErrMemberNotFound) {
		return mem, errMachineNotMember
	}
	if err != nil {
		return mem, err
	}
	if !authz.RoleAllows(mem.Role, authz.ActionWorkflowRun) {
		return mem, errMachineRole
	}
	return mem, nil
}

// revokeMachines removes every machine userID connected to teamID, and ends any stream one of them holds.
func (s *Server) revokeMachines(r *http.Request, teamID, userID string) error {
	if s.Connectors == nil {
		return nil
	}
	ids, err := s.Connectors.RevokeMachines(teamID, userID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if s.Dispatcher != nil {
			s.Dispatcher.Revoke(id)
		}
		s.recordAudit(r, teamID, auditActionMachineRevoke, store.AuditOutcomeSuccess, "connector", id,
			map[string]string{"reason": "member_removed", "userId": userID, "email": s.actorEmail(r.Context(), userID)})
	}
	return nil
}

// revokeFor deletes somebody's shares and machines on behalf of r, in the shape a group sync calls.
func (s *Server) revokeFor(r *http.Request) func(teamID, userID string) error {
	return func(teamID, userID string) error {
		kept, err := s.releaseSynced(r, teamID, userID)
		if err != nil {
			return err
		}
		if err := s.revokeMachines(r, teamID, userID); err != nil {
			return err
		}
		// Last, so a failure above and the retry after it don't write these twice.
		for _, h := range kept {
			s.auditSynced(r, teamID, auditActionScopeKeep, h, reasonNeededByTrigger)
		}
		return nil
	}
}

// setMemberRole changes userID's role in teamID. When the new role can't run
// workflows it also ends the streams their machines hold there, and keeps the machines.
// The list comes before the change, so a failure there can be tried again. The
// streams end after it, so a machine that reconnects meets the new role.
func (s *Server) setMemberRole(ctx context.Context, st interface {
	UpdateMemberRole(ctx context.Context, teamID, userID string, role authz.Role) error
}, teamID, userID string, role authz.Role) error {
	var machines []string
	if s.Connectors != nil && s.Dispatcher != nil && !authz.RoleAllows(role, authz.ActionWorkflowRun) {
		cs, err := s.Connectors.ListConnectors(teamID)
		if err != nil {
			return err
		}
		for _, c := range cs {
			if c.Kind == store.ConnectorKindLocal && c.OwnerUserID == userID {
				machines = append(machines, c.ID)
			}
		}
	}
	if err := st.UpdateMemberRole(ctx, teamID, userID, role); err != nil {
		return err
	}
	for _, id := range machines {
		s.Dispatcher.Revoke(id)
	}
	return nil
}

// roleSyncStore is the store a group sync writes to, with its role changes made by setMemberRole.
type roleSyncStore struct {
	auth.SyncStore
	s *Server
}

func (r roleSyncStore) UpdateMemberRole(ctx context.Context, teamID, userID string, role authz.Role) error {
	return r.s.setMemberRole(ctx, r.SyncStore, teamID, userID, role)
}

// tellDeviceNoAccount lets a waiting CLI know the person who tried to approve it has no account.
func (s *Server) tellDeviceNoAccount(code string) {
	if code == "" {
		return
	}
	if err := s.Connectors.DecideDeviceAuth(code, store.DeviceAuthNoAccount, "", ""); err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("device: marking %s as having no account: %v", code, err)
	}
}

// oauthDeviceCookie holds a dagweave login code across the provider round trip, like the invite cookie.
const oauthDeviceCookie = "dagweave_oauth_device"

func (s *Server) oauthDeviceCookieName() string {
	if s.Auth.SecureCookie {
		return hostPrefix + oauthDeviceCookie
	}
	return oauthDeviceCookie
}

// oauthDeviceCookieFor carries code for ten minutes, or clears the cookie when code is empty.
func (s *Server) oauthDeviceCookieFor(code string) *http.Cookie {
	c := s.oauthStateCookieFor("", code)
	c.Name = s.oauthDeviceCookieName()
	if code == "" {
		c.MaxAge = -1
	}
	return c
}
