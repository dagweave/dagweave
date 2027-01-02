// Sign-in through the operator's own OpenID Connect provider: Okta, Entra ID,
// Keycloak, Dex, anything that publishes discovery. One client per deployment,
// set from the environment, the way the Google one is. The ID token comes
// straight back from the token endpoint over TLS on an exchange we made, so per
// OpenID Connect Core 3.1.3.7 the TLS check stands in for the signature and
// there is no JWKS to fetch. Issuer, audience and expiry are still checked.
package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// oidcDiscovery is the subset of /.well-known/openid-configuration this needs.
type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
}

// OIDCConfig is the operator's client, as the OIDC_* variables give it.
type OIDCConfig struct {
	Issuer, ClientID, ClientSecret, RedirectURL string
	// Scopes defaults to openid email profile. Okta and Dex need groups added before they send the claim; Entra refuses a scope it does not know.
	Scopes []string
	// GroupsClaim names the claim holding group names or ids. Empty means groups.
	GroupsClaim string
	// Name is what the sign-in button says, such as Okta.
	Name string
}

type oidcProvider struct {
	cfg, verify *oauth2.Config
	issuer      string
	groupsClaim string
	name        string
}

// oidcClaims is what a sign-in hands back: who, which address, and the groups the provider put on the token.
type oidcClaims struct {
	Sub    string
	Email  string
	Groups []string
	// Only there when the provider grants one, which most do for the offline_access scope.
	RefreshToken string
}

// discoverOIDC reads and checks an issuer's discovery document. Its errors name what went wrong, and the setup page shows them as they are.
func discoverOIDC(ctx context.Context, rawIssuer string) (oidcDiscovery, error) {
	issuer := strings.TrimSuffix(strings.TrimSpace(rawIssuer), "/")
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return oidcDiscovery{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return oidcDiscovery{}, unreachable(fmt.Errorf("oidc: reading discovery from %s: %w", issuer, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return oidcDiscovery{}, unreachable(fmt.Errorf("oidc: discovery at %s returned %d", issuer, resp.StatusCode))
	}
	if resp.StatusCode != http.StatusOK {
		return oidcDiscovery{}, fmt.Errorf("oidc: discovery at %s returned %d", issuer, resp.StatusCode)
	}
	var d oidcDiscovery
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return oidcDiscovery{}, fmt.Errorf("oidc: discovery at %s: %w", issuer, err)
	}
	// The spec requires an exact match, and it is what every ID token is checked against.
	if (strings.TrimSuffix(d.Issuer, "/") != issuer && !entraIssuerMatches(issuer, d.Issuer)) || d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" {
		return oidcDiscovery{}, fmt.Errorf("oidc: discovery at %s names issuer %q and endpoints %q, %q%s", issuer, d.Issuer, d.AuthorizationEndpoint, d.TokenEndpoint, entraHint(issuer, d.Issuer))
	}
	return d, nil
}

const entraLoginHost = "https://login.microsoftonline.com/"

var entraTenantID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

// entraTenantOf reads the tenant segment of a v2.0 issuer on Microsoft's login host.
func entraTenantOf(issuer string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSuffix(issuer, "/"), entraLoginHost)
	tenant, v2, found := strings.Cut(rest, "/")
	return tenant, ok && found && v2 == "v2.0"
}

// entraIssuerMatches lets an admin name their Entra tenant by domain: the document and every token name the
// tenant by id, so the id the document gives is the issuer to check tokens against.
func entraIssuerMatches(configured, discovered string) bool {
	if _, ok := entraTenantOf(configured); !ok {
		return false
	}
	id, ok := entraTenantOf(discovered)
	return ok && entraTenantID.MatchString(id)
}

// entraHint says what to enter instead when Microsoft's discovery names an issuer that cannot match.
func entraHint(configured, discovered string) string {
	if strings.HasPrefix(discovered, "https://sts.windows.net/") {
		return "; that is the Entra v1 endpoint, so enter " + strings.TrimSuffix(configured, "/") + "/v2.0"
	}
	if id, ok := entraTenantOf(discovered); ok && id == "{tenantid}" {
		return "; the common, organizations and consumers endpoints name no single tenant, so enter " + entraLoginHost + "<tenant id>/v2.0"
	}
	return ""
}

// NewOIDC reads the issuer's discovery document and builds the provider. Both
// RedirectURL and the verification callback derived from it must be registered
// on the client at the identity provider.
func NewOIDC(ctx context.Context, c OIDCConfig) (OAuthProvider, error) {
	d, err := discoverOIDC(ctx, c.Issuer)
	if err != nil {
		return nil, err
	}
	scopes := c.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "email", "profile"}
	}
	cfg := &oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		RedirectURL:  c.RedirectURL,
		Scopes:       scopes,
		Endpoint:     oauth2.Endpoint{AuthURL: d.AuthorizationEndpoint, TokenURL: d.TokenEndpoint},
	}
	verify := *cfg
	verify.RedirectURL = oidcVerifyRedirectURL(c.RedirectURL)
	groups := c.GroupsClaim
	if groups == "" {
		groups = "groups"
	}
	name := c.Name
	if name == "" {
		name = "your identity provider"
	}
	return &oidcProvider{cfg: cfg, verify: &verify, issuer: d.Issuer, groupsClaim: groups, name: name}, nil
}

