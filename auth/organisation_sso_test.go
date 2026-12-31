// One contract for an organisation's single sign-on, driven over both stores:
// the settings it holds, which connection is in force where, who may hold a
// domain, when the machine clocks restart, which teams conflict, which group
// mappings count and whom a connection binds.
package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

type organisationSSOStores interface {
	Store
	TeamStore
	GroupStore
	OrganisationStore
	SSOStore
	SyncStore
	SSOBindStore
}

func TestMemoryOrganisationSSO(t *testing.T) { runOrganisationSSO(t, NewMemoryStore()) }

// orgSSO is one subtest's own teams, people and organisations, so that the subtests share one database.
type orgSSO struct {
	t   *testing.T
	st  organisationSSOStores
	ctx context.Context
	tag string
}

var orgSSOOld = time.Now().AddDate(0, 0, -40).Truncate(time.Second)

func (f *orgSSO) must(what string, err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatalf("%s: %v", what, err)
	}
}

func (f *orgSSO) refused(what string, err, want error) {
	f.t.Helper()
	if !errors.Is(err, want) {
		f.t.Fatalf("%s = %v, want %v", what, err, want)
	}
}

func (f *orgSSO) id(name string) string     { return name + "-" + f.tag }
func (f *orgSSO) domain(name string) string { return name + "-" + f.tag + ".example" }

func (f *orgSSO) user(name, domain string) User {
	f.t.Helper()
	u := User{ID: f.id(name), Email: name + "-" + f.tag + "@" + domain, CreatedAt: time.Now()}
	f.must("CreateUser", f.st.CreateUser(f.ctx, u))
	return u
}

func (f *orgSSO) team(name string, members ...User) string {
	f.t.Helper()
	id := f.id(name)
	f.must("CreateTeam", f.st.CreateTeam(f.ctx, Team{ID: id, Name: id, CreatedAt: time.Now()}))
	for _, u := range members {
		f.must("AddMember", f.st.AddMember(f.ctx, TeamMember{TeamID: id, UserID: u.ID, Role: RoleEditor, CreatedAt: time.Now()}))
	}
	return id
}

// org makes an organisation of teams, the first of which creates it.
func (f *orgSSO) org(name string, teams ...string) string {
	f.t.Helper()
	id := f.id(name)
	f.must("CreateOrganisation", f.st.CreateOrganisation(f.ctx, Organisation{ID: id, Name: id, CreatedAt: time.Now()},
		teams[0], f.user(name+"-admin", "admins.example").ID))
	for _, team := range teams[1:] {
		f.must("join", f.join(id, team))
	}
	return id
}

func (f *orgSSO) join(orgID, teamID string) error {
	f.t.Helper()
	f.must("InviteTeam", f.st.InviteTeam(f.ctx, orgID, teamID))
	return f.st.AcceptOrganisationInvite(f.ctx, orgID, teamID)
}

// configure gives a team or an organisation a verified connection, required or not.
func (f *orgSSO) configure(c SSOConnection, enforced bool) {
	f.t.Helper()
	if c.OrganisationID != "" {
		f.must("SaveOrganisationSSO", f.st.SaveOrganisationSSO(f.ctx, c))
		f.must("VerifyOrganisationSSO", f.st.VerifyOrganisationSSO(f.ctx, c.OrganisationID, time.Now()))
		f.must("SetOrganisationSSOEnforced", f.st.SetOrganisationSSOEnforced(f.ctx, c.OrganisationID, enforced))
		return
	}
	f.must("SaveSSOConnection", f.st.SaveSSOConnection(f.ctx, c))
	f.must("VerifySSOConnection", f.st.VerifySSOConnection(f.ctx, c.TeamID, time.Now()))
	f.must("SetSSOEnforced", f.st.SetSSOEnforced(f.ctx, c.TeamID, enforced))
}

func (f *orgSSO) requireOrg(orgID string, on bool) {
	f.t.Helper()
	f.must(fmt.Sprintf("SetOrganisationSSOEnforced %v", on), f.st.SetOrganisationSSOEnforced(f.ctx, orgID, on))
}

