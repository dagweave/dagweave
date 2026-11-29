// The instance admin's setup page: the OpenID Connect client for the whole install, saved in
// the database and switched on without a Helm upgrade, and a list of what else the install
// still needs. The OIDC_* variables configure the same client and win when they are set.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// setupVerifyTeam stands where a team id does in the verification cookie, so the shared callback can tell this round trip apart. A team id is a UUID and never looks like it.
const setupVerifyTeam = "@instance"

var errSetupNoStore = errors.New("This server keeps no setup in its database.")

func (s *Server) setupStore() (auth.InstanceOIDCStore, bool) {
	if s.Auth == nil || s.Auth.InstanceOIDC == nil {
		//failopen:allow setupStore open=nil 0326-the-error-that-became-an-answer.md -- no store means the caller answers 404, so nothing is read or changed
		return nil, false
	}
	return s.Auth.InstanceOIDC, true
}

func (s *Server) appBase() string { return strings.TrimRight(s.Auth.BaseURL, "/") }

// redirectURIs are the two addresses the client has to have registered at the identity provider.
func (s *Server) redirectURIs() []string {
	b := s.appBase()
	return []string{b + "/api/auth/oidc/callback", b + "/api/auth/oidc/verify/callback"}
}

// buildInstanceOIDC makes a provider from the saved fields, which reads the issuer's discovery.
func (s *Server) buildInstanceOIDC(ctx context.Context, c auth.InstanceOIDC) (OAuthProvider, error) {
	if s.appBase() == "" {
		return nil, errors.New("APP_BASE_URL is not set, so there is no address for the provider to send people back to.")
	}
	return NewOIDC(ctx, OIDCConfig{
		Issuer: c.Issuer, ClientID: c.ClientID, ClientSecret: c.ClientSecret,
		RedirectURL: s.appBase() + "/api/auth/oidc/callback",
		Scopes:      strings.Fields(c.Scopes), GroupsClaim: c.GroupsClaim, Name: c.Name,
	})
}

// LoadInstanceOIDC puts the saved client live when it was enforced, which is what a restart does for it.
func (s *Server) LoadInstanceOIDC(ctx context.Context) error {
	st, ok := s.setupStore()
	if !ok {
		return nil
	}
	c, err := st.InstanceOIDC(ctx)
	if errors.Is(err, auth.ErrInstanceOIDCNotConfigured) || (err == nil && !c.Enforced) {
		return nil
	}
	if err != nil {
		return err
	}
	p, err := s.buildInstanceOIDC(ctx, c)
	if err != nil {
		return err
	}
	s.Auth.setLiveOIDC(p)
	return nil
}

type setupConfigView struct {
	Issuer      string `json:"issuer"`
	ClientID    string `json:"clientId"`
	HasSecret   bool   `json:"hasSecret"`
	Name        string `json:"name"`
	Scopes      string `json:"scopes"`
	GroupsClaim string `json:"groupsClaim"`
}

type setupMapping struct {
	TeamID    string `json:"teamId"`
	TeamName  string `json:"teamName"`
	GroupName string `json:"groupName"`
	Role      string `json:"role"`
}

type setupGroupView struct {
	Group    string         `json:"group"`
	Mappings []setupMapping `json:"mappings"`
}

type setupStateView struct {
	// EnvManaged is true when OIDC_ISSUER is set, which wins over anything saved here.
	EnvManaged   bool             `json:"envManaged"`
	Config       *setupConfigView `json:"config"`
	RedirectURIs []string         `json:"redirectUris"`
	Tested       bool             `json:"tested"`
	TestedAt     *time.Time       `json:"testedAt,omitempty"`
	TestedEmail  string           `json:"testedEmail,omitempty"`
	Enforced     bool             `json:"enforced"`
	Live         bool             `json:"live"`
	// Groups is what the last test sign-in carried, each with the team group it lands in and the role that group gives.
	Groups []setupGroupView `json:"groups"`
}

