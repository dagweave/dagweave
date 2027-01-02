package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/mailer"
	"github.com/dagweave/dagweave/store"
)

// inviteStore views the auth store as an InviteStore. Both concrete stores
// implement it, so the invite routes mount alongside the team routes.
func (s *Server) inviteStore() (auth.InviteStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	is, ok := s.Auth.Store.(auth.InviteStore)
	return is, ok
}

// inviteView is a pending invite for the team-settings roster.
type inviteView struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Role      string `json:"role"`
	ExpiresAt string `json:"expiresAt"`
}

// createInvite issues a pending invite for an email to join a team with a role.
// Owner/admin only. The invite carries two links: the one in the response, for an
// owner with no mailer or a failed send to pass on, and the one in the email, which
// is the only one that proves the mailbox. "mail" in the response says which of
// sent, failed or off happened, so the screen never claims an email nobody sent.
// Inviting an owner takes an owner: acceptInvite writes the role as issued, and
// TeamInvite keeps no issuer, so this is the only place the caller's role can be
// weighed against it.
func (s *Server) createInvite(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	is, ok := s.inviteStore()
	if !ok {
		writeError(w, http.StatusInternalServerError, errors.New("invites unavailable"))
		return
	}
	teamID := r.PathValue("id")
	caller, err := s.requireTeamManager(r, ts, teamID)
	if err != nil {
		writeAuthzErr(w, err)
		return
	}

	var body struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	email := auth.NormalizeEmail(body.Email)
	role, ok := authz.ParseRole(strings.TrimSpace(body.Role))
	if email == "" || !ok {
		writeError(w, http.StatusBadRequest, errors.New("a valid email and role are required"))
		return
	}
	// Refused before a token exists, so there is nothing left to redeem later.
	if role == auth.RoleOwner && caller.Role != auth.RoleOwner {
		writeError(w, http.StatusForbidden, errAuthzDenied)
		return
	}
	pending, err := is.ListInvites(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// A second invite to one address held a second seat and left two live links.
	for _, inv := range pending {
		if inv.Email == email {
			writeError(w, http.StatusConflict, fmt.Errorf("%s already has a pending invite. Resend it from the list, or revoke it to invite them with another role.", email))
			return
		}
	}
	// The same refusal, and for the same reason: an oversold seat leaves no token.

	token, err := auth.NewInviteToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	mailToken, err := auth.NewInviteToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// CreateInvite's one sentinel needs an AcceptedAt, which this literal never sets, so everything reaching the write below is ours.
	id, err := is.CreateInvite(r.Context(), auth.TeamInvite{
		TeamID:        teamID,
		Email:         email,
		Role:          role,
		TokenHash:     auth.HashToken(token),
		MailTokenHash: auth.HashToken(mailToken),
		ExpiresAt:     time.Now().Add(auth.DefaultInviteTTL),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	link := fmt.Sprintf("%s/invite?token=%s", s.baseURL(r), url.QueryEscape(token))
	mailed := s.mailInvite(r, ts, teamID, id, email, fmt.Sprintf("%s/invite?token=%s", s.baseURL(r), url.QueryEscape(mailToken)))
	s.recordAudit(r, teamID, auditActionTeamInvite, store.AuditOutcomeSuccess, "team", teamID,
		map[string]string{"email": email, "role": role.String(), "mail": mailed})
	writeJSON(w, http.StatusOK, map[string]string{"id": id, "email": email, "role": role.String(), "link": link, "mail": mailed})
}

// resendInvite issues a pending invite fresh links and a fresh expiry and emails it
// again, for the owner who lost the link or the invitee who lost the mail. Every
// link sent before stops working. It takes no new seat, because it is the same invite.
func (s *Server) resendInvite(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	is, _ := s.inviteStore()
	teamID, inviteID := r.PathValue("id"), r.PathValue("inviteId")
	caller, err := s.requireTeamManager(r, ts, teamID)
	if err != nil {
		writeAuthzErr(w, err)
		return
	}
	var existing auth.TeamInvite
	pending, err := is.ListInvites(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, inv := range pending {
		if inv.ID == inviteID {
			existing = inv
		}
	}
	// Creating an owner invite takes an owner, and so does handing a new link to one.
	if existing.Role == auth.RoleOwner && caller.Role != auth.RoleOwner {
		writeError(w, http.StatusForbidden, errAuthzDenied)
		return
	}
	token, err := auth.NewInviteToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	mailToken, err := auth.NewInviteToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	inv, err := is.RenewInvite(r.Context(), inviteID, teamID, auth.HashToken(token), auth.HashToken(mailToken),
		time.Now().Add(auth.DefaultInviteTTL))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	link := fmt.Sprintf("%s/invite?token=%s", s.baseURL(r), url.QueryEscape(token))
	mailed := s.mailInvite(r, ts, teamID, inv.ID, inv.Email, fmt.Sprintf("%s/invite?token=%s", s.baseURL(r), url.QueryEscape(mailToken)))
	s.recordAudit(r, teamID, auditActionTeamInviteResend, store.AuditOutcomeSuccess, "team", teamID,
		map[string]string{"email": inv.Email, "role": inv.Role.String(), "mail": mailed})
	writeJSON(w, http.StatusOK, map[string]string{"id": inv.ID, "email": inv.Email, "role": inv.Role.String(), "link": link, "mail": mailed})
}

// What mailInvite reports: the mail went, a mailer refused it, or nothing here sends mail.
const (
	inviteMailSent   = "sent"
	inviteMailFailed = "failed"
	inviteMailOff    = "off"
)

// mailInvite sends the invite and says what happened. The console mailer still gets
// the call, because it is how a dev box or a test reads the link, but it reports off.
func (s *Server) mailInvite(r *http.Request, ts auth.TeamStore, teamID, inviteID, email, link string) string {
	if s.Auth.Mailer == nil {
		//failopen:allow mailInvite open=inviteMailOff 0326-the-error-that-became-an-answer.md -- nothing here sends mail, so off is the true answer and the screen hands over the link
		return inviteMailOff
	}
	inviter, _ := userFromContext(r.Context())
	// A team that cannot be read still gets an invite: requireTeamManager already proved it exists.
	teamName := teamID
	if team, err := ts.GetTeam(r.Context(), teamID); err == nil && team.Name != "" {
		teamName = team.Name
	}
	if err := s.Auth.Mailer.SendInvite(r.Context(), email, inviter.Email, teamName, link); err != nil {
		log.Printf("invite %s on team %s was not emailed: %v", inviteID, teamID, err)
		//failopen:allow mailInvite open=inviteMailFailed 0326-the-error-that-became-an-answer.md -- a refused send did not go, so failed makes the screen hand over the link rather than claim an email
		return inviteMailFailed
	}
	if !mailer.Delivers(s.Auth.Mailer) {
		return inviteMailOff
	}
	return inviteMailSent
}

// listInvites returns a team's pending invites. Owner/admin only.
func (s *Server) listInvites(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	is, _ := s.inviteStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	invites, err := is.ListInvites(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	views := make([]inviteView, 0, len(invites))
	for _, inv := range invites {
		views = append(views, inviteView{ID: inv.ID, Email: inv.Email, Role: inv.Role.String(), ExpiresAt: inv.ExpiresAt.UTC().Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, views)
}

// revokeInvite cancels a pending invite. Owner/admin only.
func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	is, _ := s.inviteStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := is.DeleteInvite(r.Context(), r.PathValue("inviteId"), teamID); err != nil {
		writeSentinelErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// acceptInvite redeems an invite token for the signed-in caller, joining them to
// the team with the invited role and to every group the invite waited in, and
// leaves their session on that team. The caller must be signed in as the invited
// email (the invite is for a specific person), so a leaked link can't be redeemed
// by someone else.
func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	is, _ := s.inviteStore()
	ts, _ := s.teamStore()
	u, _ := userFromContext(r.Context())

	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	hash := auth.HashToken(strings.TrimSpace(body.Token))
	inv, err := is.InviteByHash(r.Context(), hash)
	// An invite naming no role cannot be redeemed, the same answer as one that expired.
	if failedToAsk(err, auth.ErrInviteNotFound, authz.ErrUndefinedRole) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("accepting an invite: reading the invite", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, errInviteGone)
		return
	}
	if !strings.EqualFold(u.Email, inv.Email) {
		writeError(w, http.StatusForbidden, errors.New("This invite was sent to a different address. Sign out, then open the invite again and sign in with that address."))
		return
	}
	if !s.redeemInvite(w, r, ts, is, inv, hash, u) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"teamId": inv.TeamID})
}

// errInviteGone is every way an invite stops being redeemable, said the same way.
var errInviteGone = errors.New("This invite has expired or was already used. Ask whoever invited you to send a new one.")

// redeemInvite seats u through inv and lands their session on the team. It writes
// the refusal itself and reports whether the caller may carry on.
func (s *Server) redeemInvite(w http.ResponseWriter, r *http.Request, ts auth.TeamStore, is auth.InviteStore, inv auth.TeamInvite, hash string, u auth.User) bool {
	// Counted against members alone: this invite's own seat is the one being taken.
	err := is.AcceptInvite(r.Context(), hash, u.ID, time.Now())
	if errors.Is(err, auth.ErrInviteNotFound) {
		writeError(w, http.StatusBadRequest, errInviteGone)
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		//failopen:allow redeemInvite open=false 0326-the-error-that-became-an-answer.md -- the refusal is already written, so false stops the join
		return false
	}
	// u and not the context's actor, because the invite page's join has no session yet.
	s.auditEvent(r, inv.TeamID, u.ID, u.Email, auditActionTeamMemberAdd, store.AuditOutcomeSuccess, "user", u.ID,
		map[string]string{"role": inv.Role.String(), "via": "invite"})
	// The join has happened by now, so a pin that will not write costs a team switch, not the invite.
	if err := ts.SetDefaultTeam(r.Context(), u.ID, inv.TeamID); err != nil {
		log.Printf("invite %s accepted by %s, but the team was not made their default: %v", inv.ID, u.ID, err)
	}
	if c, err := r.Cookie(s.sessionCookieName()); err == nil && c.Value != "" {
		if err := ts.SetActiveTeam(r.Context(), auth.HashToken(c.Value), inv.TeamID); err != nil {
			log.Printf("invite %s accepted by %s, but the session was not moved onto the team: %v", inv.ID, u.ID, err)
		}
	}
	return true
}

// provesMailbox reports whether hash is a link only the invited address was sent.
// The owner holds the other one. With verification off no address is ever
// checked, so either link is as good as a signup.
func (s *Server) provesMailbox(inv auth.TeamInvite, hash string) bool {
	return (inv.MailTokenHash != "" && hash == inv.MailTokenHash) || !s.verificationOn()
}

// pendingInviteFor reads the invite a token names, writing the refusal when there is none.
func (s *Server) pendingInviteFor(w http.ResponseWriter, r *http.Request, is auth.InviteStore, hash, where string) (auth.TeamInvite, bool) {
	inv, err := is.InviteByHash(r.Context(), hash)
	if failedToAsk(err, auth.ErrInviteNotFound, authz.ErrUndefinedRole) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable(where+": reading the invite", err))
		return auth.TeamInvite{}, false
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, errInviteGone)
		//failopen:allow pendingInviteFor open=false 0326-the-error-that-became-an-answer.md -- the 503 is already written, so false stops the caller before it reads a zero invite
		return auth.TeamInvite{}, false
	}
	return inv, true
}

// inviteLookupView is what the invite page draws before anybody is signed in.
type inviteLookupView struct {
	Email    string `json:"email"`
	TeamName string `json:"teamName"`
	// Account means the address already has a way in, so the page asks for a sign-in.
	Account bool `json:"account"`
	// Direct means a password typed on the page makes the account and joins.
	Direct bool `json:"direct"`
	// SSO is set when a password won't join this team, so the page offers the provider instead.
	SSO *inviteSSO `json:"sso,omitempty"`
}

type inviteSSO struct {
	Provider string `json:"provider"`
	// Org is the GitHub organisation to sign in through.
	Org string `json:"org,omitempty"`
}

// lookupInvite tells the invite page who a token is for and what it can do. Only a
// token holder asks, and whether an address has an account is already an owner's
// to learn from Add now.
func (s *Server) lookupInvite(w http.ResponseWriter, r *http.Request) {
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	is, _ := s.inviteStore()
	ts, _ := s.teamStore()
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	hash := auth.HashToken(strings.TrimSpace(body.Token))
	inv, ok := s.pendingInviteFor(w, r, is, hash, "invite lookup")
	if !ok {
		return
	}
	team, err := ts.GetTeam(r.Context(), inv.TeamID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("invite lookup: reading the team", err))
		return
	}
	existing, err := s.Auth.Store.UserByEmail(r.Context(), auth.NormalizeEmail(inv.Email))
	if failedToAsk(err, auth.ErrUserNotFound) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("invite lookup: reading the account", err))
		return
	}
	view := inviteLookupView{
		Email:    inv.Email,
		TeamName: team.Name,
		Account:  err == nil && hasWayIn(existing),
		Direct:   s.provesMailbox(inv, hash),
	}
	conn, err := s.connectionInForce(r.Context(), inv.TeamID)
	// An account already there is asked only where the rule binds it, as on the sign-in page.
	need := err == nil && conn.Enforced
	if need && view.Account {
		need, err = s.ssoBinds(r.Context(), existing, conn)
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("invite lookup: reading the team's sign-in rule", err))
		return
	}
	if need {
		view.SSO = &inviteSSO{Provider: conn.Provider}
		if conn.Provider == auth.ProviderGitHub {
			view.SSO.Org = conn.HDDomain
		}
	}
	writeJSON(w, http.StatusOK, view)
}

