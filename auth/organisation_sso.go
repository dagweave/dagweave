// An organisation's single sign-on connection. It has a team connection's
// settings, and while it is required it is the one in force for every team in the
// organisation: each team's own is kept and set aside until the team leaves or the
// organisation stops requiring its own.
package auth

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ErrSSOSetForOrganisation refuses a second team's own requirement in one organisation, where somebody
// on both teams could satisfy only one of them.
var ErrSSOSetForOrganisation = errors.New("Another team in this organisation already requires its own single sign-on. Set single sign-on for the organisation instead.")

// OrganisationSSOStore persists organisations' connections and answers which connection is in force.
// Its writes mean what the team ones in SSOStore do.
type OrganisationSSOStore interface {
	// SSOConnectionByOrganisation returns an organisation's connection, required or not, or ErrSSONotConfigured.
	SSOConnectionByOrganisation(ctx context.Context, orgID string) (SSOConnection, error)
	// SaveOrganisationSSO creates or replaces the connection of c.OrganisationID. A changed domain or provider drops the
	// proof and the requirement. ErrSSODomainTaken if another organisation holds the domain, or a team outside this one.
	SaveOrganisationSSO(ctx context.Context, c SSOConnection) error
	VerifyOrganisationSSO(ctx context.Context, orgID string, at time.Time, groups ...string) error
	// SetOrganisationSSOEnforced going from off to on restarts every clock in the organisation's teams.
	// However the requirement ends, the teams that go back to requiring their own get theirs restarted.
	SetOrganisationSSOEnforced(ctx context.Context, orgID string, on bool) error
	SetOrganisationSSOSignInLimit(ctx context.Context, orgID string, days int) error
	DeleteOrganisationSSO(ctx context.Context, orgID string) error
	// RecordOrganisationSSOSignIn stamps the person's clock on every team they are in there, or returns ErrMemberNotFound.
	RecordOrganisationSSOSignIn(ctx context.Context, orgID, userID string, at time.Time) error

	// SSOConnectionInForce is the connection a team uses: its organisation's while that is required, otherwise its own,
	// required or not. ErrSSONotConfigured if it has neither.
	SSOConnectionInForce(ctx context.Context, teamID string) (SSOConnection, error)
	// SSOConnectionsInForceByDomain is every connection in force for a domain, an organisation's first. There are two when a
	// team left an organisation that holds the same one.
	SSOConnectionsInForceByDomain(ctx context.Context, domain string) ([]SSOConnection, error)
}

// MappedGroupStore is what finding the mappings that count reads.
type MappedGroupStore interface {
	ListGroups(ctx context.Context, teamID string) ([]Group, error)
	SSOConnectionByTeam(ctx context.Context, teamID string) (SSOConnection, error)
}

// MappedGroups returns teamID's directory groups that count under c, the connection in force for it. Under the team's own
// those are the ones it mapped for itself. Under its organisation's they are the ones mapped for that organisation, and the
// team's own ones too unless they were made for another provider or domain, whose names mean nothing to this one.
func MappedGroups(ctx context.Context, st MappedGroupStore, c SSOConnection, teamID string) ([]Group, error) {
	ownCount := true
	if c.OrganisationID != "" {
		own, err := st.SSOConnectionByTeam(ctx, teamID)
		if err != nil && !errors.Is(err, ErrSSONotConfigured) {
			return nil, err
		}
		ownCount = err != nil || (own.Provider == c.Provider && own.HDDomain == c.HDDomain)
	}
	groups, err := st.ListGroups(ctx, teamID)
	if err != nil {
		return nil, err
	}
	out := []Group{}
	for _, g := range groups {
		if g.Source != GroupSourceIDP || g.IDPGroupID == "" {
			continue
		}
		if (g.OrganisationID == "" && ownCount) || (g.OrganisationID != "" && g.OrganisationID == c.OrganisationID) {
			out = append(out, g)
		}
	}
	return out, nil
}

// SSOBindStore is what deciding whom a connection binds reads.
type SSOBindStore interface {
	MappedGroupStore
	GroupIDsForUser(ctx context.Context, teamID, userID string) ([]string, error)
	ListTeamsForUser(ctx context.Context, userID string) ([]Team, error)
}

