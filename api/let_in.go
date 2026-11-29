// The two ways into a deployment whose signup is closed: a superadmin lets an
// address in, or a team invite does. Both make the same account, one with no
// password that nobody has signed into, and both mail it the verification link,
// which is a login. So neither route issues a session of its own, and the mailbox
// is still the only proof of the address.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/publicsuffix"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// The door each let-in path writes into the account-created record.
const (
	signupPathLetIn  = "let_in"
	signupPathInvite = "invite"
)

// signInLinkTTL is a week and not a verification link's hour, because a
// partner reads the mail when they read it. Using it or sending another spends it.
const signInLinkTTL = 7 * 24 * time.Hour

// errHasAccount refuses a let-in on an address that already has a way in.
var errHasAccount = errors.New("that address already has an account")

// errLetInUnavailable is the 501 for a deployment with nothing to send the link with.
var errLetInUnavailable = errors.New("letting someone in needs email verification and teams switched on")

type letInRequest struct {
	Email string `json:"email"`
	// TeamName names the account's first team; blank takes defaultTeamName.
	TeamName string `json:"teamName"`
}

type letInResponse struct {
	UserID   string `json:"userId"`
	Email    string `json:"email"`
	TeamName string `json:"teamName"`
	Created  bool   `json:"created"`
}

// publicMailDomains are the providers whose domain says nothing about who the person works for.
var publicMailDomains = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "outlook.com": true, "hotmail.com": true, "live.com": true,
	"msn.com": true, "yahoo.com": true, "icloud.com": true, "me.com": true, "mac.com": true, "aol.com": true,
	"proton.me": true, "protonmail.com": true, "pm.me": true, "gmx.com": true, "gmx.de": true,
	"fastmail.com": true, "hey.com": true, "zoho.com": true, "yandex.com": true, "mail.com": true,
	"qq.com": true, "163.com": true,
}

// defaultTeamName is what a let-in account's team is called when nobody typed a
// name. An email address reads as nobody's team, so a work address gives the
// company from its domain (ana@acme.test is Acme) and a public one gives the
// part before the @.
func defaultTeamName(email string) string {
	local, domain, _ := strings.Cut(email, "@")
	if publicMailDomains[domain] {
		return local
	}
	site, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil {
		return local
	}
	company, _, _ := strings.Cut(site, ".")
	first, size := utf8.DecodeRuneInString(company)
	return string(unicode.ToUpper(first)) + company[size:]
}

// letInOn returns the team store when a let-in can work: the personal team needs
// teams, and the link needs the verification tokens and a mailer.
func (s *Server) letInOn() (auth.TeamStore, bool) {
	ts, ok := s.teamStore()
	return ts, ok && s.TeamsEnabled && s.verificationOn()
}

// pendingAccount makes an account for email, or hands back the one already there
// if nobody has ever signed into it, and created says which. Any other account
// is errHasAccount: it has a way in, and a let-in must not mail its owner a login.
func (s *Server) pendingAccount(r *http.Request, email, path string) (auth.User, bool, error) {
	id, err := auth.NewUserID()
	if err != nil {
		return auth.User{}, false, err
	}
	u := auth.User{ID: id, Email: email}
	err = s.Auth.Store.CreateUser(r.Context(), u)
	if err == nil {
		s.recordAccountCreated(r, u, path)
		return u, true, nil
	}
	if !errors.Is(err, auth.ErrEmailTaken) {
		return auth.User{}, false, err
	}
	existing, err := s.Auth.Store.UserByEmail(r.Context(), email)
	if err != nil {
		return auth.User{}, false, err
	}
	// A social login or a spent link verifies the address, and a password is a way in on its own.
	if existing.EmailVerified || existing.PasswordHash != "" {
		return existing, false, errHasAccount
	}
	return existing, false, nil
}

// sendSignInLink mails u the link that signs them in once, killing any earlier
// one first as sendVerification does. invite rides along when there is one, so
// the landing page can send them back to the team they were joining.
func (s *Server) sendSignInLink(r *http.Request, u auth.User, invite string) error {
	if err := s.Auth.Tokens.InvalidateUserTokens(r.Context(), u.ID, auth.TokenKindVerify); err != nil {
		return err
	}
	plaintext, err := s.issueToken(r.Context(), u.ID, auth.TokenKindVerify, signInLinkTTL)
	if err != nil {
		return err
	}
	link := fmt.Sprintf("%s/verify?token=%s", s.baseURL(r), url.QueryEscape(plaintext))
	if invite != "" {
		link += "&invite=" + url.QueryEscape(invite)
	}
	if err := s.Auth.Mailer.SendSignInLink(r.Context(), u.Email, link); err != nil {
		return err
	}
	// Resend keeps nothing we can read back, so this line is the record that the mail went.
	log.Printf("sign-in link sent: user=%s email=%s", u.ID, u.Email)
	return nil
}

