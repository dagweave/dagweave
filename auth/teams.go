package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"time"

	"github.com/dagweave/dagweave/authz"
)

// ErrTeamExists is returned by CreateTeam when a team with the same id already
// exists. The backfill path does not hit it: it uses BackfillPersonalTeams,
// which is idempotent (ON CONFLICT DO NOTHING).
var ErrTeamExists = errors.New("team already exists")

// TeamStore persists teams, memberships, and the per-user/per-session active
// team pointers. It is a separate seam from Store, implemented by the same
// concrete types (MemoryStore, PostgresStore), mirroring how the workflow
// package layers ConnectorStore/RunStore onto one backend. Teams live in the
// same pool as users because team_members references users(id).
type TeamStore interface {
	// CreateTeam inserts a team. ErrTeamExists if the id is already taken.
	// MuteConnectorOffline rides along, so the alert a new team starts with is decided
	// once here; Team{} is false, which is the alerting side, for every other caller.
	CreateTeam(ctx context.Context, t Team) error
	// GetTeam returns a team by id, or ErrTeamNotFound.
	GetTeam(ctx context.Context, id string) (Team, error)
	// RenameTeam sets a team's name. ErrTeamNotFound if the team is unknown.
	RenameTeam(ctx context.Context, teamID, name string) error
	// GetNotificationSettings returns a team's run-failure alert config. Cheap: the
	// run-failed path reads it on every terminal failure. ErrTeamNotFound if unknown.
	GetNotificationSettings(ctx context.Context, teamID string) (NotificationSettings, error)
	// SetNotificationSettings replaces a team's run-failure alert config wholesale.
	// An empty NotifyEmail/SlackWebhookURL clears that override. ErrTeamNotFound if
	// the team is unknown.
	SetNotificationSettings(ctx context.Context, teamID string, s NotificationSettings) error
	// SetDispatchScoping flips the team between DispatchScopingOff and DispatchScopingEnforce.
	SetDispatchScoping(ctx context.Context, teamID, mode string) error
	// SetSAAutoApprove decides whether a submitted run-identity spec still needs a second person.
	SetSAAutoApprove(ctx context.Context, teamID string, on bool) error
	// AddMember grants a user a role on a team. Idempotent: re-adding an existing
	// (team, user) pair is a no-op (the first role wins), matching the backfill's
	// ON CONFLICT DO NOTHING.
	AddMember(ctx context.Context, m TeamMember) error
	// GetMembership returns a user's role on a team, or ErrMemberNotFound.
	GetMembership(ctx context.Context, teamID, userID string) (TeamMember, error)
	// ListMembers returns a team's members, oldest first (the owner is first).
	ListMembers(ctx context.Context, teamID string) ([]TeamMember, error)
	// UpdateMemberRole changes a member's role. ErrMemberNotFound if absent.
	UpdateMemberRole(ctx context.Context, teamID, userID string, role authz.Role) error
	// SetAlertMute sets whether one member is left out of the team's alert emails.
	// ErrMemberNotFound if absent.
	SetAlertMute(ctx context.Context, teamID, userID string, muted bool) error
	// RemoveMember drops a membership and the user's places in the team's groups. ErrMemberNotFound if absent.
	// It is for somebody who leaves by their own choice; RemoveMemberByOther is for the rest.
	RemoveMember(ctx context.Context, teamID, userID string) error
	// RemoveMemberByOther is RemoveMember when another person or a directory sync did it. In
	// the same transaction it leaves the user a notice, which their return to the team deletes.
	RemoveMemberByOther(ctx context.Context, teamID, userID string) error
	// RemovalNotices returns the notices the user has not dismissed, by team name.
	RemovalNotices(ctx context.Context, userID string) ([]RemovalNotice, error)
	// DismissRemovalNotice deletes one of the user's own notices. Any other id is a no-op.
	DismissRemovalNotice(ctx context.Context, userID, id string) error
	// ListTeamsForUser returns every team the user is a member of, newest first.
	ListTeamsForUser(ctx context.Context, userID string) ([]Team, error)
	// SetActiveTeam pins a session to a team (the team switcher). ErrSessionNotFound
	// if the session is unknown.
	SetActiveTeam(ctx context.Context, tokenHash, teamID string) error
	// SetDefaultTeam sets a user's default (personal) team. ErrUserNotFound if the
	// user is unknown.
	SetDefaultTeam(ctx context.Context, userID, teamID string) error
	// BackfillPersonalTeams ensures every user has a personal team (id = user.id),
	// an owner membership, and default_team_id set. Idempotent; returns the number
	// of personal teams newly created.
	BackfillPersonalTeams(ctx context.Context) (int, error)
}