func (f *orgSSO) inForce(when, teamID, wantTeam, wantOrg string) SSOConnection {
	f.t.Helper()
	c, err := f.st.SSOConnectionInForce(f.ctx, teamID)
	f.must(when+": SSOConnectionInForce", err)
	if c.TeamID != wantTeam || c.OrganisationID != wantOrg {
		f.t.Fatalf("%s: %s uses the connection of team %q, organisation %q; want team %q, organisation %q",
			when, teamID, c.TeamID, c.OrganisationID, wantTeam, wantOrg)
	}
	return c
}

// holders names whose connections are in force for a domain, in the order returned.
func (f *orgSSO) holders(when, domain string, want ...string) {
	f.t.Helper()
	cs, err := f.st.SSOConnectionsInForceByDomain(f.ctx, domain)
	f.must(when+": SSOConnectionsInForceByDomain", err)
	got := []string{}
	for _, c := range cs {
		got = append(got, c.OrganisationID+c.TeamID)
		if c.HDDomain != NormalizeDomain(domain) {
			f.t.Errorf("%s: asked for %s and got %s", when, domain, c.HDDomain)
		}
	}
	if !slices.Equal(got, want) && len(got)+len(want) > 0 {
		f.t.Fatalf("%s: %s is in force for %v, want %v", when, domain, got, want)
	}
}

func (f *orgSSO) clock(teamID string, u User) time.Time {
	f.t.Helper()
	m, err := f.st.GetMembership(f.ctx, teamID, u.ID)
	f.must("GetMembership", err)
	return m.SSOSignedInAt
}

func (f *orgSSO) age(u User, teams ...string) {
	f.t.Helper()
	for _, id := range teams {
		f.must("RecordSSOSignIn", f.st.RecordSSOSignIn(f.ctx, id, u.ID, orgSSOOld))
	}
}

// restarts ages u's clocks on teams, runs do, and checks that only the clocks on want moved.
func (f *orgSSO) restarts(when string, u User, teams []string, do func(), want ...string) {
	f.t.Helper()
	f.age(u, teams...)
	do()
	for _, id := range teams {
		at := f.clock(id, u)
		if moved := time.Since(at).Abs() < time.Minute; slices.Contains(want, id) != moved {
			f.t.Errorf("%s: the clock on %s reads %v; restarted = %v, want %v", when, id, at, moved, !moved)
		} else if !moved && !at.Equal(orgSSOOld) {
			f.t.Errorf("%s: the clock on %s reads %v, want it left at %v", when, id, at, orgSSOOld)
		}
	}
}

func (f *orgSSO) mapping(teamID, orgID, name, idp string, role Group, members ...User) string {
	f.t.Helper()
	g := Group{ID: f.id(teamID + name), TeamID: teamID, Name: name, Source: GroupSourceIDP, IDPGroupID: idp,
		SSORole: role.SSORole, OrganisationID: orgID, CreatedAt: time.Now()}
	f.must("CreateGroup", f.st.CreateGroup(f.ctx, g))
	for _, u := range members {
		f.must("AddGroupMember", f.st.AddGroupMember(f.ctx, GroupMember{GroupID: g.ID, UserID: u.ID, CreatedAt: time.Now()}))
	}
	return g.ID
}