func (s *Server) setupState(ctx context.Context, st auth.InstanceOIDCStore) (setupStateView, error) {
	v := setupStateView{EnvManaged: s.Auth.oidcFromEnv(), RedirectURIs: s.redirectURIs(), Groups: []setupGroupView{}}
	v.Live = s.Auth.oidc() != nil
	c, err := st.InstanceOIDC(ctx)
	if errors.Is(err, auth.ErrInstanceOIDCNotConfigured) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	v.Config = &setupConfigView{Issuer: c.Issuer, ClientID: c.ClientID, HasSecret: c.ClientSecret != "", Name: c.Name, Scopes: c.Scopes, GroupsClaim: c.GroupsClaim}
	v.Tested, v.TestedAt, v.TestedEmail, v.Enforced = c.Tested(), c.TestedAt, c.TestedEmail, c.Enforced
	if !v.Tested {
		return v, nil
	}
	maps, err := st.IDPGroupMappings(ctx)
	if err != nil {
		return v, err
	}
	for _, g := range c.TestGroups {
		gv := setupGroupView{Group: g, Mappings: []setupMapping{}}
		for _, m := range maps {
			// The sync matches a claim lowercased against the stored id, so the preview does too.
			if m.IDPGroupID == strings.ToLower(strings.TrimSpace(g)) {
				gv.Mappings = append(gv.Mappings, setupMapping{TeamID: m.TeamID, TeamName: m.TeamName, GroupName: m.GroupName, Role: m.Role.String()})
			}
		}
		v.Groups = append(v.Groups, gv)
	}
	return v, nil
}