// memberKey composites the (team, user) primary key for the Memory member map.
func memberKey(teamID, userID string) string { return teamID + "\x00" + userID }

// RemovalNotice tells a user they were taken off a team. It holds the team's name and not its id.
type RemovalNotice struct {
	ID       string
	UserID   string
	TeamName string
}

// removalNoticeID is the same for every removal of one user from one team, so adding them
// back finds the notice without the row naming the team.
func removalNoticeID(teamID, userID string) string {
	sum := sha256.Sum256([]byte(memberKey(teamID, userID)))
	return hex.EncodeToString(sum[:])
}

// --- Memory implementation ---
func (m *MemoryStore) CreateTeam(_ context.Context, t Team) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.teams[t.ID]; ok {
		return ErrTeamExists
	}
	m.teams[t.ID] = t
	return nil
}

func (m *MemoryStore) GetTeam(_ context.Context, id string) (Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.teams[id]
	if !ok {
		return Team{}, ErrTeamNotFound
	}
	return t, nil
}

func (m *MemoryStore) RenameTeam(_ context.Context, teamID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[teamID]
	if !ok {
		return ErrTeamNotFound
	}
	t.Name = name
	m.teams[teamID] = t
	return nil
}

func (m *MemoryStore) GetNotificationSettings(_ context.Context, teamID string) (NotificationSettings, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.teams[teamID]
	if !ok {
		return NotificationSettings{}, ErrTeamNotFound
	}
	return notificationSettingsOf(t), nil
}

func (m *MemoryStore) SetNotificationSettings(_ context.Context, teamID string, s NotificationSettings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[teamID]
	if !ok {
		return ErrTeamNotFound
	}
	t.NotifyOnFailure = s.NotifyOnFailure
	t.NotifyOnApproval = s.NotifyOnApproval
	t.NotifyEmail = strPtrOrNil(s.NotifyEmail)
	t.SlackWebhookURL = strPtrOrNil(s.SlackWebhookURL)
	t.MuteConnectorOffline = s.MuteConnectorOffline
	m.teams[teamID] = t
	return nil
}

func (m *MemoryStore) SetDispatchScoping(_ context.Context, teamID, mode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[teamID]
	if !ok {
		return ErrTeamNotFound
	}
	t.DispatchScoping = mode
	m.teams[teamID] = t
	return nil
}

func (m *MemoryStore) SetSAAutoApprove(_ context.Context, teamID string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[teamID]
	if !ok {
		return ErrTeamNotFound
	}
	t.SAAutoApprove = on
	m.teams[teamID] = t
	return nil
}

// notificationSettingsOf projects a Team's nullable alert columns onto the flat
// NotificationSettings view ("" for an unset override).
func notificationSettingsOf(t Team) NotificationSettings {
	s := NotificationSettings{NotifyOnFailure: t.NotifyOnFailure, NotifyOnApproval: t.NotifyOnApproval, MuteConnectorOffline: t.MuteConnectorOffline}
	if t.NotifyEmail != nil {
		s.NotifyEmail = *t.NotifyEmail
	}
	if t.SlackWebhookURL != nil {
		s.SlackWebhookURL = *t.SlackWebhookURL
	}
	return s
}