// SSOBinds reports whether c is the connection this person has to sign in through once it is required: they are on its email
// domain, or its GitHub organisation put them in a mapped group of the team, or of any team in the organisation. It does not
// look at whether c is required or in force.
func SSOBinds(ctx context.Context, st SSOBindStore, c SSOConnection, u User) (bool, error) {
	if c.Provider != ProviderGitHub {
		at := strings.LastIndex(u.Email, "@")
		return at >= 0 && c.HDDomain != "" && NormalizeDomain(u.Email[at+1:]) == c.HDDomain, nil
	}
	teamIDs := []string{c.TeamID}
	if c.OrganisationID != "" {
		teams, err := st.ListTeamsForUser(ctx, u.ID)
		if err != nil {
			return false, err
		}
		teamIDs = nil
		for _, t := range teams {
			if t.OrganisationID != nil && *t.OrganisationID == c.OrganisationID {
				teamIDs = append(teamIDs, t.ID)
			}
		}
	}
	for _, teamID := range teamIDs {
		held, err := st.GroupIDsForUser(ctx, teamID, u.ID)
		if err != nil {
			return false, err
		}
		if len(held) == 0 {
			continue
		}
		mapped, err := MappedGroups(ctx, st, c, teamID)
		if err != nil {
			return false, err
		}
		for _, g := range mapped {
			for _, id := range held {
				if id == g.ID {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// --- Memory implementation ---

// The helpers below are called with m.mu held.

func (m *MemoryStore) orgOf(teamID string) string {
	if t := m.teams[teamID]; t.OrganisationID != nil {
		return *t.OrganisationID
	}
	return ""
}

func (m *MemoryStore) inOrg(teamID, orgID string) bool {
	return orgID != "" && m.orgOf(teamID) == orgID
}

func (m *MemoryStore) orgRequiresSSO(orgID string) bool { return m.orgSSO[orgID].Enforced }

// siblingRequiresSSO reports whether a team in the organisation other than teamID requires its own connection.
func (m *MemoryStore) siblingRequiresSSO(orgID, teamID string) bool {
	for id, c := range m.ssoConns {
		if id != teamID && c.Enforced && m.inOrg(id, orgID) {
			return true
		}
	}
	return false
}

func (m *MemoryStore) restartClocks(teamID string) {
	now := time.Now()
	for k, mem := range m.members {
		if mem.TeamID == teamID {
			mem.SSOSignedInAt = now
			m.members[k] = mem
		}
	}
}

// restartReturningClocks restarts the teams whose own requirement applies again now that the organisation's has ended.
func (m *MemoryStore) restartReturningClocks(orgID string) {
	for id, c := range m.ssoConns {
		if c.Enforced && m.inOrg(id, orgID) {
			m.restartClocks(id)
		}
	}
}

func (m *MemoryStore) SSOConnectionByOrganisation(_ context.Context, orgID string) (SSOConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.orgSSO[orgID]
	if !ok {
		return SSOConnection{}, ErrSSONotConfigured
	}
	return c, nil
}

func (m *MemoryStore) SaveOrganisationSSO(_ context.Context, c SSOConnection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.orgs[c.OrganisationID]; !ok {
		return ErrOrganisationNotFound
	}
	domain := NormalizeDomain(c.HDDomain)
	for id, other := range m.orgSSO {
		if id != c.OrganisationID && other.HDDomain == domain {
			return ErrSSODomainTaken
		}
	}
	existing, had := m.orgSSO[c.OrganisationID]
	if !had || existing.HDDomain != domain {
		for teamID, other := range m.ssoConns {
			if other.HDDomain == domain && !m.inOrg(teamID, c.OrganisationID) {
				return ErrSSODomainTaken
			}
		}
	}
	c.TeamID = ""
	saved := savedSSO(c, existing, had)
	m.orgSSO[c.OrganisationID] = saved
	if existing.Enforced && !saved.Enforced {
		m.restartReturningClocks(c.OrganisationID)
	}
	return nil
}

func (m *MemoryStore) VerifyOrganisationSSO(_ context.Context, orgID string, at time.Time, groups ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.orgSSO[orgID]
	if !ok {
		return ErrSSONotConfigured
	}
	c.VerifiedAt, c.TestGroups = &at, groups
	m.orgSSO[orgID] = c
	return nil
}

func (m *MemoryStore) SetOrganisationSSOEnforced(_ context.Context, orgID string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.orgSSO[orgID]
	if !ok {
		return ErrSSONotConfigured
	}
	if on && c.VerifiedAt == nil {
		return ErrSSONotVerified
	}
	was := c.Enforced
	c.Enforced = on
	m.orgSSO[orgID] = c
	switch {
	case on && !was:
		for id := range m.teams {
			if m.inOrg(id, orgID) {
				m.restartClocks(id)
			}
		}
	case was && !on:
		m.restartReturningClocks(orgID)
	}
	return nil
}

func (m *MemoryStore) SetOrganisationSSOSignInLimit(_ context.Context, orgID string, days int) error {
	if days < 0 || days > maxSSOSignInLimitDays {
		return ErrSSOSignInLimit
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.orgSSO[orgID]
	if !ok {
		return ErrSSONotConfigured
	}
	c.SignInLimitDays = days
	m.orgSSO[orgID] = c
	return nil
}

func (m *MemoryStore) DeleteOrganisationSSO(_ context.Context, orgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	was := m.orgRequiresSSO(orgID)
	delete(m.orgSSO, orgID)
	if was {
		m.restartReturningClocks(orgID)
	}
	return nil
}

func (m *MemoryStore) RecordOrganisationSSOSignIn(_ context.Context, orgID, userID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := false
	for k, mem := range m.members {
		if mem.UserID == userID && m.inOrg(mem.TeamID, orgID) {
			mem.SSOSignedInAt = at
			m.members[k] = mem
			found = true
		}
	}
	if !found {
		return ErrMemberNotFound
	}
	return nil
}

func (m *MemoryStore) SSOConnectionInForce(_ context.Context, teamID string) (SSOConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if c := m.orgSSO[m.orgOf(teamID)]; c.Enforced {
		return c, nil
	}
	c, ok := m.ssoConns[teamID]
	if !ok {
		return SSOConnection{}, ErrSSONotConfigured
	}
	return c, nil
}

func (m *MemoryStore) SSOConnectionsInForceByDomain(_ context.Context, domain string) ([]SSOConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	want := NormalizeDomain(domain)
	out := []SSOConnection{}
	for _, c := range m.orgSSO {
		if c.HDDomain == want && c.Enforced {
			out = append(out, c)
		}
	}
	for id, c := range m.ssoConns {
		if c.HDDomain == want && !m.orgRequiresSSO(m.orgOf(id)) {
			out = append(out, c)
		}
	}
	return out, nil
}
