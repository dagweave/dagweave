// Proving a team really owns the domain it typed, before enforcement can be
// turned on. The admin goes to the team's provider in a popup and comes back with
// a domain: Google's hd claim, or the domain of the address an OpenID Connect
// provider vouches for. If it matches, verified_at is stamped and the enforce box
// unlocks. An OIDC sign-in also leaves its group claim behind for the mapping step.
// Without this a typo in the domain field locks a whole company out of its own
// account, and the only way back is a superadmin who has to be awake.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dagweave/dagweave/auth"
)

// ssoVerifyCookie carries the team id beside the state, since the callback is a different route with no path parameter.
// An organisation's id has organisationVerifyPrefix in front.
const ssoVerifyCookie = "dagweave_sso_verify"

// ssoVerifyProvider is the half of a provider that can start this round trip: an authorize URL aimed back here.
type ssoVerifyProvider interface {
	VerifyAuthCodeURL(state string) string
}

// hostedDomainProvider is Google's way to finish it: the Workspace domain of the account that returns.
type hostedDomainProvider interface {
	HostedDomain(ctx context.Context, code string) (string, error)
}

// oidcVerifier is the OpenID Connect way: the whole sign-in, read against the verification callback.
type oidcVerifier interface {
	verifyClaims(ctx context.Context, code string) (oidcClaims, error)
}

// ssoProof exchanges the verification code for the domain it proves and any groups it carried.
func ssoProof(ctx context.Context, p OAuthProvider, code, org string) (string, []string, error) {
	switch vp := p.(type) {
	case githubOrgProvider:
		// The org stands in for the domain: an active member proves the name, anybody else proves nothing.
		c, err := vp.orgClaims(ctx, code, org, true)
		if err != nil || !c.Member {
			return "", nil, err
		}
		return org, c.Teams, nil
	case oidcVerifier:
		c, err := vp.verifyClaims(ctx, code)
		if err != nil {
			return "", nil, err
		}
		// No verified address means nothing was proved, which reads as a mismatch.
		_, domain, _ := strings.Cut(c.Email, "@")
		return domain, c.Groups, nil
	case hostedDomainProvider:
		d, err := vp.HostedDomain(ctx, code)
		return d, nil, err
	}
	return "", nil, errors.New("this provider cannot report a domain")
}

func (s *Server) ssoVerifyCookieName() string {
	if s.Auth.SecureCookie {
		return hostPrefix + ssoVerifyCookie
	}
	return ssoVerifyCookie
}

