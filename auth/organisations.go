package auth

import (
	"context"
	"errors"
	"sort"
	"time"
)

// Organisation is a named set of teams whose members see each other's
// organisation listings. A team is in at most one.
type Organisation struct {
	ID        string
	Name      string
	CreatedAt time.Time
}

var (
	ErrOrganisationNotFound       = errors.New("organisation not found")
	ErrTeamInOrganisation         = errors.New("team is already in an organisation")
	ErrOrganisationInviteNotFound = errors.New("organisation invite not found")
)

// OrganisationStore keeps organisations, their admins and the teams they invited.
// A team's own organisation is Team.OrganisationID.
type OrganisationStore interface {
	// CreateOrganisation makes org with teamID as its first team and adminID as its
	// first admin. ErrTeamNotFound, or ErrTeamInOrganisation if the team has one.
	CreateOrganisation(ctx context.Context, org Organisation, teamID, adminID string) error
	// GetOrganisation returns an organisation by id, or ErrOrganisationNotFound.
	GetOrganisation(ctx context.Context, id string) (Organisation, error)
	// OrganisationTeams lists the teams in the organisation, by name.
	OrganisationTeams(ctx context.Context, orgID string) ([]Team, error)
	IsOrganisationAdmin(ctx context.Context, orgID, userID string) (bool, error)
	// InviteTeam records that the organisation invited teamID, once however often
	// it is asked. ErrTeamNotFound, or ErrTeamInOrganisation if it is in one.
	InviteTeam(ctx context.Context, orgID, teamID string) error
	// InvitedTeams lists the teams the organisation invited that have not joined.
	InvitedTeams(ctx context.Context, orgID string) ([]Team, error)
	// TeamInvitations lists the organisations that have invited teamID.
	TeamInvitations(ctx context.Context, teamID string) ([]Organisation, error)
	// AcceptOrganisationInvite puts teamID in orgID and drops every invite it had.
	// ErrOrganisationInviteNotFound without an invite from orgID, and
	// ErrTeamInOrganisation, with the invite kept, if the team is in one already.
	// ErrSSOSetForOrganisation, with the invite kept, if the team and one already
	// there each require their own single sign-on and the organisation doesn't.
	AcceptOrganisationInvite(ctx context.Context, orgID, teamID string) error
	// LeaveOrganisation takes teamID out of its organisation. ErrTeamNotFound if unknown.
	LeaveOrganisation(ctx context.Context, teamID string) error
	// OrganisationTeamIDs is every team that shares an organisation with one of
	// teamIDs, including those of teamIDs that are in one.
	OrganisationTeamIDs(ctx context.Context, teamIDs []string) ([]string, error)
}

func orgMemberKey(orgID, id string) string { return orgID + "\x00" + id }

func (m *MemoryStore) CreateOrganisation(_ context.Context, org Organisation, teamID, adminID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[teamID]
	if !ok {
		return ErrTeamNotFound
	}
	if t.OrganisationID != nil {
		return ErrTeamInOrganisation
	}
	m.orgs[org.ID] = org
	m.orgAdmins[orgMemberKey(org.ID, adminID)] = true
	t.OrganisationID = &org.ID
	m.teams[teamID] = t
	return nil
}

func (m *MemoryStore) GetOrganisation(_ context.Context, id string) (Organisation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.orgs[id]
	if !ok {
		return Organisation{}, ErrOrganisationNotFound
	}
	return o, nil
}

func (m *MemoryStore) OrganisationTeams(_ context.Context, orgID string) ([]Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Team{}
	for _, t := range m.teams {
		if t.OrganisationID != nil && *t.OrganisationID == orgID {
			out = append(out, t)
		}
	}
	sortTeamsByName(out)
	return out, nil
}

func (m *MemoryStore) IsOrganisationAdmin(_ context.Context, orgID, userID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.orgAdmins[orgMemberKey(orgID, userID)], nil
}

func (m *MemoryStore) InviteTeam(_ context.Context, orgID, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[teamID]
	if !ok {
		return ErrTeamNotFound
	}
	if t.OrganisationID != nil {
		return ErrTeamInOrganisation
	}
	m.orgInvites[orgMemberKey(orgID, teamID)] = true
	return nil
}

func (m *MemoryStore) InvitedTeams(_ context.Context, orgID string) ([]Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Team{}
	for _, t := range m.teams {
		if m.orgInvites[orgMemberKey(orgID, t.ID)] {
			out = append(out, t)
		}
	}
	sortTeamsByName(out)
	return out, nil
}

func (m *MemoryStore) TeamInvitations(_ context.Context, teamID string) ([]Organisation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Organisation{}
	for id, o := range m.orgs {
		if m.orgInvites[orgMemberKey(id, teamID)] {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemoryStore) AcceptOrganisationInvite(_ context.Context, orgID, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.orgInvites[orgMemberKey(orgID, teamID)] {
		return ErrOrganisationInviteNotFound
	}
	t, ok := m.teams[teamID]
	if !ok {
		return ErrTeamNotFound
	}
	if t.OrganisationID != nil {
		return ErrTeamInOrganisation
	}
	if m.orgRequiresSSO(orgID) {
		m.restartClocks(teamID)
	} else if m.ssoConns[teamID].Enforced && m.siblingRequiresSSO(orgID, teamID) {
		return ErrSSOSetForOrganisation
	}
	t.OrganisationID = &orgID
	m.teams[teamID] = t
	for id := range m.orgs {
		delete(m.orgInvites, orgMemberKey(id, teamID))
	}
	return nil
}

func (m *MemoryStore) LeaveOrganisation(_ context.Context, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[teamID]
	if !ok {
		return ErrTeamNotFound
	}
	if m.orgRequiresSSO(m.orgOf(teamID)) && m.ssoConns[teamID].Enforced {
		m.restartClocks(teamID)
	}
	t.OrganisationID = nil
	m.teams[teamID] = t
	return nil
}

func (m *MemoryStore) OrganisationTeamIDs(_ context.Context, teamIDs []string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	orgs := map[string]bool{}
	for _, id := range teamIDs {
		if t, ok := m.teams[id]; ok && t.OrganisationID != nil {
			orgs[*t.OrganisationID] = true
		}
	}
	out := []string{}
	for _, t := range m.teams {
		if t.OrganisationID != nil && orgs[*t.OrganisationID] {
			out = append(out, t.ID)
		}
	}
	sort.Strings(out)
	return out, nil
}

func sortTeamsByName(ts []Team) {
	sort.Slice(ts, func(i, j int) bool {
		if ts[i].Name != ts[j].Name {
			return ts[i].Name < ts[j].Name
		}
		return ts[i].ID < ts[j].ID
	})
}
