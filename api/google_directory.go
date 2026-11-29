// Reading a team's Google groups, which is a second call because Google puts no
// groups in the ID token. It goes through a service account impersonating an admin
// in the team's own domain, which is domain-wide delegation, so the token source is
// built per subject and not once. None of this can be tested against a real
// directory until that domain's super admin has authorised the service account for
// the scope.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/oauth2/jwt"
)

// The scope a domain's super admin has to authorise, and the only one asked for.
const directoryScope = "https://www.googleapis.com/auth/admin.directory.group.readonly"

const directoryEndpoint = "https://admin.googleapis.com/admin/directory/v1/groups"

// errNoAdminSubject means the team never finished configuring the sync, so it is off and not broken.
var errNoAdminSubject = errors.New("google: this team has no admin subject to read its directory as")

// googleDirectory reads groups with one service account's key.
type googleDirectory struct {
	clientEmail string
	privateKey  []byte
}

// NewGoogleDirectory builds the group reader. Both values come from one service
// account's JSON key, where private_key is a JSON string holding the newlines as
// two characters. That is what a person pastes into a .env, and jwt.Config
// cannot parse it, so undo the escaping here. A real PEM never contains a
// backslash, which is what makes this safe to do unconditionally.
func NewGoogleDirectory(clientEmail, privateKey string) *googleDirectory {
	return &googleDirectory{
		clientEmail: clientEmail,
		privateKey:  []byte(strings.ReplaceAll(privateKey, `\n`, "\n")),
	}
}

// GroupsFor returns the addresses of the groups an account belongs to. The
// subject is the admin in the team's domain that the service account acts
// as, which is that team's connection setting and not the domain itself.
func (g *googleDirectory) GroupsFor(ctx context.Context, subject, email string) ([]string, error) {
	if subject == "" {
		return nil, errNoAdminSubject
	}
	cfg := &jwt.Config{
		Email:      g.clientEmail,
		PrivateKey: g.privateKey,
		Scopes:     []string{directoryScope},
		TokenURL:   googleEndpoint.TokenURL,
		Subject:    subject,
	}
	client := cfg.Client(ctx)

	var out []string
	var page string
	for {
		q := url.Values{"userKey": {email}, "maxResults": {"200"}}
		if page != "" {
			q.Set("pageToken", page)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, directoryEndpoint+"?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		var body struct {
			// Only the address. The rest of a group record is the domain owner's data and we have no use for it.
			Groups []struct {
				Email string `json:"email"`
			} `json:"groups"`
			NextPageToken string `json:"nextPageToken"`
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("google: directory returned %d reading as %s", resp.StatusCode, subject)
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, gr := range body.Groups {
			out = append(out, gr.Email)
		}
		// A person in more than 200 groups is unusual, and paginating is three lines.
		if body.NextPageToken == "" {
			return out, nil
		}
		page = body.NextPageToken
	}
}