// startSSOVerify sends the admin to the team's provider, remembering which team they were proving.
func (s *Server) startSSOVerify(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	st, ok := s.ssoStore()
	if !ok {
		writeSignInError(w, r, http.StatusNotFound, auth.ErrSSONotConfigured)
		return
	}
	teamID := r.PathValue("id")
	if err := s.requireTeamSSOEditor(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	conn, err := st.SSOConnectionByTeam(r.Context(), teamID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.redirectToSSOVerify(w, r, conn.Provider, teamID)
}

// redirectToSSOVerify sends the caller to the provider with a cookie naming whose connection target is.
func (s *Server) redirectToSSOVerify(w http.ResponseWriter, r *http.Request, provider, target string) {
	p := s.oauthProvider(provider)
	if p == nil {
		writeSignInError(w, r, http.StatusNotFound, errSSOProviderOff)
		return
	}
	// Only a provider with a verification callback here can run this.
	vp, ok := p.(ssoVerifyProvider)
	if !ok {
		writeSignInError(w, r, http.StatusNotImplemented, errors.New("this provider cannot report a hosted domain"))
		return
	}
	state, err := randomState()
	if err != nil {
		writeSignInError(w, r, http.StatusInternalServerError, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     s.ssoVerifyCookieName(),
		Value:    target + "|" + state,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.Auth.SecureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   600,
	})
	// The login client's redirect URL points at the login callback, which would sign the admin in and never stamp verified_at.
	http.Redirect(w, r, vp.VerifyAuthCodeURL(state), http.StatusFound)
}

// finishSSOVerify stamps the connection when the provider comes back with the domain the team claimed.
func (s *Server) finishSSOVerify(w http.ResponseWriter, r *http.Request) {
	st, ok := s.ssoStore()
	if !ok {
		writeSignInError(w, r, http.StatusNotFound, auth.ErrSSONotConfigured)
		return
	}
	c, err := r.Cookie(s.ssoVerifyCookieName())
	state := r.URL.Query().Get("state")
	if err != nil || c.Value == "" || state == "" {
		writeSignInError(w, r, http.StatusBadRequest, errors.New("That check didn't go through. Start the domain check again."))
		return
	}
	teamID, want, found := strings.Cut(c.Value, "|")
	if !found || want == "" || want != state {
		writeSignInError(w, r, http.StatusBadRequest, errors.New("That check didn't go through. Start the domain check again."))
		return
	}
	cleared := &http.Cookie{Name: s.ssoVerifyCookieName(), Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.Auth.SecureCookie}
	http.SetCookie(w, cleared)

	if teamID == setupVerifyTeam {
		s.finishSetupTest(w, r)
		return
	}
	// The caller has to still be a manager of the team they started this for, or an admin of the organisation.
	id, readConn, stamp, mismatch := teamID, st.SSOConnectionByTeam, st.VerifySSOConnection, errSSODomainMismatch
	if orgID, ok := strings.CutPrefix(teamID, organisationVerifyPrefix); ok {
		id, readConn, stamp, mismatch = orgID, st.SSOConnectionByOrganisation, st.VerifyOrganisationSSO, errSSOOrganisationDomainMismatch
		err = s.requireOrganisationAdmin(r, orgID)
	} else {
		ts, _ := s.teamStore()
		err = s.requireTeamSSOEditor(r, ts, teamID)
	}
	if err != nil {
		writeAuthzErr(w, err)
		return
	}
	conn, err := readConn(r.Context(), id)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	name := s.ssoProviderName(conn.Provider)
	// Read only here, past the state check, so nobody can put their own words in the pane with a link.
	q := r.URL.Query()
	if q.Get("error") != "" {
		text := providerText(q.Get("error_description"))
		if text == "" {
			text = providerText(q.Get("error"))
		}
		reason := fmt.Errorf("%s refused the sign-in.", name)
		if text != "" {
			reason = fmt.Errorf("%s said \"%s\"", name, text)
		}
		writeSSOTestFailure(w, r, http.StatusBadRequest, teamID, reason)
		return
	}
	if q.Get("refused") != "" {
		writeSSOTestFailure(w, r, http.StatusBadRequest, teamID, fmt.Errorf("Dagweave couldn't accept the response from %s.", name))
		return
	}
	code := q.Get("code")
	if code == "" {
		writeSignInError(w, r, http.StatusBadRequest, errors.New("That check didn't go through. Start the domain check again."))
		return
	}
	p := s.oauthProvider(conn.Provider)
	if p == nil {
		writeSignInError(w, r, http.StatusNotFound, errSSOProviderOff)
		return
	}
	domain, groups, err := ssoProof(r.Context(), p, code, conn.HDDomain)
	if err != nil {
		log.Printf("sso: the test sign-in for %s: %v", teamID, err)
		writeSSOTestFailure(w, r, http.StatusBadGateway, teamID, fmt.Errorf("%s signed you in, but Dagweave couldn't check the sign-in: %s", name, providerText(err.Error())))
		return
	}
	// A personal gmail account has no hd at all, which reads as a mismatch and is refused.
	if auth.NormalizeDomain(domain) != conn.HDDomain {
		writeSSOTestFailure(w, r, http.StatusBadRequest, teamID, mismatch)
		return
	}
	if err := stamp(r.Context(), id, time.Now(), groups...); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// The popup closes itself, and the pane behind it refetches when it regains focus.
	// apiCSP alone blocks every script, so this page allows its one by hash.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", verifiedPageCSP)
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html><title>Verified</title><p>Domain verified. You can close this window.<p hidden data-forget="%s"></p><script>%s</script>`,
		html.EscapeString(ssoTestKey+teamID), verifiedPageScript)
}

// ssoTestKey prefixes the browser storage key that hands a failed test's reason to the settings pane, which shares this origin.
const ssoTestKey = "dagweave-sso-test:"

const verifiedPageScript = "try{localStorage.setItem(document.querySelector('[data-forget]').dataset.forget,'')}catch(e){}window.close()"

const failedPageScript = "try{var d=document.querySelector('[data-key]').dataset;localStorage.setItem(d.key,d.result)}catch(e){}"

// scriptCSP is apiCSP plus the one script named, by hash, since apiCSP alone blocks every script.
func scriptCSP(script string) string {
	h := sha256.Sum256([]byte(script))
	return apiCSP + "; script-src 'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"
}

var verifiedPageCSP, failedPageCSP = scriptCSP(verifiedPageScript), scriptCSP(failedPageScript)

// writeSSOTestFailure is writeSignInError for the test popup, which also leaves the reason for the pane.
func writeSSOTestFailure(w http.ResponseWriter, r *http.Request, status int, target string, reason error) {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		writeError(w, status, reason)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", failedPageCSP)
	w.WriteHeader(status)
	msg := html.EscapeString(reason.Error())
	_, _ = fmt.Fprintf(w, `<!doctype html><title>Sign-in</title><p>%s</p><p><a href="/">Back to Dagweave</a></p><p hidden data-key="%s" data-result="%s"></p><script>%s</script>`,
		msg, html.EscapeString(ssoTestKey+target), msg, failedPageScript)
}

// maxProviderText bounds what a provider's error can put on the screen, in characters.
const maxProviderText = 200

// providerText is a provider's own words made safe to show: no control or direction-changing characters, and capped.
func providerText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > maxProviderText {
		s = string(r[:maxProviderText])
	}
	return strings.TrimSpace(s)
}

// ssoProviderName is the name the pane gives a provider.
func (s *Server) ssoProviderName(id string) string {
	for _, p := range s.ssoProviders() {
		if p.ID == id {
			return p.Name
		}
	}
	return "The identity provider"
}

// errSSODomainMismatch names both sides, because the usual cause is a typo in one of them.
var errSSODomainMismatch = errors.New("that account is not on the domain this team claimed")

var errSSOOrganisationDomainMismatch = errors.New("that account is not on the domain this organisation claimed")

// errSSOProviderOff is the team's connection naming a provider this server has no client for.
var errSSOProviderOff = errors.New("That sign-in provider isn't set up on this server.")