// hasWayIn is an account somebody has signed into or can: verified, or with a password.
func hasWayIn(u auth.User) bool { return u.EmailVerified || u.PasswordHash != "" }

// joinFromInvite is the invite page's one step for somebody with no account: from
// the emailed link, a password makes the account, verifies the address the link
// reached, joins the team with its groups and signs them in. The owner's copy of
// the link cannot do this, because the owner could then choose the password for
// somebody else's address.
func (s *Server) joinFromInvite(w http.ResponseWriter, r *http.Request, is auth.InviteStore, token, password string) {
	ts, ok := s.teamStore()
	if !ok || !s.TeamsEnabled {
		writeError(w, http.StatusNotFound, errInviteGone)
		return
	}
	hash := auth.HashToken(token)
	inv, ok := s.pendingInviteFor(w, r, is, hash, "joining from an invite")
	if !ok {
		return
	}
	if !s.provesMailbox(inv, hash) {
		writeError(w, http.StatusForbidden, errors.New("Only the link in the invitation email can set a password. Open that one, or ask for a sign-in link here."))
		return
	}
	if len(password) < minPasswordLen {
		writeError(w, http.StatusBadRequest, errors.New("Use a password of at least 8 characters."))
		return
	}
	email := auth.NormalizeEmail(inv.Email)
	if !s.authLimit().bySignupEmail.allow(email) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	// An enforced team signs in through its SSO provider alone, so a password here would be a door it closed.
	conn, err := s.connectionInForce(r.Context(), inv.TeamID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("joining from an invite: reading the team's sign-in rule", err))
		return
	}
	if conn.Enforced {
		writeError(w, http.StatusForbidden, s.ssoEnforcedError(conn))
		return
	}
	pwHash, err := auth.Hash(password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	u, ok := s.inviteAccount(w, r, email, pwHash)
	if !ok {
		return
	}
	if err := auth.EnsurePersonalTeam(r.Context(), ts, u); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !s.redeemInvite(w, r, ts, is, inv, hash, u) {
		return
	}
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionLogin, store.AuditOutcomeSuccess, "", "",
		map[string]string{"via": "invite"})
	s.issueSession(w, r, u)
}