// strPtrOrNil maps a trimmed empty string to a nil pointer (clears the column),
// otherwise to a pointer to the value.
func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (m *MemoryStore) AddMember(_ context.Context, mem TeamMember) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memberKey(mem.TeamID, mem.UserID)
	if _, ok := m.members[k]; ok {
		return nil // first role wins, matching ON CONFLICT DO NOTHING
	}
	mem.SSOSignedInAt = time.Now() // as the column's default does
	m.members[k] = mem
	delete(m.notices, removalNoticeID(mem.TeamID, mem.UserID))
	return nil
}

func (m *MemoryStore) GetMembership(_ context.Context, teamID, userID string) (TeamMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mem, ok := m.members[memberKey(teamID, userID)]
	if !ok {
		return TeamMember{}, ErrMemberNotFound
	}
	return mem, nil
}

func (m *MemoryStore) ListMembers(_ context.Context, teamID string) ([]TeamMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []TeamMember{}
	for _, mem := range m.members {
		if mem.TeamID == teamID {
			out = append(out, mem)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) UpdateMemberRole(_ context.Context, teamID, userID string, role authz.Role) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memberKey(teamID, userID)
	mem, ok := m.members[k]
	if !ok {
		return ErrMemberNotFound
	}
	mem.Role = role
	m.members[k] = mem
	return nil
}

func (m *MemoryStore) SetAlertMute(_ context.Context, teamID, userID string, muted bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memberKey(teamID, userID)
	mem, ok := m.members[k]
	if !ok {
		return ErrMemberNotFound
	}
	mem.MuteAlerts = muted
	m.members[k] = mem
	return nil
}

func (m *MemoryStore) RemoveMember(_ context.Context, teamID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removeMemberLocked(teamID, userID)
}

func (m *MemoryStore) RemoveMemberByOther(_ context.Context, teamID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.removeMemberLocked(teamID, userID); err != nil {
		return err
	}
	id := removalNoticeID(teamID, userID)
	m.notices[id] = RemovalNotice{ID: id, UserID: userID, TeamName: m.teams[teamID].Name}
	return nil
}

func (m *MemoryStore) RemovalNotices(_ context.Context, userID string) ([]RemovalNotice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []RemovalNotice{}
	for _, n := range m.notices {
		if n.UserID == userID {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].TeamName < out[j].TeamName || out[i].TeamName == out[j].TeamName && out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemoryStore) DismissRemovalNotice(_ context.Context, userID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.notices[id].UserID == userID {
		delete(m.notices, id)
	}
	return nil
}

func (m *MemoryStore) removeMemberLocked(teamID, userID string) error {
	k := memberKey(teamID, userID)
	if _, ok := m.members[k]; !ok {
		return ErrMemberNotFound
	}
	delete(m.members, k)
	for gk, gm := range m.groupMembers {
		if gm.UserID == userID && m.groups[gm.GroupID].TeamID == teamID {
			delete(m.groupMembers, gk)
		}
	}
	return nil
}

func (m *MemoryStore) ListTeamsForUser(_ context.Context, userID string) ([]Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Team{}
	for _, mem := range m.members {
		if mem.UserID != userID {
			continue
		}
		if t, ok := m.teams[mem.TeamID]; ok {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) SetActiveTeam(_ context.Context, tokenHash, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[tokenHash]
	if !ok {
		return ErrSessionNotFound
	}
	tid := teamID
	s.ActiveTeamID = &tid
	m.sessions[tokenHash] = s
	return nil
}

func (m *MemoryStore) SetDefaultTeam(_ context.Context, userID, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return ErrUserNotFound
	}
	tid := teamID
	u.DefaultTeamID = &tid
	m.users[userID] = u
	return nil
}

func (m *MemoryStore) BackfillPersonalTeams(_ context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	created := 0
	for _, u := range m.users {
		if _, ok := m.teams[u.ID]; ok {
			continue // already has a personal team
		}
		id := u.ID
		now := time.Now()
		m.teams[id] = Team{ID: id, Name: PersonalTeamName(u.Email), Personal: true, CreatedAt: now}
		m.members[memberKey(id, id)] = TeamMember{TeamID: id, UserID: id, Role: RoleOwner, CreatedAt: now, SSOSignedInAt: now}
		u.DefaultTeamID = &id
		m.users[id] = u
		created++
	}
	return created, nil
}
