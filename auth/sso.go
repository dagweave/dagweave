// A team's Google connection, and the seam over it. One connection per team,
// matched on the hd claim Google returns. SSOStore layers onto MemoryStore and
// PostgresStore the way GroupStore does. Enforcement is refused until a round
// trip has come back with a matching domain, which the schema enforces too, so a
// mistyped domain cannot lock a company out of its own account.
package auth

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ErrSSONotConfigured is returned when a team has no connection.
var ErrSSONotConfigured = errors.New("Google sign-in isn't set up for this team.")

// ErrSSODomainTaken is returned when another team already claims the domain.
var ErrSSODomainTaken = errors.New("another team already signs in from that domain")

// ErrSSONotVerified refuses enforcement before a round trip has proved the domain.
var ErrSSONotVerified = errors.New("Verify your domain before you require Google sign-in.")

// SSOConnection is one team's Google connection. Enforced means password and GitHub logins are refused for its members.
type SSOConnection struct {
	TeamID   string
	Provider string
	HDDomain string
	// The address in the team's domain that a service account impersonates to read the directory.
	AdminSubject string
	VerifiedAt   *time.Time
	Enforced     bool
	CreatedAt    time.Time
	// TestGroups is the group claim the last verification sign-in carried, so the setup pane can show what a mapping has to match. OIDC only.
	TestGroups []string
}

// SSOStore persists team connections.
type SSOStore interface {
	// SSOConnectionByTeam returns a team's connection, or ErrSSONotConfigured.
	SSOConnectionByTeam(ctx context.Context, teamID string) (SSOConnection, error)
	// SSOConnectionByDomain finds the team that owns a domain, which is how an address finds its team with no session yet.
	SSOConnectionByDomain(ctx context.Context, domain string) (SSOConnection, error)
	// SaveSSOConnection creates or replaces one. A changed domain or provider clears VerifiedAt, since the old proof was about something else.
	SaveSSOConnection(ctx context.Context, c SSOConnection) error
	// VerifySSOConnection stamps VerifiedAt after a round trip returned a matching domain, and keeps the groups that sign-in carried.
	VerifySSOConnection(ctx context.Context, teamID string, at time.Time, groups ...string) error
	// SetSSOEnforced turns enforcement on or off, refusing with ErrSSONotVerified while VerifiedAt is nil.
	SetSSOEnforced(ctx context.Context, teamID string, on bool) error
	// DeleteSSOConnection removes it, which is the superadmin's way back in after a team locks itself out.
	DeleteSSOConnection(ctx context.Context, teamID string) error
}

// NormalizeDomain lowercases and trims, the way the unique index stores it.
func NormalizeDomain(d string) string { return strings.ToLower(strings.TrimSpace(d)) }

// --- Memory implementation ---

func (m *MemoryStore) SSOConnectionByTeam(_ context.Context, teamID string) (SSOConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.ssoConns[teamID]
	if !ok {
		return SSOConnection{}, ErrSSONotConfigured
	}
	return c, nil
}

func (m *MemoryStore) SSOConnectionByDomain(_ context.Context, domain string) (SSOConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	want := NormalizeDomain(domain)
	for _, c := range m.ssoConns {
		if c.HDDomain == want {
			return c, nil
		}
	}
	return SSOConnection{}, ErrSSONotConfigured
}

func (m *MemoryStore) SaveSSOConnection(_ context.Context, c SSOConnection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.teams[c.TeamID]; !ok {
		return ErrTeamNotFound
	}
	domain := NormalizeDomain(c.HDDomain)
	if c.Provider == "" {
		c.Provider = ProviderGoogle
	}
	for id, other := range m.ssoConns {
		if id != c.TeamID && other.HDDomain == domain {
			return ErrSSODomainTaken
		}
	}
	// The same domain through the same provider keeps its proof; anything else starts again unverified and unenforced.
	if existing, ok := m.ssoConns[c.TeamID]; ok && existing.HDDomain == domain && existing.Provider == c.Provider {
		c.VerifiedAt = existing.VerifiedAt
		c.TestGroups = existing.TestGroups
		c.Enforced = existing.Enforced
		c.CreatedAt = existing.CreatedAt
		if c.AdminSubject == "" {
			c.AdminSubject = existing.AdminSubject
		}
	} else {
		c.VerifiedAt = nil
		c.Enforced = false
		c.CreatedAt = stampCreated(c.CreatedAt)
	}
	c.HDDomain = domain
	m.ssoConns[c.TeamID] = c
	return nil
}

func (m *MemoryStore) VerifySSOConnection(_ context.Context, teamID string, at time.Time, groups ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.ssoConns[teamID]
	if !ok {
		return ErrSSONotConfigured
	}
	c.VerifiedAt = &at
	c.TestGroups = groups
	m.ssoConns[teamID] = c
	return nil
}

func (m *MemoryStore) SetSSOEnforced(_ context.Context, teamID string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.ssoConns[teamID]
	if !ok {
		return ErrSSONotConfigured
	}
	if on && c.VerifiedAt == nil {
		return ErrSSONotVerified
	}
	c.Enforced = on
	m.ssoConns[teamID] = c
	return nil
}

func (m *MemoryStore) DeleteSSOConnection(_ context.Context, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.ssoConns, teamID)
	return nil
}

// Both stores answer the same seam, so a divergence is a compile error.
var (
	_ SSOStore = (*MemoryStore)(nil)
	_ SSOStore = (*PostgresStore)(nil)
)
