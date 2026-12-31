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
var ErrSSONotConfigured = errors.New("Single sign-on isn't set up for this team.")

// ErrSSODomainTaken is returned when another team or organisation already claims the domain.
var ErrSSODomainTaken = errors.New("another team or organisation already signs in from that domain")

// ErrSSONotVerified refuses enforcement before a round trip has proved the domain.
var ErrSSONotVerified = errors.New("Verify your domain before you require single sign-on.")

// ErrSSOSignInLimit refuses a sign-in limit outside 0 to 30 days.
var ErrSSOSignInLimit = errors.New("Choose a limit from 0 to 30 days.")

// DefaultSSOSignInLimitDays is the limit a new connection starts with, matching the column's default.
const DefaultSSOSignInLimitDays = 7

const maxSSOSignInLimitDays = 30

// SSOConnection is one team's connection, or one organisation's. Enforced means password and GitHub logins are refused for its members.
type SSOConnection struct {
	// TeamID is empty on an organisation's connection, and OrganisationID on a team's.
	TeamID         string
	OrganisationID string
	Provider       string
	HDDomain       string
	// The address in the team's domain that a service account impersonates to read the directory.
	AdminSubject string
	VerifiedAt   *time.Time
	Enforced     bool
	CreatedAt    time.Time
	// TestGroups is the group claim the last verification sign-in carried, so the setup pane can show what a mapping has to match. OIDC only.
	TestGroups []string
	// SignInLimitDays is how long a member's machines go on without them signing in this way; 0 means never refused.
	SignInLimitDays int
}

// SSOStore persists connections.
type SSOStore interface {
	OrganisationSSOStore
	// SSOConnectionByTeam returns a team's own connection, in force or not, or ErrSSONotConfigured.
	SSOConnectionByTeam(ctx context.Context, teamID string) (SSOConnection, error)
	// SSOConnectionByDomain finds the team that owns a domain, which is how an address finds its team with no session yet.
	SSOConnectionByDomain(ctx context.Context, domain string) (SSOConnection, error)
	// SaveSSOConnection creates or replaces one. A changed domain or provider clears VerifiedAt, since the old proof was about something else.
	// ErrSSODomainTaken if another team holds the domain, or an organisation this team isn't in.
	SaveSSOConnection(ctx context.Context, c SSOConnection) error
	// VerifySSOConnection stamps VerifiedAt after a round trip returned a matching domain, and keeps the groups that sign-in carried.
	VerifySSOConnection(ctx context.Context, teamID string, at time.Time, groups ...string) error
	// SetSSOEnforced turns enforcement on or off, refusing with ErrSSONotVerified while VerifiedAt is nil.
	// Going from off to on restarts every member's sign-in clock, unless the team's organisation requires its own connection.
	// Where it doesn't, and another of its teams requires one, going from off to on is ErrSSOSetForOrganisation.
	SetSSOEnforced(ctx context.Context, teamID string, on bool) error
	// RecordSSOSignIn stamps one membership's sign-in clock, or returns ErrMemberNotFound.
	RecordSSOSignIn(ctx context.Context, teamID, userID string, at time.Time) error
	// SetSSOSignInLimit stores the limit in days, refusing with ErrSSOSignInLimit outside 0 to 30.
	SetSSOSignInLimit(ctx context.Context, teamID string, days int) error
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
	for id, other := range m.ssoConns {
		if id != c.TeamID && other.HDDomain == domain {
			return ErrSSODomainTaken
		}
	}
	existing, had := m.ssoConns[c.TeamID]
	if !had || existing.HDDomain != domain {
		for orgID, other := range m.orgSSO {
			if other.HDDomain == domain && !m.inOrg(c.TeamID, orgID) {
				return ErrSSODomainTaken
			}
		}
	}
	c.OrganisationID = ""
	m.ssoConns[c.TeamID] = savedSSO(c, existing, had)
	return nil
}

// savedSSO is what saving c over the connection already there stores, the way the Postgres upsert does.
func savedSSO(c, existing SSOConnection, had bool) SSOConnection {
	out := SSOConnection{TeamID: c.TeamID, OrganisationID: c.OrganisationID, Provider: c.Provider, HDDomain: NormalizeDomain(c.HDDomain),
		AdminSubject: c.AdminSubject, CreatedAt: time.Now().UTC(), SignInLimitDays: DefaultSSOSignInLimitDays}
	if out.Provider == "" {
		out.Provider = ProviderGoogle
	}
	if !had {
		return out
	}
	// The limit is a choice and not part of the proof, so only setting the limit changes it.
	out.CreatedAt, out.SignInLimitDays = existing.CreatedAt, existing.SignInLimitDays
	if out.AdminSubject == "" {
		out.AdminSubject = existing.AdminSubject
	}
	// The same domain through the same provider keeps its proof; anything else starts again unverified and unenforced.
	if existing.HDDomain == out.HDDomain && existing.Provider == out.Provider {
		out.VerifiedAt, out.TestGroups, out.Enforced = existing.VerifiedAt, existing.TestGroups, existing.Enforced
	}
	return out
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
	// Only off to on: a retried call must not give anybody more time.
	if on && !c.Enforced && !m.orgRequiresSSO(m.orgOf(teamID)) {
		if m.siblingRequiresSSO(m.orgOf(teamID), teamID) {
			return ErrSSOSetForOrganisation
		}
		m.restartClocks(teamID)
	}
	c.Enforced = on
	m.ssoConns[teamID] = c
	return nil
}

func (m *MemoryStore) RecordSSOSignIn(_ context.Context, teamID, userID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memberKey(teamID, userID)
	mem, ok := m.members[k]
	if !ok {
		return ErrMemberNotFound
	}
	mem.SSOSignedInAt = at
	m.members[k] = mem
	return nil
}

func (m *MemoryStore) SetSSOSignInLimit(_ context.Context, teamID string, days int) error {
	if days < 0 || days > maxSSOSignInLimitDays {
		return ErrSSOSignInLimit
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.ssoConns[teamID]
	if !ok {
		return ErrSSONotConfigured
	}
	c.SignInLimitDays = days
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
