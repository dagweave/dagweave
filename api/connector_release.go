// Where the connector self-update target comes from when no operator pin is set.
// A connector reports its `git describe` string and its build publishes an image
// tag of exactly that string, so a release tag is directly usable as a target and
// the version compare in selfUpdateDirective can converge.
//
// Polling avoids the two failure modes of a static CONNECTOR_TARGET_VERSION: the
// restart per release, and the pin that outlives what it pointed at.
package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultConnectorReleaseRepo is the repository whose releases name the target.
	DefaultConnectorReleaseRepo = "dagweave/connector"
	// DefaultGitHubAPIBase is the API root the release lookup uses.
	DefaultGitHubAPIBase = "https://api.github.com"
	// ConnectorReleasePoll is how often the target is refreshed.
	ConnectorReleasePoll = 15 * time.Minute
	// releaseFetchTimeout stops a hung endpoint wedging the poll loop.
	releaseFetchTimeout = 10 * time.Second
)

// ReleaseTokenSource mints a token the release lookup can read a private repo
// with. ghapp.Client satisfies it. ok is false when the App cannot reach the
// repo, which is not an error: the caller then asks anonymously, as it always did.
type ReleaseTokenSource interface {
	RepoInstallationToken(ctx context.Context, owner, name string) (string, bool, error)
}

// latestConnectorRelease returns the tag of the newest published release of repo.
//
// An anonymous lookup of a private repo gets 404, and the poll would never set a
// target. tok is the GitHub App the server already runs, so a private connector
// repo or fork needs no new secret.
func latestConnectorRelease(ctx context.Context, client *http.Client, apiBase, repo string, tok ReleaseTokenSource) (string, error) {
	var rel struct {
		TagName string `json:"tag_name"`
	}
	url := strings.TrimSuffix(apiBase, "/") + "/repos/" + repo + "/releases/latest"
	// A token failure is not fatal. 404-anonymous is the behaviour we already had,
	// and a poll that stops trying because the App had a bad minute is worse.
	bearer := ""
	if tok != nil {
		if owner, name, found := strings.Cut(repo, "/"); found {
			if s, ok, err := tok.RepoInstallationToken(ctx, owner, name); err == nil && ok {
				bearer = s
			}
		}
	}
	if err := fetchJSONAuth(ctx, client, url, bearer, &rel); err != nil {
		return "", err
	}
	tag := strings.TrimSpace(rel.TagName)
	if tag == "" {
		return "", errors.New("latest release carries no tag_name")
	}
	return tag, nil
}

// PollReleaseTarget follows the latest published release until ctx ends; a failed lookup leaves the previous target standing.
func (s *ConnectorService) PollReleaseTarget(ctx context.Context, apiBase, repo string, every time.Duration, tok ReleaseTokenSource) {
	client := &http.Client{Timeout: releaseFetchTimeout}
	for {
		tag, err := latestConnectorRelease(ctx, client, apiBase, repo, tok)
		switch {
		case err != nil:
			log.Printf("connector release poll (%s): %v", repo, err)
		case s.setReleaseTarget(tag):
			log.Printf("connector self-update target is now %s (latest %s release)", tag, repo)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// setReleaseTarget caches tag and reports whether it moved, so a steady poll logs once per release.
func (s *ConnectorService) setReleaseTarget(tag string) bool {
	old := s.releaseTarget.Swap(&tag)
	return old == nil || *old != tag
}

// targetVersion is what connectors are steered to: the operator pin wins, else the latest release, else nothing.
func (s *ConnectorService) targetVersion() string {
	if s.TargetVersion != "" {
		return s.TargetVersion
	}
	if tag := s.releaseTarget.Load(); tag != nil {
		return *tag
	}
	return ""
}