func (s *Server) getSetup(w http.ResponseWriter, r *http.Request) {
	st, ok := s.setupStore()
	if !ok {
		writeError(w, http.StatusNotFound, errSetupNoStore)
		return
	}
	v, err := s.setupState(r.Context(), st)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// setupDiscover reads an issuer's discovery document and answers with what it says, or the exact error, without saving anything.
func (s *Server) setupDiscover(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Issuer string `json:"issuer"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	d, err := discoverOIDC(r.Context(), req.Issuer)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "issuer": d.Issuer, "authorizationEndpoint": d.AuthorizationEndpoint, "tokenEndpoint": d.TokenEndpoint})
}

func (s *Server) putSetupOIDC(w http.ResponseWriter, r *http.Request) {
	st, ok := s.setupStore()
	if !ok {
		writeError(w, http.StatusNotFound, errSetupNoStore)
		return
	}
	var req struct {
		Issuer       string `json:"issuer"`
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
		Name         string `json:"name"`
		Scopes       string `json:"scopes"`
		GroupsClaim  string `json:"groupsClaim"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	c := auth.InstanceOIDC{
		Issuer: strings.TrimSpace(req.Issuer), ClientID: strings.TrimSpace(req.ClientID), ClientSecret: req.ClientSecret,
		Name: strings.TrimSpace(req.Name), Scopes: strings.Join(strings.Fields(req.Scopes), " "), GroupsClaim: strings.TrimSpace(req.GroupsClaim),
	}
	// A blank secret keeps the saved one, so the page never has to hold it.
	if old, err := st.InstanceOIDC(r.Context()); err == nil && c.ClientSecret == "" {
		c.ClientSecret = old.ClientSecret
	}
	if c.Issuer == "" || c.ClientID == "" || c.ClientSecret == "" {
		writeError(w, http.StatusBadRequest, errors.New("The issuer, client ID and client secret are all needed."))
		return
	}
	if _, err := s.buildInstanceOIDC(r.Context(), c); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := st.SaveInstanceOIDC(r.Context(), c); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// Changed fields drop the enforcement, so the provider that was live on the old ones goes too.
	if saved, err := st.InstanceOIDC(r.Context()); err == nil && !saved.Enforced {
		s.Auth.setLiveOIDC(nil)
	}
	s.recordAudit(r, "", auditActionSetupOIDCSave, store.AuditOutcomeSuccess, "instance_oidc", "", map[string]string{"issuer": c.Issuer, "clientId": c.ClientID})
	s.getSetup(w, r)
}

// startSetupTest sends the admin to the identity provider in a popup, to sign in with the saved client.
func (s *Server) startSetupTest(w http.ResponseWriter, r *http.Request) {
	st, ok := s.setupStore()
	if !ok {
		writeSignInError(w, r, http.StatusNotFound, errSetupNoStore)
		return
	}
	c, err := st.InstanceOIDC(r.Context())
	if err != nil {
		writeSignInError(w, r, http.StatusBadRequest, err)
		return
	}
	p, err := s.buildInstanceOIDC(r.Context(), c)
	if err != nil {
		writeSignInError(w, r, http.StatusBadGateway, err)
		return
	}
	state, err := randomState()
	if err != nil {
		writeSignInError(w, r, http.StatusInternalServerError, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.ssoVerifyCookieName(), Value: setupVerifyTeam + "|" + state, Path: "/",
		HttpOnly: true, Secure: s.Auth.SecureCookie, SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	http.Redirect(w, r, p.(ssoVerifyProvider).VerifyAuthCodeURL(state), http.StatusFound)
}

// finishSetupTest is the other end of the popup: it reads the sign-in and keeps the groups it carried.
func (s *Server) finishSetupTest(w http.ResponseWriter, r *http.Request) {
	u, ok, err := s.currentUser(r)
	if err != nil || !ok || !s.isInstanceAdmin(u) {
		//failopen:allow finishSetupTest open=404 0326-the-error-that-became-an-answer.md -- a store fault reads as nobody signed in, and gets the same bare 404 a stranger gets
		http.NotFound(w, r)
		return
	}
	st, ok := s.setupStore()
	code := r.URL.Query().Get("code")
	if !ok || code == "" {
		writeSignInError(w, r, http.StatusBadRequest, errors.New("That test didn't go through. Start it again."))
		return
	}
	c, err := st.InstanceOIDC(r.Context())
	if err != nil {
		writeSignInError(w, r, http.StatusBadRequest, err)
		return
	}
	p, err := s.buildInstanceOIDC(r.Context(), c)
	if err != nil {
		writeSignInError(w, r, http.StatusBadGateway, err)
		return
	}
	claims, err := p.(oidcVerifier).verifyClaims(r.Context(), code)
	if err != nil {
		s.recordAudit(r, "", auditActionSetupOIDCTest, store.AuditOutcomeFailure, "instance_oidc", "", nil)
		writeSignInError(w, r, http.StatusBadGateway, err)
		return
	}
	if err := st.RecordInstanceOIDCTest(r.Context(), c.Fingerprint(), claims.Email, claims.Groups, time.Now()); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, "", auditActionSetupOIDCTest, store.AuditOutcomeSuccess, "instance_oidc", "", map[string]int{"groups": len(claims.Groups)})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", verifiedPageCSP)
	_, _ = w.Write([]byte(`<!doctype html><title>Tested</title><p>Sign-in worked. You can close this window.<script>` + verifiedPageScript + `</script>`))
}

func (s *Server) putSetupEnforced(w http.ResponseWriter, r *http.Request) {
	st, ok := s.setupStore()
	if !ok {
		writeError(w, http.StatusNotFound, errSetupNoStore)
		return
	}
	var req struct {
		Enforced bool `json:"enforced"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Enforced && s.Auth.oidcFromEnv() {
		writeError(w, http.StatusConflict, errors.New("OIDC_ISSUER is set on the server and takes the place of this page. Remove it from the chart values to manage sign-in here."))
		return
	}
	if err := st.SetInstanceOIDCEnforced(r.Context(), req.Enforced); err != nil {
		if errors.Is(err, auth.ErrInstanceOIDCNotTested) || errors.Is(err, auth.ErrInstanceOIDCNotConfigured) {
			//failopen:allow putSetupEnforced open=409 0326-the-error-that-became-an-answer.md -- the refusal is written and the setting is unchanged
			writeError(w, http.StatusConflict, err)
			return
		}
		writeSentinelErr(w, err)
		return
	}
	if req.Enforced {
		c, err := st.InstanceOIDC(r.Context())
		if err == nil {
			var p OAuthProvider
			if p, err = s.buildInstanceOIDC(r.Context(), c); err == nil {
				s.Auth.setLiveOIDC(p)
			}
		}
		if err != nil {
			_ = st.SetInstanceOIDCEnforced(r.Context(), false)
			writeError(w, http.StatusBadGateway, err)
			return
		}
	} else {
		s.Auth.setLiveOIDC(nil)
	}
	s.recordAudit(r, "", auditActionSetupOIDCEnforce, store.AuditOutcomeSuccess, "instance_oidc", "", map[string]bool{"enforced": req.Enforced})
	s.getSetup(w, r)
}

type setupCheck struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// setupChecks names each prerequisite and why it fails. The order is the order an install needs them in.
func (s *Server) setupChecks(ctx context.Context) []setupCheck {
	out := []setupCheck{s.checkAppURL(), s.checkArtifactURL(), s.checkConnector(), s.checkLoki(ctx), s.checkProvider(ctx)}
	if s.Auth.samlWanted() {
		out = append(out, s.checkSAML())
	}
	return out
}

func (s *Server) checkSAML() setupCheck {
	c := setupCheck{ID: "saml", Name: "SAML provider"}
	if err := s.Auth.bootErr(&s.Auth.samlBoot); err != nil && s.Auth.SAML == nil {
		c.Detail = "SAML_IDP_METADATA_URL is set, but sign-in through it is off: " + err.Error()
		return c
	}
	c.OK, c.Detail = true, "Set by SAML_IDP_METADATA_URL."
	if p, ok := s.Auth.saml().(interface{ issuerURL() string }); ok {
		c.Detail = p.issuerURL()
	}
	return c
}

func (s *Server) checkAppURL() setupCheck {
	c := setupCheck{ID: "appUrl", Name: "App URL"}
	u, err := url.Parse(s.appBase())
	switch {
	case s.appBase() == "":
		c.Detail = "APP_BASE_URL is empty. Set appUrl in the chart values to the https address people open dagweave on."
	case err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http"):
		c.Detail = fmt.Sprintf("APP_BASE_URL is %q, which is not an address with a scheme and a host.", s.appBase())
	case u.Scheme != "https" && u.Hostname() != "localhost" && !strings.HasSuffix(u.Hostname(), ".localhost") && u.Hostname() != "127.0.0.1":
		c.Detail = fmt.Sprintf("APP_BASE_URL is %s. Identity providers and secure cookies need https.", s.appBase())
	default:
		c.OK, c.Detail = true, s.appBase()
	}
	return c
}

func (s *Server) checkArtifactURL() setupCheck {
	c := setupCheck{ID: "artifactUrl", Name: "Artifact URL"}
	a, aerr := url.Parse(s.ArtifactOrigin)
	b, _ := url.Parse(s.appBase())
	switch {
	case s.ArtifactOrigin == "":
		c.Detail = "ARTIFACT_ORIGIN is empty, so artifacts stay download links. Set artifactUrl in the chart values to a host of its own."
	case aerr != nil || a.Host == "":
		c.Detail = fmt.Sprintf("ARTIFACT_ORIGIN is %q, which is not an address with a host.", s.ArtifactOrigin)
	case b != nil && strings.EqualFold(a.Host, b.Host):
		c.Detail = "ARTIFACT_ORIGIN is on the same host as the app, so an artifact's HTML would run as the app. Give artifacts a host of their own."
	default:
		c.OK, c.Detail = true, s.ArtifactOrigin
	}
	return c
}

func (s *Server) checkConnector() setupCheck {
	c := setupCheck{ID: "connector", Name: "Connector"}
	adm, has := s.Store.(store.AdminStore)
	if !has {
		c.Detail = "This server's store cannot count connectors."
		return c
	}
	counts, err := adm.ConnectorCountsByStatus()
	switch {
	case err != nil:
		c.Detail = "Reading connectors failed: " + err.Error()
	case counts[store.ConnectorStatusOnline] > 0:
		c.OK, c.Detail = true, fmt.Sprintf("%d online", counts[store.ConnectorStatusOnline])
	case len(counts) == 0:
		c.Detail = "No connector is enrolled. Install the connector chart, or leave installConnector true."
	default:
		c.Detail = "A connector is enrolled but none is online. Check the connector pods and that they reach the app URL."
	}
	return c
}

func (s *Server) checkLoki(ctx context.Context) setupCheck {
	c := setupCheck{ID: "loki", Name: "Loki"}
	if s.LokiURL == "" {
		c.Detail = "LOKI_URL is empty, so run logs are not stored. Set server.lokiUrl in the chart values."
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.LokiURL, "/")+"/ready", nil)
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.Detail = fmt.Sprintf("%s did not answer: %v", s.LokiURL, err)
		return c
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		c.Detail = fmt.Sprintf("%s/ready answered %d.", strings.TrimRight(s.LokiURL, "/"), resp.StatusCode)
		return c
	}
	c.OK, c.Detail = true, s.LokiURL
	return c
}

func (s *Server) checkProvider(ctx context.Context) setupCheck {
	c := setupCheck{ID: "provider", Name: "Sign-in provider"}
	if s.Auth.oidcFromEnv() {
		if err := s.Auth.bootErr(&s.Auth.envOIDC); err != nil && s.Auth.OIDC == nil {
			c.Detail = "OIDC_ISSUER is set, but sign-in through it is off: " + err.Error()
			return c
		}
		c.OK, c.Detail = true, "Set by OIDC_ISSUER."
		return c
	}
	st, ok := s.setupStore()
	if !ok {
		c.Detail = errSetupNoStore.Error()
		return c
	}
	cfg, err := st.InstanceOIDC(ctx)
	switch {
	case errors.Is(err, auth.ErrInstanceOIDCNotConfigured):
		c.Detail = "No provider is saved. Paste an issuer and client under Sign-in."
	case err != nil:
		c.Detail = err.Error()
	case !cfg.Tested():
		c.Detail = "The saved provider has no test sign-in against its current settings."
	case !cfg.Enforced:
		c.Detail = "The provider is tested but not turned on."
	case s.Auth.oidc() == nil:
		s.Auth.oidcMu.RLock()
		err := s.Auth.oidcLiveErr
		s.Auth.oidcMu.RUnlock()
		c.Detail = "The provider is turned on, but sign-in through it is off"
		if err != nil {
			c.Detail += ": " + err.Error()
		}
	default:
		c.OK, c.Detail = true, cfg.Issuer
	}
	return c
}

func (s *Server) getSetupChecks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"checks": s.setupChecks(r.Context())})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return false
	}
	return true
}