// oidcVerifyRedirectURL swaps the login callback for the verification one, so one registered pair configures both.
func oidcVerifyRedirectURL(loginRedirect string) string {
	const login = "oidc/callback"
	if !strings.HasSuffix(loginRedirect, login) {
		return ""
	}
	return strings.TrimSuffix(loginRedirect, login) + "oidc/verify/callback"
}

func (o *oidcProvider) AuthCodeURL(state string) string { return o.cfg.AuthCodeURL(state) }

func (o *oidcProvider) VerifyAuthCodeURL(state string) string { return o.verify.AuthCodeURL(state) }

// Identity is the OAuthProvider half; the callback prefers claims, which also carries groups.
func (o *oidcProvider) Identity(ctx context.Context, code string) (string, string, error) {
	c, err := o.claims(ctx, o.cfg, code)
	return c.Sub, c.Email, err
}

func (o *oidcProvider) loginClaims(ctx context.Context, code string) (oidcClaims, error) {
	return o.claims(ctx, o.cfg, code)
}

func (o *oidcProvider) verifyClaims(ctx context.Context, code string) (oidcClaims, error) {
	return o.claims(ctx, o.verify, code)
}

func (o *oidcProvider) displayName() string { return o.name }

func (o *oidcProvider) issuerURL() string { return o.issuer }

func (o *oidcProvider) claims(ctx context.Context, cfg *oauth2.Config, code string) (oidcClaims, error) {
	tok, err := cfg.Exchange(ctx, code)
	if err != nil {
		return oidcClaims{}, fmt.Errorf("oidc: code exchange: %w", err)
	}
	return o.tokenClaims(tok)
}

// refreshClaims trades a refresh token for a new ID token, which carries the groups as they are now.
func (o *oidcProvider) refreshClaims(ctx context.Context, refreshToken string) (oidcClaims, error) {
	tok, err := o.cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		return oidcClaims{}, fmt.Errorf("oidc: refresh: %w", err)
	}
	return o.tokenClaims(tok)
}

func (o *oidcProvider) tokenClaims(tok *oauth2.Token) (oidcClaims, error) {
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return oidcClaims{}, errors.New("oidc: the token response carried no id_token; is openid in the scopes?")
	}
	c, err := parseIDToken(raw, o.issuer, o.cfg.ClientID, o.groupsClaim, time.Now())
	c.RefreshToken = tok.RefreshToken
	return c, err
}

// parseIDToken reads the payload of a token that came off our own TLS exchange and checks it was meant for us.
func parseIDToken(raw, issuer, clientID, groupsClaim string, now time.Time) (oidcClaims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return oidcClaims{}, errors.New("oidc: the id_token is not a JWT")
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return oidcClaims{}, fmt.Errorf("oidc: id_token payload: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return oidcClaims{}, fmt.Errorf("oidc: id_token payload: %w", err)
	}
	if iss, _ := m["iss"].(string); iss != issuer {
		return oidcClaims{}, fmt.Errorf("oidc: id_token issuer %q, want %q", iss, issuer)
	}
	var aud []string
	switch a := m["aud"].(type) {
	case string:
		aud = []string{a}
	case []any:
		for _, v := range a {
			if s, ok := v.(string); ok {
				aud = append(aud, s)
			}
		}
	}
	if !slices.Contains(aud, clientID) {
		return oidcClaims{}, errors.New("oidc: the id_token was issued to another client")
	}
	// A minute of skew either way, since the provider's clock is not ours.
	if exp, ok := m["exp"].(float64); !ok || now.After(time.Unix(int64(exp), 0).Add(time.Minute)) {
		return oidcClaims{}, errors.New("oidc: the id_token has expired")
	}
	c := oidcClaims{}
	c.Sub, _ = m["sub"].(string)
	if c.Sub == "" {
		return oidcClaims{}, errors.New("oidc: the id_token has no subject")
	}
	// Entra sends no email_verified at all, so only an explicit false withholds the address.
	// Entra's xms_edov says whether the tenant owns the address's domain; an address from a domain it does not is not proof.
	if edov, ok := m["xms_edov"].(bool); ok && !edov {
		m["email"] = nil
	}
	if verified, ok := m["email_verified"].(bool); !ok || verified {
		c.Email, _ = m["email"].(string)
	}
	// Past 200 groups Entra drops the claim and points at Graph instead. No groups would strip the person's roles, so refuse.
	if names, _ := m["_claim_names"].(map[string]any); names[groupsClaim] != nil {
		return oidcClaims{}, errors.New("oidc: this person is in more than 200 groups, so Entra sent no groups claim; limit the claim to groups assigned to the application in the app registration")
	}
	switch g := m[groupsClaim].(type) {
	case string:
		c.Groups = []string{g}
	case []any:
		for _, v := range g {
			if s, ok := v.(string); ok {
				c.Groups = append(c.Groups, s)
			}
		}
	}
	return c, nil
}

func (o *oidcProvider) redirects() []string { return []string{o.cfg.RedirectURL, o.verify.RedirectURL} }
