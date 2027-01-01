package auth

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
)

// ErrInviteNotFound is returned for an unknown, expired, or already-accepted
// invite token.
var ErrInviteNotFound = errors.New("invite not found")

// ErrInviteAcceptedAtCreation is returned by CreateInvite for an invite that
// arrives already stamped. An invite is pending by definition and AcceptInvite
// owns the stamp, so a caller carrying one has made a mistake.
var ErrInviteAcceptedAtCreation = errors.New("invite created with an accepted stamp")

// NewInviteToken returns a fresh opaque invite token, the plaintext that goes in
// the invite link. Only its hash (HashToken) is persisted.
func NewInviteToken() (string, error) { return newToken() }

// DefaultInviteTTL is how long a team invite stays valid.
const DefaultInviteTTL = 7 * 24 * time.Hour

// TeamInvite is a pending invitation for an email to join a team with a role.
// Only the SHA-256 hash of the opaque token is stored (the plaintext lives in the
// emailed/returned link), matching sessions and verification tokens. AcceptedAt
// is set on redemption so a link cannot be replayed.
//
// TokenHash is the link the inviting owner is handed and MailTokenHash the one in
// the email. Either redeems the invite, and only the second proves the mailbox.
type TeamInvite struct {
	ID            string
	TeamID        string
	Email         string
	Role          authz.Role
	TokenHash     string
	MailTokenHash string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	AcceptedAt    *time.Time
}

// InviteStore persists team invites. Implemented by both concrete auth stores.
type InviteStore interface {
	// CreateInvite inserts an invite. A blank ID is allocated; a zero CreatedAt is
	// set to now; an AcceptedAt is ErrInviteAcceptedAtCreation and nothing is
	// written.
	CreateInvite(ctx context.Context, inv TeamInvite) (string, error)
	// InviteByHash returns a pending (unexpired, unaccepted) invite for either of
	// its token hashes, or ErrInviteNotFound. Used unscoped by the accept endpoint
	// (the token is the secret).
	InviteByHash(ctx context.Context, hash string) (TeamInvite, error)
	// ListInvites returns a team's pending invites, newest first.
	ListInvites(ctx context.Context, teamID string) ([]TeamInvite, error)
	// AcceptInvite spends a pending invite for userID: it marks the invite accepted,
	// seats userID in the team with the invite's role and puts them in every group
	// the invite was waiting in, or does none of it. An existing membership keeps
	// its role. ErrInviteNotFound when the invite is not pending.
	AcceptInvite(ctx context.Context, hash, userID string, at time.Time) error
	// DeleteInvite revokes an invite by id, team-scoped. Its group places go with it or can never be read again.
	DeleteInvite(ctx context.Context, id, teamID string) error
	// RenewInvite gives an unaccepted invite new token hashes and a new expiry, so
	// every link sent before stops working. Team-scoped; its group places stay.
	// ErrInviteNotFound when there is no such unaccepted invite.
	RenewInvite(ctx context.Context, id, teamID, tokenHash, mailTokenHash string, expiresAt time.Time) (TeamInvite, error)
	// AddInviteToGroup has a pending invite wait in a group. Idempotent.
	// ErrInviteNotFound or ErrGroupNotFound when either is gone.
	AddInviteToGroup(ctx context.Context, inviteID, groupID string, at time.Time) error
	// RemoveInviteFromGroup takes that place away. Absent is not an error.
	RemoveInviteFromGroup(ctx context.Context, inviteID, groupID string) error
	// ListGroupInvites returns the pending invites waiting in a group, oldest invite first.
	ListGroupInvites(ctx context.Context, groupID string) ([]TeamInvite, error)
}

// inviteGroupKey composites the (invite, group) primary key for the Memory map.
func inviteGroupKey(inviteID, groupID string) string { return inviteID + "\x00" + groupID }

// --- Memory implementation ---

func (m *MemoryStore) CreateInvite(_ context.Context, inv TeamInvite) (string, error) {
	if inv.AcceptedAt != nil {
		return "", ErrInviteAcceptedAtCreation
	}
	if inv.ID == "" {
		id, err := NewUserID()
		if err != nil {
			return "", err
		}
		inv.ID = id
	}
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = time.Now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.invites[inv.ID] = inv
	return inv.ID, nil
}