// inviteAccount makes the account with its password, or finishes one a superadmin
// let in that nobody has signed into. An address with a way in already is told to sign in.
func (s *Server) inviteAccount(w http.ResponseWriter, r *http.Request, email, pwHash string) (auth.User, bool) {
	id, err := auth.NewUserID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return auth.User{}, false
	}
	u := auth.User{ID: id, Email: email, PasswordHash: pwHash, EmailVerified: true}
	err = s.Auth.Store.CreateUser(r.Context(), u)
	if err == nil {
		s.recordAccountCreated(r, u, signupPathInvite)
		return u, true
	}
	if !errors.Is(err, auth.ErrEmailTaken) {
		writeError(w, http.StatusInternalServerError, err)
		return auth.User{}, false
	}
	existing, err := s.Auth.Store.UserByEmail(r.Context(), email)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("joining from an invite: reading the account", err))
		//failopen:allow inviteAccount open=false 0326-the-error-that-became-an-answer.md -- the 503 is already written, so false stops the join
		return auth.User{}, false
	}
	if hasWayIn(existing) || s.Auth.Tokens == nil {
		writeError(w, http.StatusConflict, errors.New("that address already has an account, so sign in to accept the invite"))
		//failopen:allow inviteAccount open=false 0326-the-error-that-became-an-answer.md -- the 409 is already written, so false sends them to sign in instead of making a second account
		return auth.User{}, false
	}
	if err := s.Auth.Tokens.UpdatePassword(r.Context(), existing.ID, pwHash); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		//failopen:allow inviteAccount open=false 0326-the-error-that-became-an-answer.md -- the 500 is already written, so false stops the join
		return auth.User{}, false
	}
	if err := s.Auth.Tokens.SetEmailVerified(r.Context(), existing.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		//failopen:allow inviteAccount open=false 0326-the-error-that-became-an-answer.md -- the 500 is already written, so false stops the join
		return auth.User{}, false
	}
	existing.PasswordHash, existing.EmailVerified = pwHash, true
	return existing, true
}