func runOrganisationSSO(t *testing.T, st organisationSSOStores) {
	run := func(name string, test func(t *testing.T, f *orgSSO)) {
		t.Run(name, func(t *testing.T) {
			test(t, &orgSSO{t: t, st: st, ctx: context.Background(), tag: mustID(t)[:8]})
		})
	}

	run("settings", func(t *testing.T, f *orgSSO) {
		org := f.org("org", f.team("a"))
		_, err := st.SSOConnectionByOrganisation(f.ctx, org)
		f.refused("reading none", err, ErrSSONotConfigured)
		f.refused("verifying none", st.VerifyOrganisationSSO(f.ctx, org, time.Now()), ErrSSONotConfigured)
		f.refused("requiring none", st.SetOrganisationSSOEnforced(f.ctx, org, true), ErrSSONotConfigured)
		f.refused("limiting none", st.SetOrganisationSSOSignInLimit(f.ctx, org, 3), ErrSSONotConfigured)
		f.must("deleting none", st.DeleteOrganisationSSO(f.ctx, org))
		f.refused("saving for no organisation",
			st.SaveOrganisationSSO(f.ctx, SSOConnection{OrganisationID: "nobody", HDDomain: f.domain("x")}), ErrOrganisationNotFound)

		save := func(domain, provider, subject string) SSOConnection {
			t.Helper()
			f.must("save", st.SaveOrganisationSSO(f.ctx, SSOConnection{OrganisationID: org, TeamID: f.id("a"), HDDomain: domain,
				Provider: provider, AdminSubject: subject, SignInLimitDays: 22, Enforced: true}))
			c, err := st.SSOConnectionByOrganisation(f.ctx, org)
			f.must("read", err)
			return c
		}
		c := save("  "+upper(f.domain("acme")), "", "boss@acme")
		if c.OrganisationID != org || c.TeamID != "" || c.Provider != ProviderGoogle || c.HDDomain != f.domain("acme") ||
			c.AdminSubject != "boss@acme" || c.VerifiedAt != nil || c.Enforced || c.SignInLimitDays != DefaultSSOSignInLimitDays || c.CreatedAt.IsZero() {
			t.Fatalf("a new connection reads %+v", c)
		}
		f.refused("requiring it unproved", st.SetOrganisationSSOEnforced(f.ctx, org, true), ErrSSONotVerified)
		f.must("verify", st.VerifyOrganisationSSO(f.ctx, org, ssoVerifiedAt, "eng", "ops"))
		f.requireOrg(org, true)
		for _, days := range []int{0, 30, 14} {
			f.must("limit", st.SetOrganisationSSOSignInLimit(f.ctx, org, days))
			if c, _ := st.SSOConnectionByOrganisation(f.ctx, org); c.SignInLimitDays != days {
				t.Errorf("limit reads %d after setting %d", c.SignInLimitDays, days)
			}
		}
		for _, days := range []int{-1, 31} {
			f.refused("limit out of range", st.SetOrganisationSSOSignInLimit(f.ctx, org, days), ErrSSOSignInLimit)
		}
		c = save(f.domain("acme"), "", "")
		if c.VerifiedAt == nil || !c.VerifiedAt.Equal(ssoVerifiedAt) || !c.Enforced || c.AdminSubject != "boss@acme" ||
			c.SignInLimitDays != 14 || !slices.Equal(c.TestGroups, []string{"eng", "ops"}) {
			t.Fatalf("saving it unchanged left %+v", c)
		}
		for _, change := range [][2]string{{f.domain("moved"), ProviderGoogle}, {f.domain("moved"), ProviderOIDC}} {
			f.must("verify", st.VerifyOrganisationSSO(f.ctx, org, ssoVerifiedAt, "eng"))
			f.requireOrg(org, true)
			if c := save(change[0], change[1], ""); c.VerifiedAt != nil || c.Enforced || len(c.TestGroups) != 0 || c.SignInLimitDays != 14 {
				t.Errorf("moving to %v kept the proof or the requirement, or lost the limit: %+v", change, c)
			}
		}
		f.must("delete", st.DeleteOrganisationSSO(f.ctx, org))
		_, err = st.SSOConnectionByOrganisation(f.ctx, org)
		f.refused("reading a deleted one", err, ErrSSONotConfigured)
	})

	run("which connection is in force", func(t *testing.T, f *orgSSO) {
		a, b, c := f.team("a"), f.team("b"), f.team("c")
		org := f.org("org", a, b)
		shared, own := f.domain("shared"), f.domain("own")
		_, err := st.SSOConnectionInForce(f.ctx, a)
		f.refused("with none at all", err, ErrSSONotConfigured)
		_, err = st.SSOConnectionInForce(f.ctx, "nobody")
		f.refused("for no team", err, ErrSSONotConfigured)
		f.holders("with none at all", shared)

		f.configure(SSOConnection{TeamID: a, HDDomain: shared}, true)
		f.must("save with a stray organisation", st.SaveSSOConnection(f.ctx, SSOConnection{TeamID: a, OrganisationID: org, HDDomain: shared}))
		f.configure(SSOConnection{TeamID: c, HDDomain: own}, false)
		f.configure(SSOConnection{OrganisationID: org, HDDomain: shared, Provider: ProviderOIDC}, false)
		f.inForce("the organisation's is not required", a, a, "")
		_, err = st.SSOConnectionInForce(f.ctx, b)
		f.refused("a team with none, the organisation's not required", err, ErrSSONotConfigured)
		f.holders("the organisation's is not required", upper(shared), a)

		f.requireOrg(org, true)
		for _, id := range []string{a, b} {
			if got := f.inForce("the organisation's is required", id, "", org); got.Provider != ProviderOIDC || !got.Enforced || got.VerifiedAt == nil {
				t.Errorf("in force for %s: %+v", id, got)
			}
		}
		f.inForce("a team outside", c, c, "")
		f.holders("the organisation's is required", shared, org)
		f.holders("a domain outside", own, c)
		if kept, err := st.SSOConnectionByTeam(f.ctx, a); err != nil || kept.TeamID != a || !kept.Enforced {
			t.Fatalf("the team's own row was not kept: %+v, %v", kept, err)
		}

		f.must("leave", st.LeaveOrganisation(f.ctx, a))
		f.inForce("after leaving", a, a, "")
		f.holders("after leaving, both hold it", shared, org, a)
		f.must("rejoin", f.join(org, a))
		f.inForce("after rejoining", a, "", org)
		f.requireOrg(org, false)
		f.inForce("no longer required", a, a, "")
		f.requireOrg(org, true)
		f.must("delete", st.DeleteOrganisationSSO(f.ctx, org))
		f.inForce("deleted", a, a, "")
	})

	run("who may hold a domain", func(t *testing.T, f *orgSSO) {
		a, b, outside, other := f.team("a"), f.team("b"), f.team("outside"), f.team("other")
		org, org2 := f.org("org", a, b), f.org("org2", other)
		saveTeam := func(id, domain string) error {
			return st.SaveSSOConnection(f.ctx, SSOConnection{TeamID: id, HDDomain: domain})
		}
		saveOrg := func(id, domain string) error {
			return st.SaveOrganisationSSO(f.ctx, SSOConnection{OrganisationID: id, HDDomain: domain})
		}
		f.must("a", saveTeam(a, f.domain("ours")))
		f.must("outside", saveTeam(outside, f.domain("theirs")))
		f.refused("the organisation takes an outside team's", saveOrg(org, upper(f.domain("theirs"))), ErrSSODomainTaken)
		f.must("the organisation takes its own team's", saveOrg(org, f.domain("ours")))
		f.refused("another organisation takes it", saveOrg(org2, f.domain("ours")), ErrSSODomainTaken)
		f.must("the organisation takes a free one", saveOrg(org, f.domain("free")))
		f.refused("another organisation takes one only it holds", saveOrg(org2, upper(f.domain("free"))), ErrSSODomainTaken)
		f.must("a team in it takes the same", saveTeam(b, f.domain("free")))
		f.refused("a team in it takes another team's", saveTeam(b, f.domain("ours")), ErrSSODomainTaken)
		f.refused("a team outside takes the organisation's", saveTeam(outside, upper(f.domain("free"))), ErrSSODomainTaken)
		f.refused("a team of another organisation takes it", saveTeam(other, f.domain("free")), ErrSSODomainTaken)
		f.refused("another organisation takes one two hold", saveOrg(org2, f.domain("free")), ErrSSODomainTaken)

		f.must("leave", st.LeaveOrganisation(f.ctx, b))
		f.must("the team that left saves it again", saveTeam(b, f.domain("free")))
		f.must("the organisation saves it again", saveOrg(org, f.domain("free")))
		f.must("the team that left moves away", saveTeam(b, f.domain("elsewhere")))
		f.refused("and cannot come back", saveTeam(b, f.domain("free")), ErrSSODomainTaken)
		f.must("delete", st.DeleteOrganisationSSO(f.ctx, org))
		f.must("a deleted connection frees its domain", saveTeam(outside, f.domain("free")))

		// Two saves at once: one of them holds the domain afterwards, never both.
		for i := range 20 {
			domain := f.domain(fmt.Sprintf("race%d", i))
			errs := make(chan error, 2)
			go func() { errs <- saveTeam(outside, domain) }()
			go func() { errs <- saveOrg(org, domain) }()
			first, second := <-errs, <-errs
			if (first == nil) == (second == nil) {
				t.Fatalf("round %d: saving one domain twice at once gave %v and %v, want one refused", i, first, second)
			}
			if err := errors.Join(first, second); !errors.Is(err, ErrSSODomainTaken) {
				t.Fatalf("round %d: refused with %v", i, err)
			}
		}
	})

	run("clocks", func(t *testing.T, f *orgSSO) {
		ann, bob := f.user("ann", "x.example"), f.user("bob", "x.example")
		a, b, c := f.team("a", ann, bob), f.team("b", ann), f.team("c", ann)
		org := f.org("org", a, b)
		all := []string{a, b, c}
		f.configure(SSOConnection{TeamID: a, HDDomain: f.domain("a")}, true)
		f.configure(SSOConnection{TeamID: b, HDDomain: f.domain("b")}, false)
		f.configure(SSOConnection{OrganisationID: org, HDDomain: f.domain("org")}, false)

		f.restarts("requiring it", ann, all, func() { f.requireOrg(org, true) }, a, b)
		f.restarts("requiring it again", ann, all, func() { f.requireOrg(org, true) })
		f.restarts("saving it unchanged", ann, all, func() {
			f.must("save", st.SaveOrganisationSSO(f.ctx, SSOConnection{OrganisationID: org, HDDomain: f.domain("org")}))
		})
		f.restarts("a team toggling its own while set aside", ann, all, func() {
			f.must("off", st.SetSSOEnforced(f.ctx, a, false))
			f.must("on", st.SetSSOEnforced(f.ctx, a, true))
		})
		f.restarts("no longer requiring it", ann, all, func() { f.requireOrg(org, false) }, a)
		f.restarts("turning it off twice", ann, all, func() { f.requireOrg(org, false) })
		f.restarts("deleting it while not required", ann, all, func() { f.must("delete", st.DeleteOrganisationSSO(f.ctx, org)) })

		again := func() { f.configure(SSOConnection{OrganisationID: org, HDDomain: f.domain("org")}, true) }
		again()
		f.restarts("changing its domain", ann, all, func() {
			f.must("save", st.SaveOrganisationSSO(f.ctx, SSOConnection{OrganisationID: org, HDDomain: f.domain("org2")}))
		}, a)
		again()
		f.restarts("changing its provider", ann, all, func() {
			f.must("save", st.SaveOrganisationSSO(f.ctx, SSOConnection{OrganisationID: org, HDDomain: f.domain("org"), Provider: ProviderSAML}))
		}, a)
		again()
		f.restarts("deleting it", ann, all, func() { f.must("delete", st.DeleteOrganisationSSO(f.ctx, org)) }, a)

		f.restarts("leaving while it is not required", ann, all, func() { f.must("leave", st.LeaveOrganisation(f.ctx, a)) })
		f.restarts("joining while it is not required", ann, all, func() { f.must("join", f.join(org, a)) })
		again()
		f.restarts("leaving with its own required", ann, all, func() { f.must("leave", st.LeaveOrganisation(f.ctx, a)) }, a)
		f.restarts("leaving with its own not required", ann, all, func() { f.must("leave", st.LeaveOrganisation(f.ctx, b)) })
		f.restarts("joining while it is required", ann, all, func() { f.must("join", f.join(org, a)) }, a)
		f.must("join", f.join(org, b))

		// One sign-in counts on every team the person is in there, and for nobody else.
		f.age(bob, a)
		at := time.Now().AddDate(0, 0, -1).Truncate(time.Second)
		f.age(ann, all...)
		f.must("record", st.RecordOrganisationSSOSignIn(f.ctx, org, ann.ID, at))
		for id, want := range map[string]time.Time{a: at, b: at, c: orgSSOOld} {
			if got := f.clock(id, ann); !got.Equal(want) {
				t.Errorf("after one sign-in the clock on %s reads %v, want %v", id, got, want)
			}
		}
		if got := f.clock(a, bob); !got.Equal(orgSSOOld) {
			t.Errorf("somebody else's clock moved to %v", got)
		}
		stranger := f.user("stranger", "x.example")
		f.refused("a sign-in by nobody there", st.RecordOrganisationSSOSignIn(f.ctx, org, stranger.ID, at), ErrMemberNotFound)
	})

	run("conflicts", func(t *testing.T, f *orgSSO) {
		a, b, joiner := f.team("a"), f.team("b"), f.team("joiner")
		org := f.org("org", a, b)
		f.configure(SSOConnection{TeamID: a, HDDomain: f.domain("a")}, true)
		f.configure(SSOConnection{TeamID: b, HDDomain: f.domain("b")}, false)
		f.configure(SSOConnection{TeamID: joiner, HDDomain: f.domain("joiner")}, true)
		f.refused("a second team requires its own", st.SetSSOEnforced(f.ctx, b, true), ErrSSOSetForOrganisation)
		if c, _ := st.SSOConnectionByTeam(f.ctx, b); c.Enforced {
			t.Fatal("the refused requirement was stored")
		}
		f.refused("a team that requires its own joins", f.join(org, joiner), ErrSSOSetForOrganisation)
		if team, _ := st.GetTeam(f.ctx, joiner); team.OrganisationID != nil {
			t.Fatal("the refused team joined")
		}
		if invites, _ := st.TeamInvitations(f.ctx, joiner); len(invites) != 1 {
			t.Fatalf("the refused join spent the invite: %v", invites)
		}

		f.refused("no team requires its own", st.SetSSOEnforced(f.ctx, "nobody", true), ErrSSONotConfigured)
		f.refused("no team joins", st.AcceptOrganisationInvite(f.ctx, org, "nobody"), ErrOrganisationInviteNotFound)
		f.refused("no team leaves", st.LeaveOrganisation(f.ctx, "nobody"), ErrTeamNotFound)

		f.must("keeping it", st.SetSSOEnforced(f.ctx, a, true))
		f.must("saving it again", st.SaveSSOConnection(f.ctx, SSOConnection{TeamID: a, HDDomain: f.domain("a")}))
		if c, _ := st.SSOConnectionByTeam(f.ctx, a); !c.Enforced {
			t.Fatal("saving it again dropped the requirement")
		}
		f.must("turning it off", st.SetSSOEnforced(f.ctx, a, false))
		f.must("the only one can require it", st.SetSSOEnforced(f.ctx, b, true))
		f.refused("then the first can't", st.SetSSOEnforced(f.ctx, a, true), ErrSSOSetForOrganisation)

		f.configure(SSOConnection{OrganisationID: org, HDDomain: f.domain("org")}, true)
		f.must("joining while the organisation requires its own", st.AcceptOrganisationInvite(f.ctx, org, joiner))
		f.inForce("joined", joiner, "", org)

		// Without the organisation's, the two that require their own conflict, and both are left as they are.
		f.requireOrg(org, false)
		for _, id := range []string{b, joiner} {
			if c := f.inForce("conflicting", id, id, ""); !c.Enforced {
				t.Errorf("%s stopped requiring its own", id)
			}
			f.must("keeping a conflicting one", st.SetSSOEnforced(f.ctx, id, true))
		}

		// Two teams at once: one of them requires its own afterwards.
		f.must("off", st.SetSSOEnforced(f.ctx, joiner, false))
		for i := range 20 {
			f.must("off", st.SetSSOEnforced(f.ctx, a, false))
			f.must("off", st.SetSSOEnforced(f.ctx, b, false))
			errs := make(chan error, 2)
			for _, id := range []string{a, b} {
				go func() { errs <- st.SetSSOEnforced(f.ctx, id, true) }()
			}
			first, second := <-errs, <-errs
			if (first == nil) == (second == nil) || !errors.Is(errors.Join(first, second), ErrSSOSetForOrganisation) {
				t.Fatalf("round %d: requiring two at once gave %v and %v, want one refused", i, first, second)
			}
		}
	})

	run("group mappings", func(t *testing.T, f *orgSSO) {
		ann := f.user("ann", "x.example")
		owner := f.user("owner", "x.example")
		a, b := f.team("a", ann), f.team("b", ann)
		for _, id := range []string{a, b} {
			f.must("AddMember", st.AddMember(f.ctx, TeamMember{TeamID: id, UserID: owner.ID, Role: RoleOwner, CreatedAt: time.Now()}))
		}
		org, org2 := f.org("org", a, b), f.org("org2", f.team("other"))
		viewer, admin := Group{SSORole: RoleViewer}, Group{SSORole: RoleAdmin}
		own := f.mapping(a, "", "Own", "eng", viewer)
		orgs := f.mapping(a, org, "Org", "eng", admin)
		f.mapping(a, org2, "Other", "eng", admin)
		f.must("a manual group", st.CreateGroup(f.ctx, Group{ID: f.id("manual"), TeamID: a, Name: "By hand", Source: GroupSourceManual, CreatedAt: time.Now()}))
		f.refused("mapping one twice for the team", st.CreateGroup(f.ctx, Group{ID: f.id("dup"), TeamID: a, Name: "Again",
			Source: GroupSourceIDP, IDPGroupID: "eng", CreatedAt: time.Now()}), ErrGroupExists)
		f.refused("mapping one twice for the organisation", st.CreateGroup(f.ctx, Group{ID: f.id("dup"), TeamID: a, Name: "Again",
			Source: GroupSourceIDP, IDPGroupID: "eng", OrganisationID: org, CreatedAt: time.Now()}), ErrGroupExists)
		if g, err := st.GetGroup(f.ctx, orgs); err != nil || g.OrganisationID != org {
			t.Fatalf("the mapping reads back as %+v, %v", g, err)
		}

		counted := func(when string, c SSOConnection, want ...string) {
			t.Helper()
			gs, err := MappedGroups(f.ctx, st, c, a)
			f.must(when, err)
			got := []string{}
			for _, g := range gs {
				got = append(got, g.ID)
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("%s: %v count, want %v", when, got, want)
			}
		}
		orgConn := SSOConnection{OrganisationID: org, Provider: ProviderOIDC, HDDomain: f.domain("org")}
		counted("under the team's own", SSOConnection{TeamID: a, Provider: ProviderOIDC, HDDomain: f.domain("org")}, own)
		counted("under the organisation's, the team has none", orgConn, own, orgs)
		for _, tc := range []struct {
			when string
			own  SSOConnection
			want []string
		}{
			{"the team's is the same", SSOConnection{TeamID: a, Provider: ProviderOIDC, HDDomain: f.domain("org")}, []string{own, orgs}},
			{"the team's has another provider", SSOConnection{TeamID: a, Provider: ProviderSAML, HDDomain: f.domain("org")}, []string{orgs}},
			{"the team's has another domain", SSOConnection{TeamID: a, Provider: ProviderOIDC, HDDomain: f.domain("else")}, []string{orgs}},
		} {
			f.must("save", st.SaveSSOConnection(f.ctx, tc.own))
			counted(tc.when, orgConn, tc.want...)
		}

		sync := func(teamID string, groups ...string) SyncResult {
			t.Helper()
			dir := fakeDirectory{groups: map[string][]string{ann.Email: groups}}
			res, err := SyncMembership(f.ctx, st, dir, orgConn, teamID, ann.ID, orgConn.HDDomain, ann.Email, noRevoke)
			f.must("SyncMembership", err)
			return res
		}
		// b maps nothing for this connection, only for a provider of its own.
		f.must("save b's own", st.SaveSSOConnection(f.ctx, SSOConnection{TeamID: b, Provider: ProviderSAML, HDDomain: f.domain("b")}))
		f.mapping(b, "", "Elsewhere", "saml-eng", viewer, ann)
		if res := sync(b); !res.Unmapped || res.Removed {
			t.Errorf("a team with nothing mapped for this connection was synced: %+v", res)
		}
		if held, _ := st.GroupIDsForUser(f.ctx, b, ann.ID); len(held) != 1 {
			t.Errorf("the sync took somebody out of a group mapped for another provider: %v", held)
		}

		// One provider group mapped for the team and for the organisation fills both, and the higher role wins.
		f.must("save the same", st.SaveSSOConnection(f.ctx, SSOConnection{TeamID: a, Provider: ProviderOIDC, HDDomain: f.domain("org")}))
		res := sync(a, "ENG")
		want := []string{own, orgs}
		slices.Sort(want)
		slices.Sort(res.Joined)
		if !slices.Equal(res.Joined, want) || res.Role != RoleAdmin {
			t.Errorf("synced into %v as %v, want %v as admin", res.Joined, res.Role, want)
		}
		if res := sync(a); !res.Removed {
			t.Errorf("somebody in no mapped group stayed on the team: %+v", res)
		}
	})

	run("whom it binds", func(t *testing.T, f *orgSSO) {
		inside, outside := f.user("inside", upper(f.domain("org"))), f.user("outside", "x.example")
		mapped, mappedOut := f.user("mapped", "x.example"), f.user("mapped-out", "x.example")
		manual := f.user("manual", "x.example")
		a, b, c := f.team("a", inside, outside, mapped, manual), f.team("b", mapped), f.team("c", mappedOut)
		org := f.org("org", a, b)
		f.org("org2", c)
		role := Group{SSORole: RoleViewer}
		f.mapping(b, org, "Org", "eng", role, mapped)
		f.mapping(c, org, "Org", "eng", role, mappedOut)
		f.must("a manual group", st.CreateGroup(f.ctx, Group{ID: f.id("manual-g"), TeamID: a, Name: "By hand", Source: GroupSourceManual, CreatedAt: time.Now()}))
		f.must("AddGroupMember", st.AddGroupMember(f.ctx, GroupMember{GroupID: f.id("manual-g"), UserID: manual.ID, CreatedAt: time.Now()}))
		binds := func(when string, c SSOConnection, u User, want bool) {
			t.Helper()
			got, err := SSOBinds(f.ctx, st, c, u)
			f.must(when, err)
			if got != want {
				t.Errorf("%s: %s bound = %v, want %v", when, u.Email, got, want)
			}
		}
		domain := NormalizeDomain(f.domain("org"))
		for _, c := range []SSOConnection{{OrganisationID: org, HDDomain: domain}, {TeamID: a, HDDomain: domain}} {
			for _, provider := range []string{ProviderGoogle, ProviderOIDC, ProviderSAML} {
				c.Provider = provider
				binds("by domain", c, inside, true)
				binds("by domain", c, outside, false)
				binds("a mapped group is not a domain", c, mapped, false)
			}
			binds("no address", c, User{ID: outside.ID}, false)
			binds("no domain", SSOConnection{TeamID: c.TeamID, OrganisationID: c.OrganisationID, Provider: ProviderGoogle}, User{ID: outside.ID, Email: "x@"}, false)
		}
		gh := SSOConnection{OrganisationID: org, Provider: ProviderGitHub, HDDomain: domain}
		binds("an organisation's GitHub, through any of its teams", gh, mapped, true)
		binds("a mapping on a team outside", gh, mappedOut, false)
		binds("a manual group", gh, manual, false)
		binds("a GitHub organisation is no address domain", gh, inside, false)
		binds("a team's own GitHub ignores the organisation's mappings", SSOConnection{TeamID: b, Provider: ProviderGitHub, HDDomain: domain}, mapped, false)
		f.mapping(b, "", "Own", "eng", role, mapped)
		binds("a team's own GitHub", SSOConnection{TeamID: b, Provider: ProviderGitHub, HDDomain: domain}, mapped, true)
		binds("another team's GitHub", SSOConnection{TeamID: a, Provider: ProviderGitHub, HDDomain: domain}, mapped, false)
	})
}
