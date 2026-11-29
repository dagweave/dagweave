// The user-to-server half of the App. Everything else here talks to GitHub as the
// App, which can say what an installation is but never who is allowed to speak
// for it. Claiming an installation needs that second thing: the installer
// comes back from GitHub's install flow carrying a code, we exchange it for a
// user access token, and GitHub itself lists the installations that user can
// administer. Knowing an installation id gets you nothing here.
package ghapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// defaultOAuthURL is where the App's install/authorize codes are exchanged. It is
// github.com, not api.github.com, and on GitHub Enterprise Server it is the
// appliance root.
const defaultOAuthURL = "https://github.com"

// ErrOAuthUnconfigured is returned when a claim is attempted without the App's
// client id and secret, which are what the code exchange is authenticated with.
// Nothing else in this package needs them, so the App stays usable without them
// and only claiming is refused.
var ErrOAuthUnconfigured = errors.New("ghapp: GITHUB_APP_CLIENT_ID/GITHUB_APP_CLIENT_SECRET are not set, so an installation cannot be claimed")

// OAuthConfigured reports whether the code exchange has the pair it needs. It is
// the same question userToken asks, answered before anybody is sent to GitHub
// rather than after they come back holding a code we cannot spend.
func (c *Client) OAuthConfigured() bool { return c.clientID != "" && c.clientSecret != "" }

// UserInstallations exchanges an install-flow or authorization code for a user
// access token and returns the installations that user can see, via
// GET /user/installations, paginated at 100/page. The token is used once and
// never stored: it is evidence for one claim, not a credential we keep.
//
// This list is what the claim screen offers, so a page-one-only read hides the
// installation somebody came here to connect behind an admin account's hundred
// and first. Rarer than the App-level list past a hundred and the same bug.
func (c *Client) UserInstallations(ctx context.Context, code string) ([]Installation, error) {
	token, err := c.userToken(ctx, code)
	if err != nil {
		return nil, err
	}
	const perPage = 100
	insts := []Installation{}
	for page := 1; ; page++ {
		var out struct {
			Installations []struct {
				ID      int64 `json:"id"`
				Account struct {
					Login string `json:"login"`
				} `json:"account"`
			} `json:"installations"`
		}
		url := fmt.Sprintf("%s/user/installations?per_page=%d&page=%d", c.baseURL, perPage, page)
		if err := c.do(ctx, http.MethodGet, url, token, &out); err != nil {
			return nil, err
		}
		for _, i := range out.Installations {
			insts = append(insts, Installation{ID: i.ID, Account: i.Account.Login})
		}
		if len(out.Installations) < perPage {
			break
		}
	}
	return insts, nil
}

// userToken performs the OAuth code exchange. GitHub answers 200 with an error
// field rather than a status for a bad code, so the body is checked, and neither
// the code nor the secret ever reaches an error string.
func (c *Client) userToken(ctx context.Context, code string) (string, error) {
	if c.clientID == "" || c.clientSecret == "" {
		return "", ErrOAuthUnconfigured
	}
	if strings.TrimSpace(code) == "" {
		return "", errors.New("ghapp: empty authorization code")
	}
	form := url.Values{
		"client_id":     {c.clientID},
		"client_secret": {c.clientSecret},
		"code":          {code},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.oauthURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("ghapp: code exchange: %s", resp.Status)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("ghapp: code exchange: %w", err)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("ghapp: code exchange rejected: %s", out.Error)
	}
	return out.AccessToken, nil
}
