// Group grants in the embedded checker. The migration case matters most: a tuple
// with no subject relation names a user directly, and it has to keep deciding
// exactly as it did. Anything else here is a security incident on a deployed
// authorization model, not a failing test.
package authz

import (
	"context"
	"testing"
)

// fakeGroupMembers maps user id to the group ids they belong to.
type fakeGroupMembers map[string][]string

func (f fakeGroupMembers) GroupsFor(_ context.Context, _, userID string) ([]string, error) {
	return f[userID], nil
}

// A tuple on the group lets its members in, and leaves everyone else out.
func TestGroupGrantReachesMembers(t *testing.T) {
	ctx := context.Background()
	owners := fakeOwners{wf: "t1"}
	members := fakeMembers{"t1": {"alice": RoleNone, "bob": RoleNone}}
	groups := fakeGroupMembers{"alice": {"g1"}}
	tuples := memTuples{}

	c := NewEmbedded(tuples, members, owners, groups)
	if err := c.Grant(ctx, wf, RoleEditor.String(), Subject{GroupID: "g1"}); err != nil {
		t.Fatalf("Grant to group: %v", err)
	}

	got, err := c.Can(ctx, Subject{UserID: "alice"}, ActionWorkflowWrite, wf)
	if err != nil || !got {
		t.Fatalf("alice (in g1) write = %v, %v; want true", got, err)
	}
	got, err = c.Can(ctx, Subject{UserID: "bob"}, ActionWorkflowWrite, wf)
	if err != nil || got {
		t.Fatalf("bob (not in g1) write = %v, %v; want false", got, err)
	}
}

// The migration proof: a pre-groups tuple decides the same way with or without a group seam.
func TestUserGrantUnchangedByGroups(t *testing.T) {
	ctx := context.Background()
	owners := fakeOwners{wf: "t1"}
	members := fakeMembers{"t1": {"carol": RoleNone}}

	// A plain user tuple, no group anywhere.
	legacy := memTuples{}
	legacy[tkey(wf, RoleEditor.String(), Subject{UserID: "carol"})] = true

	for name, groups := range map[string]GroupMemberships{
		"no group seam":    nil,
		"group seam wired": fakeGroupMembers{},
	} {
		c := NewEmbedded(legacy, members, owners, groups)
		for _, tc := range []struct {
			act  Action
			want bool
		}{
			{ActionWorkflowRead, true},
			{ActionWorkflowWrite, true},
			{ActionWorkflowRun, true},
			{ActionWorkflowDelete, false},
		} {
			got, err := c.Can(ctx, Subject{UserID: "carol"}, tc.act, wf)
			if err != nil {
				t.Fatalf("%s: Can(%s): %v", name, tc.act, err)
			}
			if got != tc.want {
				t.Errorf("%s: Can(carol, %s) = %v, want %v", name, tc.act, got, tc.want)
			}
		}
	}
}

// The relation table, one half: runner covers run and nothing else.
func TestRunnerGrantIsRunOnly(t *testing.T) {
	ctx := context.Background()
	owners := fakeOwners{wf: "t1"}
	members := fakeMembers{"t1": {"dave": RoleNone}}
	groups := fakeGroupMembers{"dave": {"ops"}}
	tuples := memTuples{}

	c := NewEmbedded(tuples, members, owners, groups)
	if err := c.Grant(ctx, wf, RelationRunner, Subject{GroupID: "ops"}); err != nil {
		t.Fatalf("Grant runner: %v", err)
	}
	for _, tc := range []struct {
		act  Action
		want bool
	}{
		{ActionWorkflowRun, true},
		{ActionWorkflowWrite, false},
		{ActionWorkflowRead, false},
		{ActionWorkflowDelete, false},
	} {
		got, err := c.Can(ctx, Subject{UserID: "dave"}, tc.act, wf)
		if err != nil {
			t.Fatalf("Can(%s): %v", tc.act, err)
		}
		if got != tc.want {
			t.Errorf("runner group, Can(dave, %s) = %v, want %v", tc.act, got, tc.want)
		}
	}
}

// The other half: deleter covers delete and nothing else.
func TestDeleterGrantIsDeleteOnly(t *testing.T) {
	ctx := context.Background()
	owners := fakeOwners{wf: "t1"}
	members := fakeMembers{"t1": {"erin": RoleNone}}
	tuples := memTuples{}

	c := NewEmbedded(tuples, members, owners, nil)
	if err := c.Grant(ctx, wf, RelationDeleter, Subject{UserID: "erin"}); err != nil {
		t.Fatalf("Grant deleter: %v", err)
	}
	got, err := c.Can(ctx, Subject{UserID: "erin"}, ActionWorkflowDelete, wf)
	if err != nil || !got {
		t.Fatalf("deleter delete = %v, %v; want true", got, err)
	}
	got, err = c.Can(ctx, Subject{UserID: "erin"}, ActionWorkflowWrite, wf)
	if err != nil || got {
		t.Fatalf("deleter write = %v, %v; want false", got, err)
	}
}

// GroupsFor is asked about the owning team, so a group elsewhere cannot leak in.
func TestGroupsResolveAgainstTheOwningTeam(t *testing.T) {
	ctx := context.Background()
	seen := ""
	c := NewEmbedded(memTuples{}, fakeMembers{"t1": {"frank": RoleNone}}, fakeOwners{wf: "t1"}, groupSpy{team: &seen})
	if _, err := c.Can(ctx, Subject{UserID: "frank"}, ActionWorkflowRead, wf); err != nil {
		t.Fatalf("Can: %v", err)
	}
	if seen != "t1" {
		t.Errorf("GroupsFor asked about team %q, want the owning team t1", seen)
	}
}

// groupSpy records which team the checker asked about.
type groupSpy struct{ team *string }

func (g groupSpy) GroupsFor(_ context.Context, teamID, _ string) ([]string, error) {
	*g.team = teamID
	return nil, nil
}