func (m *MemoryStore) InviteByHash(_ context.Context, hash string) (TeamInvite, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if inv, ok := m.pendingInviteLocked(hash); ok {
		return inv, nil
	}
	return TeamInvite{}, ErrInviteNotFound
}

// pendingInviteLocked finds the unexpired, unaccepted invite either hash names. Callers hold m.mu.
func (m *MemoryStore) pendingInviteLocked(hash string) (TeamInvite, bool) {
	now := time.Now()
	for _, inv := range m.invites {
		named := hash != "" && (inv.TokenHash == hash || inv.MailTokenHash == hash)
		if named && inv.AcceptedAt == nil && now.Before(inv.ExpiresAt) {
			return inv, true
		}
	}
	return TeamInvite{}, false
}

func (m *MemoryStore) ListInvites(_ context.Context, teamID string) ([]TeamInvite, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	now := time.Now()
	out := []TeamInvite{}
	for _, inv := range m.invites {
		if inv.TeamID == teamID && inv.AcceptedAt == nil && now.Before(inv.ExpiresAt) {
			out = append(out, inv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) AcceptInvite(_ context.Context, hash, userID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Like Postgres, refuse a second accept: the invite must still be pending.
	inv, ok := m.pendingInviteLocked(hash)
	if !ok {
		return ErrInviteNotFound
	}
	inv.AcceptedAt = &at
	m.invites[inv.ID] = inv
	if _, ok := m.members[memberKey(inv.TeamID, userID)]; !ok {
		m.members[memberKey(inv.TeamID, userID)] = TeamMember{TeamID: inv.TeamID, UserID: userID, Role: inv.Role, CreatedAt: at, SSOSignedInAt: time.Now()}
		delete(m.notices, removalNoticeID(inv.TeamID, userID))
	}
	for k := range m.inviteGroups {
		inviteID, groupID, _ := strings.Cut(k, "\x00")
		g, ok := m.groups[groupID]
		// A mapped group's membership is the directory's, so an invite never lands in one.
		if inviteID != inv.ID || !ok || g.TeamID != inv.TeamID || g.Source != GroupSourceManual {
			continue
		}
		if _, ok := m.groupMembers[groupMemberKey(groupID, userID)]; !ok {
			m.groupMembers[groupMemberKey(groupID, userID)] = GroupMember{GroupID: groupID, UserID: userID, CreatedAt: at}
		}
	}
	return nil
}

func (m *MemoryStore) RenewInvite(_ context.Context, id, teamID, tokenHash, mailTokenHash string, expiresAt time.Time) (TeamInvite, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invites[id]
	if !ok || inv.TeamID != teamID || inv.AcceptedAt != nil {
		return TeamInvite{}, ErrInviteNotFound
	}
	inv.TokenHash, inv.MailTokenHash, inv.ExpiresAt = tokenHash, mailTokenHash, expiresAt
	m.invites[id] = inv
	return inv, nil
}

func (m *MemoryStore) DeleteInvite(_ context.Context, id, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invites[id]
	if !ok || inv.TeamID != teamID {
		return ErrInviteNotFound
	}
	delete(m.invites, id)
	return nil
}

func (m *MemoryStore) AddInviteToGroup(_ context.Context, inviteID, groupID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.invites[inviteID]; !ok {
		return ErrInviteNotFound
	}
	if _, ok := m.groups[groupID]; !ok {
		return ErrGroupNotFound
	}
	if _, ok := m.inviteGroups[inviteGroupKey(inviteID, groupID)]; !ok {
		m.inviteGroups[inviteGroupKey(inviteID, groupID)] = at
	}
	return nil
}

func (m *MemoryStore) RemoveInviteFromGroup(_ context.Context, inviteID, groupID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.inviteGroups, inviteGroupKey(inviteID, groupID))
	return nil
}

func (m *MemoryStore) ListGroupInvites(_ context.Context, groupID string) ([]TeamInvite, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	now := time.Now()
	out := []TeamInvite{}
	for k := range m.inviteGroups {
		inviteID, gid, _ := strings.Cut(k, "\x00")
		inv, ok := m.invites[inviteID]
		if gid == groupID && ok && inv.AcceptedAt == nil && now.Before(inv.ExpiresAt) {
			out = append(out, inv)
		}
	}
	// By the invite's own age, as the Postgres ORDER BY reads it.
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
