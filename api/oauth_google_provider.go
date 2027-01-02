// The real Google side, wrapping x/oauth2 and the userinfo endpoint. No
// go-oidc: the token came from an exchange we did ourselves, so userinfo over
// TLS is authoritative and there is no JWKS verification to do. A generic OIDC
// connector for another identity provider needs discovery and should not reuse this.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"golang.org/x/oauth2"
)

// Declared locally; importing x/oauth2/google, which pulls in cloud.google.com/go/compute/metadata for GCP default credentials nothing here uses.
var googleEndpoint = oauth2.Endpoint{
	AuthURL:   "https://accounts.google.com/o/oauth2/auth",
	TokenURL:  "https://oauth2.googleapis.com/token",
	AuthStyle: oauth2.AuthStyleInParams,
}

// googleUserInfo is the subset of the userinfo response this needs.
type googleUserInfo struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	// hd is the Workspace domain, absent on a personal gmail account. A team's SSO connection matches on it.
	HostedDomain string `json:"hd"`
}

type googleProvider struct {
	cfg *oauth2.Config
	// verify is the same client aimed at the domain-check callback, since a code is only exchangeable against the redirect it was issued for.
	verify *oauth2.Config
}

// NewGoogleOAuth builds the Google provider. Both redirectURL and the verification callback derived from it must be registered on the Google OAuth client.
func NewGoogleOAuth(clientID, clientSecret, redirectURL string) OAuthProvider {
	cfg := &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		Scopes:       []string{"openid", "email"},
		Endpoint:     googleEndpoint,
	}
	verify := *cfg
	verify.RedirectURL = googleVerifyRedirectURL(redirectURL)
	return &googleProvider{cfg: cfg, verify: &verify}
}

// googleVerifyRedirectURL swaps the login callback for the verification one so a single redirect URL still configures both, and gives up rather than guess on a shape it does not recognise.
func googleVerifyRedirectURL(loginRedirect string) string {
	const login = "google/callback"
	if !strings.HasSuffix(loginRedirect, login) {
		return ""
	}
	return strings.TrimSuffix(loginRedirect, login) + "sso/verify/callback"
}

func (g *googleProvider) AuthCodeURL(state string) string {
	return g.cfg.AuthCodeURL(state)
}

// VerifyAuthCodeURL sends the admin to the verification callback; the login one would sign them in and never stamp the connection.
func (g *googleProvider) VerifyAuthCodeURL(state string) string {
	return g.verify.AuthCodeURL(state)
}

// googleSignIner is a Google provider that also reports the Workspace domain on the sign-in itself.
type googleSignIner interface {
	signIn(ctx context.Context, code string) (sub, email, hd string, err error)
}

// Identity returns Google's stable subject id, and the address only when Google
// reports it verified. An unverified address comes back empty, and the linker
// refuses to create or link on that.
func (g *googleProvider) Identity(ctx context.Context, code string) (string, string, error) {
	sub, email, _, err := g.signIn(ctx, code)
	return sub, email, err
}

// signIn is Identity plus the Workspace domain, empty for a personal account.
func (g *googleProvider) signIn(ctx context.Context, code string) (string, string, string, error) {
	info, err := g.userInfo(ctx, g.cfg, code)
	if err != nil {
		return "", "", "", err
	}
	if !info.EmailVerified {
		return info.Sub, "", info.HostedDomain, nil
	}
	return info.Sub, info.Email, info.HostedDomain, nil
}

func (g *googleProvider) userInfo(ctx context.Context, cfg *oauth2.Config, code string) (googleUserInfo, error) {
	var info googleUserInfo
	tok, err := cfg.Exchange(ctx, code)
	if err != nil {
		return info, fmt.Errorf("google: code exchange: %w", err)
	}
	const endpoint = "https://openidconnect.googleapis.com/v1/userinfo"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return info, err
	}
	resp, err := cfg.Client(ctx, tok).Do(req)
	if err != nil {
		return info, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return info, fmt.Errorf("google: %s returned %d", endpoint, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return info, err
	}
	if info.Sub == "" {
		return info, fmt.Errorf("google: userinfo returned no subject id")
	}
	return info, nil
}

// HostedDomain returns the Workspace domain Google puts on the account, empty for a personal one.
func (g *googleProvider) HostedDomain(ctx context.Context, code string) (string, error) {
	// The code came back to the verification callback, so the exchange has to name that redirect.
	info, err := g.userInfo(ctx, g.verify, code)
	if err != nil {
		return "", err
	}
	return info.HostedDomain, nil
}

func (g *googleProvider) redirects() []string {
	// The test callback is empty when the login one isn't in a shape it can be derived from.
	return slices.DeleteFunc([]string{g.cfg.RedirectURL, g.verify.RedirectURL}, func(u string) bool { return u == "" })
}
