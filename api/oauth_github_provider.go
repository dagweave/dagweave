package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/github"
)

// githubProvider is the real GitHub OAuthProvider, wrapping x/oauth2 and the GitHub user
// API. It is integration glue (exercised end to end only against GitHub); the
// handler logic that uses it is covered by TestGitHubOAuthLogin via a fake.
type githubProvider struct {
	cfg *oauth2.Config
}

// NewGitHubOAuth builds the GitHub OAuth provider. redirectURL must match the
// callback registered on the GitHub OAuth app (…/api/auth/github/callback).
func NewGitHubOAuth(clientID, clientSecret, redirectURL string) OAuthProvider {
	return &githubProvider{cfg: &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		Scopes:       []string{"read:user", "user:email"},
		Endpoint:     github.Endpoint,
	}}
}

func (g *githubProvider) AuthCodeURL(state string) string {
	return g.cfg.AuthCodeURL(state)
}

func (g *githubProvider) Identity(ctx context.Context, code string) (string, string, error) {
	tok, err := g.cfg.Exchange(ctx, code)
	if err != nil {
		return "", "", fmt.Errorf("github: code exchange: %w", err)
	}
	client := g.cfg.Client(ctx, tok)

	var user struct {
		ID int64 `json:"id"`
	}
	if err := fetchJSON(ctx, client, "https://api.github.com/user", &user); err != nil {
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
	if err := fetchJSON(ctx, client, "https://api.github.com/user/emails", &emails); err != nil {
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
		return fmt.Errorf("github: %s returned %d", url, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
