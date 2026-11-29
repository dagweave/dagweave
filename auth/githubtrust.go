// Which GitHub Actions jobs a team trusts to swap their OIDC ID token for a
// short-lived dwk_ token. A rule matches the signed repository, ref and
// environment claims one by one rather than a pattern over sub, because sub is a
// string an org can reshape and a pattern over it can be widened by what a branch
// or environment is called.
package auth

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

var ErrGitHubTrustRuleNotFound = errors.New("github trust rule not found")

// GitHubTrustRule is one team's trust in one repository, optionally narrowed.
type GitHubTrustRule struct {
	ID         string
	TeamID     string
	Repository string
	// Ref is exact, or ends in "/*" to take any ref under that prefix. Empty is any ref.
	Ref string
	// Environment is exact. Empty is any job, with or without one.
	Environment string
	Scopes      []string
	CreatedBy   string
	CreatedAt   time.Time
}

// GitHubClaims are the claims of a verified GitHub Actions ID token that a rule reads.
type GitHubClaims struct {
	Repository  string
	Ref         string
	Environment string
}

var (
	githubRepoPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)
	githubRefPattern  = regexp.MustCompile(`^refs/[A-Za-z0-9._/-]+(?:/\*)?$`)
	githubEnvPattern  = regexp.MustCompile(`^[A-Za-z0-9 ._-]{1,255}$`)

	ErrBadTrustRepository  = errors.New("repository must be owner/name, for example acme/infra")
	ErrBadTrustRef         = errors.New("ref must start with refs/ and may end in /* to match everything under it, for example refs/heads/main or refs/tags/*")
	ErrBadTrustEnvironment = errors.New("environment may use letters, numbers, spaces, dots, dashes and underscores")
)

// NormalizeGitHubTrustRule trims a rule's fields and refuses any that could match
// more than it appears to.
func NormalizeGitHubTrustRule(r GitHubTrustRule) (GitHubTrustRule, error) {
	r.Repository = strings.TrimSpace(r.Repository)
	r.Ref = strings.TrimSpace(r.Ref)
	r.Environment = strings.TrimSpace(r.Environment)
	if !githubRepoPattern.MatchString(r.Repository) {
		return r, ErrBadTrustRepository
	}
	if r.Ref != "" && (!githubRefPattern.MatchString(r.Ref) || strings.Contains(r.Ref, "..") || strings.Count(r.Ref, "*") > 1) {
		return r, ErrBadTrustRef
	}
	if r.Environment != "" && !githubEnvPattern.MatchString(r.Environment) {
		return r, ErrBadTrustEnvironment
	}
	return r, nil
}

// Matches reports whether a verified job satisfies every condition on the rule.
func (r GitHubTrustRule) Matches(c GitHubClaims) bool {
	// GitHub names are case-insensitive, so Acme/Infra is the same repository.
	if r.Repository == "" || !strings.EqualFold(r.Repository, c.Repository) {
		return false
	}
	if r.Ref != "" {
		if prefix, ok := strings.CutSuffix(r.Ref, "*"); ok {
			if !strings.HasPrefix(c.Ref, prefix) || len(c.Ref) == len(prefix) {
				return false
			}
		} else if c.Ref != r.Ref {
			return false
		}
	}
	return r.Environment == "" || c.Environment == r.Environment
}

// GitHubTrustStore persists trust rules, a separate seam like APITokenStore.
type GitHubTrustStore interface {
	CreateGitHubTrustRule(ctx context.Context, r GitHubTrustRule) (string, error)
	// ListGitHubTrustRules returns a team's rules, oldest first.
	ListGitHubTrustRules(ctx context.Context, teamID string) ([]GitHubTrustRule, error)
	// DeleteGitHubTrustRule removes a rule, scoped to its team.
	DeleteGitHubTrustRule(ctx context.Context, id, teamID string) error
	// UpdateGitHubTrustRuleScopes changes what a rule's tokens may do, scoped to its
	// team. The next exchange mints with the new set.
	UpdateGitHubTrustRuleScopes(ctx context.Context, id, teamID string, scopes []string) error
}

// --- Memory implementation ---

func (m *MemoryStore) CreateGitHubTrustRule(_ context.Context, r GitHubTrustRule) (string, error) {
	if r.ID == "" {
		id, err := NewUserID()
		if err != nil {
			return "", err
		}
		r.ID = id
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.githubTrust[r.ID] = r
	return r.ID, nil
}

func (m *MemoryStore) ListGitHubTrustRules(_ context.Context, teamID string) ([]GitHubTrustRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []GitHubTrustRule{}
	for _, r := range m.githubTrust {
		if r.TeamID == teamID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) UpdateGitHubTrustRuleScopes(_ context.Context, id, teamID string, scopes []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.githubTrust[id]
	if !ok || r.TeamID != teamID {
		return ErrGitHubTrustRuleNotFound
	}
	r.Scopes = append([]string(nil), scopes...)
	m.githubTrust[id] = r
	return nil
}

func (m *MemoryStore) DeleteGitHubTrustRule(_ context.Context, id, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.githubTrust[id]
	if !ok || r.TeamID != teamID {
		return ErrGitHubTrustRuleNotFound
	}
	delete(m.githubTrust, id)
	return nil
}