// adminLetIn gives an address an account and mails it the sign-in link. Running
// it again on an account nobody has signed into yet sends a fresh link, which is
// how an expired one is replaced.
func (s *Server) adminLetIn(w http.ResponseWriter, r *http.Request) {
	admin, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	ts, on := s.letInOn()
	if !on {
		writeError(w, http.StatusNotImplemented, errLetInUnavailable)
		return
	}
	var body letInRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	email := auth.NormalizeEmail(body.Email)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > maxEmailLen {
		writeError(w, http.StatusBadRequest, errors.New("That doesn't look like an email address. Check it and try again."))
		return
	}

	teamName := strings.TrimSpace(body.TeamName)
	if teamName == "" {
		teamName = defaultTeamName(email)
	}

	u, created, err := s.pendingAccount(r, email, signupPathLetIn)
	if errors.Is(err, errHasAccount) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := auth.EnsurePersonalTeamOn(r.Context(), ts, u, teamName); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !created {
		// The team was named when the account was made, and renaming belongs to team settings.
		team, err := ts.GetTeam(r.Context(), u.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		teamName = team.Name
	}
	s.auditEvent(r, u.ID, admin.ID, admin.Email, auditActionAdminLetIn, store.AuditOutcomeSuccess, "user", u.ID,
		map[string]string{"created": strconv.FormatBool(created)})

	if err := s.sendSignInLink(r, u, ""); err != nil {
		log.Printf("let in: mailing the sign-in link to %s: %v", u.Email, err)
		writeError(w, http.StatusBadGateway, errors.New("the account was created, but the sign-in email didn't send. Let the address in again to resend it"))
		return
	}
	writeJSON(w, http.StatusOK, letInResponse{UserID: u.ID, Email: u.Email, TeamName: teamName, Created: created})
}

// inviteSignup makes an account for the address a pending invite names, which is
// how a partner brings colleagues in while signup is closed. It is the hook closed
// signup leaves for invites: nothing here checks SignupClosed, and the page that
// offers it belongs to the invite screen. Without a password the token proves
// nothing about that mailbox, since the owner who sent the invite holds a link
// too, so nothing here signs anyone in: the address gets the sign-in link. The
// reply is the same bare 200 whether or not the address already had an account,
// as signup's is. With a password it is joinFromInvite, which only the emailed link can reach.
func (s *Server) inviteSignup(w http.ResponseWriter, r *http.Request) {
	if !s.authLimit().byIP.allow(s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	is, _ := s.inviteStore()
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	// A password is the emailed link's own way in, which needs no mail sent: api/invites.go joinFromInvite.
	if body.Password != "" {
		s.joinFromInvite(w, r, is, strings.TrimSpace(body.Token), body.Password)
		return
	}
	ts, on := s.letInOn()
	if !on {
		writeError(w, http.StatusNotImplemented, errLetInUnavailable)
		return
	}
	token := strings.TrimSpace(body.Token)
	inv, err := is.InviteByHash(r.Context(), auth.HashToken(token))
	// An invite naming no role cannot be redeemed, so it lets nobody in either.
	if failedToAsk(err, auth.ErrInviteNotFound, authz.ErrUndefinedRole) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("invite signup: reading the invite", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("This invite has expired or was already used. Ask whoever invited you to send a new one."))
		return
	}
	email := auth.NormalizeEmail(inv.Email)
	// Per address too, so one invite cannot be turned into a stream of mail.
	if !s.authLimit().bySignupEmail.allow(email) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}

	u, _, err := s.pendingAccount(r, email, signupPathInvite)
	if errors.Is(err, errHasAccount) {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := auth.EnsurePersonalTeam(r.Context(), ts, u); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.sendSignInLink(r, u, token); err != nil {
		log.Printf("invite signup: mailing the sign-in link to %s: %v", u.Email, err)
	}
	w.WriteHeader(http.StatusOK)
}
