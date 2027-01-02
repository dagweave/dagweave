// A group is a named set of users in one team. A relation tuple can name it as
// the subject, so one grant covers a squad instead of a person.
//
// GroupStore is its own seam on MemoryStore and PostgresStore, the way TeamStore
// layers onto Store. It sits in the auth pool because group_members references
// users(id).
package auth

import (
	"context"
	"sort"
	"strings"
)

// GroupStore persists groups and their membership.
type GroupStore interface {
	// CreateGroup inserts a group. ErrGroupExists if (team, name) is taken, or if the
	// team already maps that directory group for the same connection.
	CreateGroup(ctx context.Context, g Group) error
	// GetGroup returns a group by id, or ErrGroupNotFound.
	GetGroup(ctx context.Context, id string) (Group, error)
	// ListGroups returns a team's groups, by name.
	ListGroups(ctx context.Context, teamID string) ([]Group, error)
	// RenameGroup renames a group. ErrGroupNotFound if absent, ErrGroupExists on a collision.
	RenameGroup(ctx context.Context, id, name string) error
	// DeleteGroup drops a group, its membership and every grant naming it, all at once.
	DeleteGroup(ctx context.Context, id string) error
	// AddGroupMember puts a user in a group. Idempotent, matching AddMember.
	AddGroupMember(ctx context.Context, m GroupMember) error
	// RemoveGroupMember takes a user out. Absent is not an error.
	RemoveGroupMember(ctx context.Context, groupID, userID string) error
	// ListGroupMembers returns a group's members, oldest first.
	ListGroupMembers(ctx context.Context, groupID string) ([]GroupMember, error)
	// GroupIDsForUser returns the ids of teamID's groups that userID is in.
	GroupIDsForUser(ctx context.Context, teamID, userID string) ([]string, error)
}

// groupMemberKey composites the (group, user) primary key for the Memory map.
func groupMemberKey(groupID, userID string) string { return groupID + "\x00" + userID }

// --- Memory implementation ---

func (m *MemoryStore) CreateGroup(_ context.Context, g Group) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.groups {
		if existing.TeamID != g.TeamID {
			continue
		}
		sameMapping := g.IDPGroupID != "" && existing.IDPGroupID == g.IDPGroupID && existing.OrganisationID == g.OrganisationID
		if existing.Name == g.Name || sameMapping {
			return ErrGroupExists
		}
	}
	m.groups[g.ID] = g
	return nil
}

func (m *MemoryStore) GetGroup(_ context.Context, id string) (Group, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.groups[id]
	if !ok {
		return Group{}, ErrGroupNotFound
	}
	return g, nil
}

func (m *MemoryStore) ListGroups(_ context.Context, teamID string) ([]Group, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Group{}
	for _, g := range m.groups {
		if g.TeamID == teamID {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemoryStore) RenameGroup(_ context.Context, id, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.groups[id]
	if !ok {
		return ErrGroupNotFound
	}
	for _, existing := range m.groups {
		if existing.ID != id && existing.TeamID == g.TeamID && existing.Name == name {
			return ErrGroupExists
		}
	}
	g.Name = name
	m.groups[id] = g
	return nil
}

func (m *MemoryStore) DeleteGroup(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.groups[id]; !ok {
		return ErrGroupNotFound
	}
	delete(m.groups, id)
	for k := range m.tuples {
		if k.subjectType == subjectTypeGroup && k.subjectID == id {
			delete(m.tuples, k)
		}
	}
	for k, gm := range m.groupMembers {
		if gm.GroupID == id {
			delete(m.groupMembers, k)
		}
	}
	for k := range m.inviteGroups {
		if strings.HasSuffix(k, "\x00"+id) {
			delete(m.inviteGroups, k)
		}
	}
	return nil
}

func (m *MemoryStore) AddGroupMember(_ context.Context, gm GroupMember) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.groups[gm.GroupID]; !ok {
		return ErrGroupNotFound
	}
	k := groupMemberKey(gm.GroupID, gm.UserID)
	if _, ok := m.groupMembers[k]; ok {
		return nil
	}
	m.groupMembers[k] = gm
	return nil
}

func (m *MemoryStore) RemoveGroupMember(_ context.Context, groupID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.groupMembers, groupMemberKey(groupID, userID))
	return nil
}

func (m *MemoryStore) ListGroupMembers(_ context.Context, groupID string) ([]GroupMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []GroupMember{}
	for _, gm := range m.groupMembers {
		if gm.GroupID == groupID {
			out = append(out, gm)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) GroupIDsForUser(_ context.Context, teamID, userID string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []string{}
	for _, gm := range m.groupMembers {
		if gm.UserID != userID {
			continue
		}
		if g, ok := m.groups[gm.GroupID]; ok && g.TeamID == teamID {
			out = append(out, g.ID)
		}
	}
	sort.Strings(out)
	return out, nil
}
