package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type removalNoticeStore interface {
	Store
	TeamStore
	InviteStore
}

// A removal by somebody else leaves one notice, until it is dismissed or the person is back.
func removalNotices(t *testing.T, st removalNoticeStore) {
	t.Helper()
	ctx, now := context.Background(), time.Now()
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"ann", "ben"} {
		ok(st.CreateUser(ctx, User{ID: id, Email: id + "@example.com", CreatedAt: now}))
	}
	for id, name := range map[string]string{"t1": "Zebra", "t2": "Acme", "t3": "Acme"} {
		ok(st.CreateTeam(ctx, Team{ID: id, Name: name, CreatedAt: now}))
	}
	join := func(team, user string) {
		t.Helper()
		ok(st.AddMember(ctx, TeamMember{TeamID: team, UserID: user, Role: RoleEditor, CreatedAt: now}))
	}
	names := func(user string) []string {
		t.Helper()
		got, err := st.RemovalNotices(ctx, user)
		ok(err)
		out := []string{}
		for _, n := range got {
			if n.ID == "" || n.UserID != user {
				t.Fatalf("notice of %s = %+v", user, n)
			}
			out = append(out, n.TeamName)
		}
		return out
	}
	want := func(when, user string, teams ...string) {
		t.Helper()
		if got := names(user); !slices.Equal(got, teams) {
			t.Fatalf("%s, %s is told of %q, want %q", when, user, got, teams)
		}
	}

	if err := st.RemoveMemberByOther(ctx, "t1", "ann"); !errors.Is(err, ErrMemberNotFound) {
		t.Fatalf("removing somebody who is no member = %v", err)
	}
	want("never a member", "ann")

	join("t1", "ann")
	ok(st.RemoveMember(ctx, "t1", "ann"))
	want("left by choice", "ann")

	for _, team := range []string{"t1", "t2", "t3"} {
		join(team, "ann")
		ok(st.RemoveMemberByOther(ctx, team, "ann"))
	}
	join("t1", "ben")
	ok(st.RemoveMemberByOther(ctx, "t1", "ben"))
	if _, err := st.GetMembership(ctx, "t1", "ben"); !errors.Is(err, ErrMemberNotFound) {
		t.Fatalf("ben's membership after the removal: %v", err)
	}
	want("removed from three", "ann", "Acme", "Acme", "Zebra")
	want("removed from one", "ben", "Zebra")

	// Added back to one of the two that share a name.
	join("t2", "ann")
	want("added back", "ann", "Acme", "Zebra")
	_, err := st.CreateInvite(ctx, TeamInvite{ID: "i1", TeamID: "t3", Email: "ann@example.com", Role: RoleEditor, TokenHash: "h1", ExpiresAt: now.Add(time.Hour)})
	ok(err)
	ok(st.AcceptInvite(ctx, "h1", "ann", now))
	want("accepted an invite back", "ann", "Zebra")

	theirs, err := st.RemovalNotices(ctx, "ann")
	ok(err)
	ok(st.DismissRemovalNotice(ctx, "ben", theirs[0].ID))
	want("ben dismissed hers", "ann", "Zebra")
	ok(st.DismissRemovalNotice(ctx, "ann", "no such notice"))
	ok(st.DismissRemovalNotice(ctx, "ann", theirs[0].ID))
	want("dismissed", "ann")
	want("ann dismissed hers", "ben", "Zebra")

	// A second removal is news again, under the name the team has now.
	join("t1", "ann")
	ok(st.RenameTeam(ctx, "t1", "Yak"))
	ok(st.RemoveMemberByOther(ctx, "t1", "ann"))
	want("removed again", "ann", "Yak")
}

func TestRemovalNotices(t *testing.T) { removalNotices(t, NewMemoryStore()) }
