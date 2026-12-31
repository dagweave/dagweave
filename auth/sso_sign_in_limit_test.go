package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemorySSOSignInLimit(t *testing.T) {
	runSSOSignInLimit(t, NewMemoryStore())
}

func runSSOSignInLimit(t *testing.T, st interface {
	TeamStore
	SSOStore
	InviteStore
	CreateUser(ctx context.Context, u User) error
}) {
	t.Helper()
	ctx := context.Background()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	for _, id := range []string{"u-ann", "u-bob", "u-cat", "u-dee"} {
		must("CreateUser "+id, st.CreateUser(ctx, User{ID: id, Email: id + "@acme.io"}))
	}
	for _, id := range []string{"acme", "hooli"} {
		must("CreateTeam "+id, st.CreateTeam(ctx, Team{ID: id, Name: id}))
		for _, u := range []string{"u-ann", "u-bob"} {
			// A time the caller offers is ignored: the clock starts at joining.
			must("AddMember", st.AddMember(ctx, TeamMember{TeamID: id, UserID: u, Role: RoleOwner,
				CreatedAt: time.Now(), SSOSignedInAt: time.Now().AddDate(-1, 0, 0)}))
		}
	}

	// Postgres stamps with its own clock, so allow it to differ a little from this one.
	recent := func(at time.Time) bool { return time.Since(at).Abs() < time.Minute }
	old := time.Now().AddDate(0, 0, -40).Truncate(time.Second)
	members := []struct{ team, user string }{{"acme", "u-ann"}, {"acme", "u-bob"}, {"hooli", "u-ann"}, {"hooli", "u-bob"}}
	// Read both ways, because the gate gets one membership and the settings pane lists them.
	clock := func(team, user string) time.Time {
		t.Helper()
		m, err := st.GetMembership(ctx, team, user)
		must("GetMembership "+team+" "+user, err)
		listed, err := st.ListMembers(ctx, team)
		must("ListMembers "+team, err)
		for _, l := range listed {
			if l.UserID == user {
				if !l.SSOSignedInAt.Equal(m.SSOSignedInAt) {
					t.Errorf("%s on %s: listed clock %v, read alone %v", user, team, l.SSOSignedInAt, m.SSOSignedInAt)
				}
				return m.SSOSignedInAt
			}
		}
		t.Fatalf("%s is not listed on %s", user, team)
		return time.Time{}
	}
	age := func() {
		t.Helper()
		for _, m := range members {
			must("RecordSSOSignIn", st.RecordSSOSignIn(ctx, m.team, m.user, old))
		}
	}
	// restarted names the team whose clocks should have moved; every other clock still reads old.
	check := func(when, restarted string) {
		t.Helper()
		for _, m := range members {
			at := clock(m.team, m.user)
			if m.team == restarted && !recent(at) {
				t.Errorf("%s: %s on %s reads %v, want about now", when, m.user, m.team, at)
			}
			if m.team != restarted && !at.Equal(old) {
				t.Errorf("%s: %s on %s reads %v, want it left at %v", when, m.user, m.team, at, old)
			}
		}
	}

	for _, m := range members {
		if at := clock(m.team, m.user); !recent(at) {
			t.Errorf("new member %s on %s reads %v, want about now", m.user, m.team, at)
		}
	}
	_, err := st.CreateInvite(ctx, TeamInvite{TeamID: "acme", Email: "u-cat@acme.io", Role: RoleViewer,
		TokenHash: "h-cat", ExpiresAt: time.Now().Add(time.Hour)})
	must("CreateInvite", err)
	must("AcceptInvite", st.AcceptInvite(ctx, "h-cat", "u-cat", old))
	if at := clock("acme", "u-cat"); !recent(at) {
		t.Errorf("invited member reads %v, want about now", at)
	}

	age()
	check("after one sign-in each", "")
	now := time.Now().Truncate(time.Second)
	must("RecordSSOSignIn", st.RecordSSOSignIn(ctx, "acme", "u-ann", now))
	for _, m := range members {
		want := old
		if m.team == "acme" && m.user == "u-ann" {
			want = now
		}
		if at := clock(m.team, m.user); !at.Equal(want) {
			t.Errorf("%s on %s reads %v, want %v", m.user, m.team, at, want)
		}
	}
	if err := st.RecordSSOSignIn(ctx, "acme", "u-dee", now); !errors.Is(err, ErrMemberNotFound) {
		t.Errorf("RecordSSOSignIn for a stranger = %v, want ErrMemberNotFound", err)
	}

	if err := st.SetSSOSignInLimit(ctx, "acme", 3); !errors.Is(err, ErrSSONotConfigured) {
		t.Errorf("SetSSOSignInLimit with no connection = %v, want ErrSSONotConfigured", err)
	}
	if err := st.SetSSOEnforced(ctx, "acme", true); !errors.Is(err, ErrSSONotConfigured) {
		t.Errorf("SetSSOEnforced with no connection = %v, want ErrSSONotConfigured", err)
	}
	// The caller's limit is ignored on a save.
	save := func(domain string) {
		t.Helper()
		must("SaveSSOConnection", st.SaveSSOConnection(ctx, SSOConnection{TeamID: "acme", HDDomain: domain, SignInLimitDays: 22}))
	}
	limit := func(when, domain string, want int) {
		t.Helper()
		byTeam, err := st.SSOConnectionByTeam(ctx, "acme")
		must("SSOConnectionByTeam", err)
		byDomain, err := st.SSOConnectionsInForceByDomain(ctx, domain)
		must("SSOConnectionsInForceByDomain", err)
		if len(byDomain) != 1 {
			t.Fatalf("%s: %d connections in force for %s, want 1", when, len(byDomain), domain)
		}
		if byTeam.SignInLimitDays != want || byDomain[0].SignInLimitDays != want {
			t.Errorf("%s: limit = %d by team and %d by domain, want %d", when, byTeam.SignInLimitDays, byDomain[0].SignInLimitDays, want)
		}
	}
	save("acme.io")
	limit("new connection", "acme.io", 7)
	for _, days := range []int{1, 30, 0, 14} {
		must("SetSSOSignInLimit", st.SetSSOSignInLimit(ctx, "acme", days))
		limit("after setting", "acme.io", days)
	}
	for _, days := range []int{-1, 31} {
		if err := st.SetSSOSignInLimit(ctx, "acme", days); !errors.Is(err, ErrSSOSignInLimit) {
			t.Errorf("SetSSOSignInLimit(%d) = %v, want ErrSSOSignInLimit", days, err)
		}
		limit("after a refused value", "acme.io", 14)
	}
	save("acme.io")
	limit("saved again", "acme.io", 14)
	save("acme.dev")
	limit("saved with another domain", "acme.dev", 14)

	age()
	if err := st.SetSSOEnforced(ctx, "acme", true); !errors.Is(err, ErrSSONotVerified) {
		t.Errorf("SetSSOEnforced unverified = %v, want ErrSSONotVerified", err)
	}
	check("enforcement refused", "")
	must("VerifySSOConnection", st.VerifySSOConnection(ctx, "acme", time.Now()))
	enforce := func(on bool) {
		t.Helper()
		age()
		must("SetSSOEnforced", st.SetSSOEnforced(ctx, "acme", on))
	}
	enforce(true)
	check("enforcement turned on", "acme")
	enforce(true)
	check("set to true again", "")
	enforce(false)
	check("turned off", "")
	enforce(true)
	check("turned on again", "acme")
	age()
	must("SetSSOSignInLimit", st.SetSSOSignInLimit(ctx, "acme", 1))
	check("limit changed", "")
}
