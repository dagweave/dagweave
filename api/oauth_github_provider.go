package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/github"
)

// githubProvider is the real GitHub OAuthProvider, wrapping x/oauth2 and the GitHub user
// API. It is integration glue (exercised end to end only against GitHub); the
// handler logic that uses it is covered by TestGitHubOAuthLogin via a fake.
type githubProvider struct {
	cfg *oauth2.Config
	// verify is the same app aimed at the organisation-check callback, since a code only exchanges against the redirect it was issued for.
	verify *oauth2.Config
	// apiBase is api.github.com, a field so a test can point it at a fake.
	apiBase string
}

// NewGitHubOAuth builds the GitHub OAuth provider. redirectURL must match the
// callback registered on the GitHub OAuth app (…/api/auth/github/callback).
func NewGitHubOAuth(clientID, clientSecret, redirectURL string) OAuthProvider {
	cfg := &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		Scopes:       []string{"read:user", "user:email"},
		Endpoint:     github.Endpoint,
	}
	// A GitHub OAuth app only accepts a redirect under its registered callback, so the check lands beneath it.
	verify := *cfg
	verify.RedirectURL = redirectURL + "/verify"
	verify.Scopes = orgScopes
	return &githubProvider{cfg: cfg, verify: &verify, apiBase: "https://api.github.com"}
}

func (g *githubProvider) AuthCodeURL(state string) string {
	return g.cfg.AuthCodeURL(state)
}

// orgScopes adds read:org to the personal scopes, which is what lets GitHub answer for a private membership and list the caller's teams.
var orgScopes = []string{"read:user", "user:email", "read:org"}

// OrgAuthCodeURL is the sign-in for somebody coming through a team's organisation. Only this one asks to read membership, so a personal sign-in never does.
func (g *githubProvider) OrgAuthCodeURL(state string) string {
	return g.cfg.AuthCodeURL(state, oauth2.SetAuthURLParam("scope", strings.Join(orgScopes, " ")))
}

// VerifyAuthCodeURL sends the admin to the check callback; the login one would sign them in and never stamp the connection.
func (g *githubProvider) VerifyAuthCodeURL(state string) string {
	return g.verify.AuthCodeURL(state)
}

// githubOrgClaims is what an organisation sign-in hands back: who, which address, whether the org counts them, and their team slugs in it.
type githubOrgClaims struct {
	Sub    string
	Email  string
	Member bool
	Teams  []string
}

// githubOrgProvider is the half of the GitHub client that can answer for an organisation.
type githubOrgProvider interface {
	OrgAuthCodeURL(state string) string
	orgClaims(ctx context.Context, code, org string, verify bool) (githubOrgClaims, error)
}

// orgClaims runs the whole sign-in against org. Only an active membership counts: a pending invitation is not one. Teams are the lowercased slugs in org alone.
func (g *githubProvider) orgClaims(ctx context.Context, code, org string, verify bool) (githubOrgClaims, error) {
	cfg := g.cfg
	if verify {
		cfg = g.verify
	}
	tok, err := cfg.Exchange(ctx, code)
	if err != nil {
		return githubOrgClaims{}, fmt.Errorf("github: code exchange: %w", err)
	}
	id, email, err := g.identityOf(ctx, cfg.Client(ctx, tok))
	if err != nil {
		return githubOrgClaims{}, err
	}
	out := githubOrgClaims{Sub: id, Email: email}
	client := cfg.Client(ctx, tok)
	org = strings.ToLower(org)
	var membership struct {
		State string `json:"state"`
	}
	err = fetchJSON(ctx, client, g.apiBase+"/user/memberships/orgs/"+url.PathEscape(org), &membership)
	var se *githubStatusError
	switch {
	case errors.As(err, &se) && se.status == http.StatusNotFound:
		return out, nil
	case errors.As(err, &se) && se.status == http.StatusForbidden:
		return out, fmt.Errorf("github: %s has not approved this app, or its token cannot read membership", org)
	case err != nil:
		return out, err
	case membership.State != "active":
		return out, nil
	}
	out.Member = true
	for page := 1; ; page++ {
		var teams []struct {
			Slug string `json:"slug"`
			Org  struct {
				Login string `json:"login"`
			} `json:"organization"`
		}
		if err := fetchJSON(ctx, client, fmt.Sprintf("%s/user/teams?per_page=100&page=%d", g.apiBase, page), &teams); err != nil {
			return out, err
		}
		for _, t := range teams {
			if strings.EqualFold(t.Org.Login, org) {
				out.Teams = append(out.Teams, strings.ToLower(t.Slug))
			}
		}
		if len(teams) < 100 {
			return out, nil
		}
	}
}

func (g *githubProvider) Identity(ctx context.Context, code string) (string, string, error) {
	tok, err := g.cfg.Exchange(ctx, code)
	if err != nil {
		return "", "", fmt.Errorf("github: code exchange: %w", err)
	}
	return g.identityOf(ctx, g.cfg.Client(ctx, tok))
}

// identityOf reads the GitHub id and the primary verified address for an authorised client.
func (g *githubProvider) identityOf(ctx context.Context, client *http.Client) (string, string, error) {
	var user struct {
		ID int64 `json:"id"`
	}
	if err := fetchJSON(ctx, client, g.apiBase+"/user", &user); err != nil {
		return "", "", err
	}

	// Resolve the email only from the primary-verified path. GitHub's /user.email
	// field carries no verified flag, so trusting it could let an attacker link a
	// spoofed/unverified address into a victim's existing password account. An
	// account with no primary-verified email returns "", and the linker refuses
	// to create or link on an empty email.
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := fetchJSON(ctx, client, g.apiBase+"/user/emails", &emails); err != nil {
		return "", "", err
	}
	var email string
	for _, e := range emails {
		if e.Primary && e.Verified {
			email = e.Email
			break
		}
	}
	return strconv.FormatInt(user.ID, 10), email, nil
}

// fetchJSONAuth is fetchJSON with an optional bearer. An empty token sends no
// Authorization header at all, so the anonymous path is unchanged.
func fetchJSONAuth(ctx context.Context, client *http.Client, url, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github: %s returned %d", url, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// githubStatusError is a non-200 from GitHub, kept so a caller can tell a 404 from a 403.
type githubStatusError struct {
	url    string
	status int
}

func (e *githubStatusError) Error() string {
	return fmt.Sprintf("github: %s returned %d", e.url, e.status)
}

func fetchJSON(ctx context.Context, client *http.Client, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &githubStatusError{url: url, status: resp.StatusCode}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// The test callback sits beneath the registered one, which is all a GitHub OAuth app takes.
func (g *githubProvider) redirects() []string { return []string{g.cfg.RedirectURL} }
