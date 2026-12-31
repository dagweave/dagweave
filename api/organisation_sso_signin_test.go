// An organisation that requires single sign-on has one connection for all its
// teams: one sign-in through it opens each of them and keeps the person's
// machines there connected, and a team's own connection waits unused.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// signinSSOFixture is newLimitFixture with alice and bob also on team beta, and acme and beta in organisation org.
type signinSSOFixture struct {
	limitFixture
	betas machine
}

// newSigninSSOFixture gives acme a required connection of its own to acmeProvider, and org one it requires.
func newSigninSSOFixture(t *testing.T, acmeProvider, provider, domain string) signinSSOFixture {
	t.Helper()
	ctx := context.Background()
	f := signinSSOFixture{limitFixture: newLimitFixture(t, acmeProvider, "test")}
	f.team(t, "beta", f.bob)
	f.ok(t, f.as.CreateOrganisation(ctx, auth.Organisation{ID: "org", Name: "Org"}, "acme", f.alice.ID))
	f.join(t, "beta")
	f.requires(t, provider, domain)
	f.betas = f.machine(t, "beta", f.bob.ID)
	return f
}

func (f signinSSOFixture) ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// team makes a team owned by alice with the others as editors.
func (f signinSSOFixture) team(t *testing.T, id string, editors ...auth.User) {
	t.Helper()
	ctx := context.Background()
	f.ok(t, f.as.CreateTeam(ctx, auth.Team{ID: id, Name: id, CreatedAt: time.Now()}))
	f.ok(t, f.as.AddMember(ctx, auth.TeamMember{TeamID: id, UserID: f.alice.ID, Role: auth.RoleOwner}))
	for _, u := range editors {
		f.ok(t, f.as.AddMember(ctx, auth.TeamMember{TeamID: id, UserID: u.ID, Role: auth.RoleEditor}))
	}
}

func (f signinSSOFixture) join(t *testing.T, team string) {
	t.Helper()
	f.ok(t, f.as.InviteTeam(context.Background(), "org", team))
	f.ok(t, f.as.AcceptOrganisationInvite(context.Background(), "org", team))
}

// requires makes provider the organisation's one way in.
func (f signinSSOFixture) requires(t *testing.T, provider, domain string) {
	t.Helper()
	ctx := context.Background()
	f.ok(t, f.as.SaveOrganisationSSO(ctx, auth.SSOConnection{OrganisationID: "org", Provider: provider, HDDomain: domain, AdminSubject: "admin@" + domain}))
	f.ok(t, f.as.VerifyOrganisationSSO(ctx, "org", time.Now()))
	f.orgEnforce(t, true)
}

func (f signinSSOFixture) orgEnforce(t *testing.T, on bool) {
	t.Helper()
	f.ok(t, f.as.SetOrganisationSSOEnforced(context.Background(), "org", on))
}

// teamRequires gives a team a required connection of its own.
func (f signinSSOFixture) teamRequires(t *testing.T, team, provider, domain string) {
	t.Helper()
	ctx := context.Background()
	f.ok(t, f.as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: team, Provider: provider, HDDomain: domain}))
	f.ok(t, f.as.VerifySSOConnection(ctx, team, time.Now()))
	f.ok(t, f.as.SetSSOEnforced(ctx, team, true))
}

// signIn runs provider's callback for the person holding groups there. GitHub's is through the organisation acme-gh.
func (f signinSSOFixture) signIn(t *testing.T, provider, email string, groups ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := oauthCallbackReq(f.s, provider)
	switch provider {
	case auth.ProviderOIDC:
		f.s.Auth.OIDC = fakeOIDC{claims: oidcClaims{Sub: "o-" + email, Email: email, Groups: groups}}
	case auth.ProviderGitHub:
		f.s.Auth.GitHub = fakeGitHubOrg{claims: githubOrgClaims{Sub: "h-" + email, Email: email, Member: true, Teams: groups}}
		r.AddCookie(&http.Cookie{Name: f.s.oauthOrgCookieName(), Value: "acme-gh"})
	case auth.ProviderGoogle:
		f.s.Auth.Google = fakeGoogle{fakeOAuth: fakeOAuth{id: "g-" + email, email: email}, hd: "test"}
	}
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	return w
}

func (f signinSSOFixture) signsIn(t *testing.T, provider, email string, groups ...string) {
	t.Helper()
	if w := f.signIn(t, provider, email, groups...); w.Code != http.StatusFound || sessionCookieFrom(w) == nil {
		t.Fatalf("%s sign-in of %s: %d %s", provider, email, w.Code, w.Body)
	}
}

func (f signinSSOFixture) refused(t *testing.T, provider, email string, groups ...string) {
	t.Helper()
	if w := f.signIn(t, provider, email, groups...); w.Code != http.StatusForbidden || sessionCookieFrom(w) != nil {
		t.Fatalf("%s sign-in of %s: %d %s, want 403 and no session", provider, email, w.Code, w.Body)
	}
}

// machines checks whether bob's machine is accepted on each team.
func (f signinSSOFixture) machines(t *testing.T, acme, beta bool) {
	t.Helper()
	for _, m := range []struct {
		team string
		machine
		want bool
	}{{"acme", f.bobs, acme}, {"beta", f.betas, beta}} {
		if err := f.heartbeat(t, m.machine); (err == nil) != m.want {
			t.Fatalf("machine on %s: %v, want accepted %v", m.team, err, m.want)
		}
	}
}

// ageBoth puts bob's last sign-in on both teams past the default limit.
func (f signinSSOFixture) ageBoth(t *testing.T) {
	t.Helper()
	for _, team := range []string{"acme", "beta"} {
		f.signedIn(t, team, f.bob.ID, time.Now().Add(-8*oneDay))
	}
}

func (f signinSSOFixture) role(t *testing.T, team, userID string) authz.Role {
	t.Helper()
	m, err := f.as.GetMembership(context.Background(), team, userID)
	if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
		t.Fatal(err)
	}
	return m.Role
}

func (f signinSSOFixture) person(t *testing.T, email string, teams ...string) auth.User {
	t.Helper()
	u := mkTeamUser(t, f.as, email)
	for _, team := range teams {
		f.ok(t, f.as.AddMember(context.Background(), auth.TeamMember{TeamID: team, UserID: u.ID, Role: auth.RoleEditor}))
	}
	return u
}

func (f signinSSOFixture) password(t *testing.T, email string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, f.s, http.MethodPost, "/api/auth/login", `{"email":"`+email+`","password":"correct-horse"}`, nil)
}

// Two teams that require different providers lock out whoever is on both, until their organisation requires one for all.
func TestOrganisationSSOEndsTheLockout(t *testing.T) {
	for _, required := range []struct{ provider, domain string }{
		{auth.ProviderOIDC, "test"},
		{auth.ProviderGitHub, "acme-gh"},
	} {
		t.Run(required.provider, func(t *testing.T) {
			f := newSigninSSOFixture(t, auth.ProviderOIDC, auth.ProviderOIDC, "test")
			// A server upgraded with two such teams has both requirements, which nobody could add now.
			f.ok(t, f.as.LeaveOrganisation(context.Background(), "beta"))
			f.teamRequires(t, "beta", auth.ProviderGitHub, "acme-gh")
			createMappedGroupAs(t, f.s, f.alice.ID, "beta", "Platform", "platform", auth.RoleEditor.String())
			groups, err := f.as.ListGroups(context.Background(), "beta")
			f.ok(t, err)
			f.ok(t, f.as.AddGroupMember(context.Background(), auth.GroupMember{GroupID: groups[0].ID, UserID: f.bob.ID}))
			f.join(t, "beta")
			f.orgEnforce(t, false)

			// Neither provider reaches both teams while each keeps its own.
			f.ageBoth(t)
			reached := 0
			for _, provider := range []string{auth.ProviderOIDC, auth.ProviderGitHub} {
				if f.signIn(t, provider, f.bob.Email, "platform").Code == http.StatusFound {
					reached++
				}
			}
			if reached > 1 {
				t.Fatal("the two teams' connections are not in conflict, so nothing below means anything")
			}

			f.requires(t, required.provider, required.domain)
			f.ageBoth(t)
			f.machines(t, false, false)
			f.signsIn(t, required.provider, f.bob.Email, "platform")
			f.machines(t, true, true)
		})
	}
}

func TestOrganisationSSORestartsEveryTeamsClock(t *testing.T) {
	for _, provider := range []string{auth.ProviderOIDC, auth.ProviderGoogle, auth.ProviderGitHub, "refresh"} {
		t.Run(provider, func(t *testing.T) {
			connection, domain, signIn := provider, "test", func(f signinSSOFixture) { f.signsIn(t, provider, f.bob.Email, "platform") }
			switch provider {
			case auth.ProviderGitHub:
				domain = "acme-gh"
			case "refresh":
				connection = auth.ProviderOIDC
				signIn = func(f signinSSOFixture) {
					f.s.Auth.OIDC = fakeRefresher{fakeOIDC: fakeOIDC{claims: oidcClaims{Sub: "o-bob", Email: f.bob.Email, Groups: []string{"platform"}}}}
					f.recheck(t, auth.ProviderOIDC)
				}
			}
			f := newSigninSSOFixture(t, auth.ProviderSAML, connection, domain)
			// GitHub binds whoever its teams put in a team, so one of beta's has to hold bob.
			createMappedGroupAs(t, f.s, f.alice.ID, "beta", "Platform", "platform", auth.RoleEditor.String())
			f.team(t, "outside", f.bob)
			long := time.Now().Add(-30 * oneDay).Truncate(time.Second)
			f.signedIn(t, "outside", f.bob.ID, long)

			signIn(f)
			f.ageBoth(t)
			f.machines(t, false, false)
			signIn(f)
			f.machines(t, true, true)
			if m, err := f.as.GetMembership(context.Background(), "outside", f.bob.ID); err != nil || !m.SSOSignedInAt.Equal(long) {
				t.Fatalf("a team outside the organisation: signed in at %v (%v), want it left at %v", m.SSOSignedInAt, err, long)
			}

			// The limit is the organisation's, on both teams.
			f.ok(t, f.as.SetOrganisationSSOSignInLimit(context.Background(), "org", 3))
			f.setClock(time.Now().Add(2 * oneDay))
			f.machines(t, true, true)
			f.setClock(time.Now().Add(4 * oneDay))
			f.machines(t, false, false)
		})
	}

	// A team that left still holds the domain, so one sign-in satisfies its connection and the organisation's.
	t.Run("a team that left", func(t *testing.T) {
		f := newSigninSSOFixture(t, auth.ProviderOIDC, auth.ProviderOIDC, "test")
		f.ok(t, f.as.LeaveOrganisation(context.Background(), "acme"))
		f.ageBoth(t)
		f.machines(t, false, false)
		f.signsIn(t, auth.ProviderOIDC, f.bob.Email)
		f.machines(t, true, true)
	})
	t.Run("a team that left with the same GitHub organisation", func(t *testing.T) {
		f := newSigninSSOFixture(t, auth.ProviderSAML, auth.ProviderOIDC, "test")
		f.ok(t, f.as.LeaveOrganisation(context.Background(), "beta"))
		f.teamRequires(t, "beta", auth.ProviderGitHub, "acme-gh")
		f.join(t, "beta")
		f.requires(t, auth.ProviderGitHub, "acme-gh")
		f.ok(t, f.as.LeaveOrganisation(context.Background(), "beta"))
		for _, team := range []string{"acme", "beta"} {
			createMappedGroupAs(t, f.s, f.alice.ID, team, "Platform", "platform", auth.RoleEditor.String())
		}
		f.signsIn(t, auth.ProviderGitHub, f.bob.Email, "platform")
		f.ageBoth(t)
		f.machines(t, false, false)
		f.signsIn(t, auth.ProviderGitHub, f.bob.Email, "platform")
		f.machines(t, true, true)
	})
	t.Run("a team that left for another provider", func(t *testing.T) {
		f := newSigninSSOFixture(t, auth.ProviderGoogle, auth.ProviderOIDC, "test")
		f.ok(t, f.as.LeaveOrganisation(context.Background(), "acme"))
		f.ageBoth(t)
		f.s.recordSSOLogin(context.Background(), auth.ProviderOIDC, f.bob, "", nil)
		f.machines(t, false, true)
	})
	// Membership is synced first, so a team the sign-in itself adds starts with a fresh clock.
	t.Run("a team joined by this sign-in", func(t *testing.T) {
		f := newSigninSSOFixture(t, auth.ProviderSAML, auth.ProviderOIDC, "test")
		createMappedGroupAs(t, f.s, f.alice.ID, "beta", "Platform", "platform", auth.RoleEditor.String())
		f.ok(t, f.as.RemoveMember(context.Background(), "beta", f.bob.ID))
		at := time.Now().Add(time.Hour).Truncate(time.Second)
		f.setClock(at)
		joined := func(by string) {
			t.Helper()
			if m, err := f.as.GetMembership(context.Background(), "beta", f.bob.ID); err != nil || !m.SSOSignedInAt.Equal(at) {
				t.Fatalf("%s: signed in to beta at %v (%v), want %v", by, m.SSOSignedInAt, err, at)
			}
		}
		f.signsIn(t, auth.ProviderOIDC, f.bob.Email, "platform")
		joined("sign-in")
		f.ok(t, f.as.RemoveMember(context.Background(), "beta", f.bob.ID))
		f.s.Auth.OIDC = fakeRefresher{fakeOIDC: fakeOIDC{claims: oidcClaims{Sub: "o-bob", Email: f.bob.Email, Groups: []string{"platform"}}}}
		f.recheck(t, auth.ProviderOIDC)
		joined("refresh")
	})
}

func TestOrganisationSSORefusesOtherWaysIn(t *testing.T) {
	ctx := context.Background()
	f := newSigninSSOFixture(t, auth.ProviderGoogle, auth.ProviderOIDC, "test")
	mail := &capturingMailer{}
	f.s.Auth.Tokens, f.s.Auth.Mailer, f.s.Auth.BaseURL = f.as, mail, "https://app.test"
	// Beta has no connection of its own, so only the organisation's can bind these two.
	bound := f.person(t, "carol@test", "beta")
	free := f.person(t, "erin@elsewhere", "beta")

	t.Run("password", func(t *testing.T) {
		if w := f.password(t, bound.Email); w.Code != http.StatusForbidden || sessionCookieFrom(w) != nil {
			t.Fatalf("bound: %d %s", w.Code, w.Body)
		}
		if w := f.password(t, free.Email); w.Code != http.StatusOK {
			t.Fatalf("not bound: %d %s", w.Code, w.Body)
		}
	})
	t.Run("device", func(t *testing.T) {
		approve := func(u auth.User, provider string) int {
			c := f.session(t, u, provider)
			f.ok(t, f.as.SetActiveTeam(ctx, auth.HashToken(c.Value), "beta"))
			return f.decide(t, "approve", f.start(t).UserCode, c).Code
		}
		if code := approve(bound, ""); code != http.StatusForbidden {
			t.Fatalf("a password session: %d", code)
		}
		if code := approve(bound, auth.ProviderOIDC); code != http.StatusNoContent {
			t.Fatalf("the organisation's provider: %d", code)
		}
		if code := approve(free, ""); code != http.StatusNoContent {
			t.Fatalf("not bound: %d", code)
		}
	})
	t.Run("another provider", func(t *testing.T) {
		f.refused(t, auth.ProviderGoogle, bound.Email)
		f.signsIn(t, auth.ProviderGoogle, free.Email)
		f.signsIn(t, auth.ProviderOIDC, bound.Email)
	})
	t.Run("another GitHub organisation", func(t *testing.T) {
		f := newSigninSSOFixture(t, auth.ProviderSAML, auth.ProviderGitHub, "acme-gh")
		createMappedGroupAs(t, f.s, f.alice.ID, "beta", "Platform", "platform", auth.RoleEditor.String())
		f.signsIn(t, auth.ProviderGitHub, "zoe@elsewhere", "platform")
		f.team(t, "outside")
		f.teamRequires(t, "outside", auth.ProviderGitHub, "other-gh")
		r := oauthCallbackReq(f.s, auth.ProviderGitHub)
		r.AddCookie(&http.Cookie{Name: f.s.oauthOrgCookieName(), Value: "other-gh"})
		w := httptest.NewRecorder()
		f.s.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || sessionCookieFrom(w) != nil {
			t.Fatalf("sign-in through other-gh: %d %s, want 403 and no session", w.Code, w.Body)
		}
	})
	t.Run("verification link", func(t *testing.T) {
		f.s.Auth.EmailVerification = true
		defer func() { f.s.Auth.EmailVerification = false }()
		for email, want := range map[string]int{"dave@test": http.StatusForbidden, "dave@elsewhere": http.StatusOK} {
			if w := do(t, f.s, http.MethodPost, "/api/auth/signup", `{"email":"`+email+`","password":"correct-horse"}`, nil); w.Code != http.StatusOK {
				t.Fatalf("sign %s up: %d %s", email, w.Code, w.Body)
			}
			u, err := f.as.UserByEmail(ctx, email)
			f.ok(t, err)
			f.ok(t, f.as.AddMember(ctx, auth.TeamMember{TeamID: "beta", UserID: u.ID, Role: auth.RoleViewer}))
			w := do(t, f.s, http.MethodPost, "/api/auth/verify", `{"token":"`+tokenIn(t, mail.verifyLink)+`"}`, nil)
			if w.Code != want || (sessionCookieFrom(w) != nil) != (want == http.StatusOK) {
				t.Fatalf("%s: %d %s, want %d", email, w.Code, w.Body, want)
			}
		}
	})
	t.Run("invitation password", func(t *testing.T) {
		join := func() int {
			f.s.authThrottle = newAuthLimiter()
			token, err := auth.NewInviteToken()
			f.ok(t, err)
			_, err = f.as.CreateInvite(ctx, auth.TeamInvite{TeamID: "beta", Email: "new@test", Role: auth.RoleEditor,
				TokenHash: auth.HashToken(token + "o"), MailTokenHash: auth.HashToken(token), ExpiresAt: time.Now().Add(time.Hour)})
			f.ok(t, err)
			return do(t, f.s, http.MethodPost, "/api/invites/signup", `{"token":"`+token+`","password":"correct-horse"}`, nil).Code
		}
		if code := join(); code != http.StatusForbidden {
			t.Fatalf("while the organisation requires its own: %d", code)
		}
		f.s.Auth.Store = failingReads{f.as, "connection"}
		code := join()
		f.s.Auth.Store = f.as
		if code != http.StatusServiceUnavailable {
			t.Fatalf("while the connection cannot be read: %d", code)
		}
		if _, err := f.as.UserByEmail(ctx, "new@test"); !errors.Is(err, auth.ErrUserNotFound) {
			t.Fatalf("the refused password left an account: %v", err)
		}
		f.orgEnforce(t, false)
		defer f.orgEnforce(t, true)
		if code := join(); code != http.StatusOK {
			t.Fatalf("while it does not: %d", code)
		}
	})
	t.Run("lookup by address", func(t *testing.T) {
		for email, want := range map[string]discoverResponse{
			bound.Email: {Method: "sso", Provider: auth.ProviderOIDC},
			free.Email:  {Method: "password"},
		} {
			var got discoverResponse
			w := do(t, f.s, http.MethodPost, "/api/auth/discover", `{"email":"`+email+`"}`, nil)
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got != want {
				t.Fatalf("%s: %+v (%v), want %+v", email, got, err, want)
			}
		}
	})
	t.Run("owner's machine", func(t *testing.T) {
		m := f.machine(t, "beta", f.alice.ID)
		f.signedIn(t, "beta", f.alice.ID, time.Now().Add(-30*oneDay))
		if err := f.heartbeat(t, m); err != nil {
			t.Fatalf("an owner's machine: %v", err)
		}
	})
	t.Run("failed read", func(t *testing.T) {
		f.ageBoth(t)
		f.machines(t, false, false)
		f.s.Auth.Store = failingReads{f.as, "connection"}
		defer func() { f.s.Auth.Store = f.as }()
		f.s.authThrottle = newAuthLimiter() // the sign-ins above used up this address's tries
		if w := f.password(t, f.bob.Email); w.Code != http.StatusServiceUnavailable || sessionCookieFrom(w) != nil {
			t.Fatalf("sign-in: %d %s, want 503", w.Code, w.Body)
		}
		f.machines(t, true, true)
		w := httptest.NewRecorder()
		f.s.createGroup(w, groupReq(http.MethodPost, `{"name":"Platform","idpGroupId":"platform","ssoRole":"editor"}`, f.alice.ID, "beta", "", ""))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("mapping a group: %d %s, want 503", w.Code, w.Body)
		}
	})
	// Whom a GitHub organisation binds is read from the groups.
	t.Run("failed group read", func(t *testing.T) {
		f := newSigninSSOFixture(t, auth.ProviderSAML, auth.ProviderGitHub, "acme-gh")
		createMappedGroupAs(t, f.s, f.alice.ID, "beta", "Platform", "platform", auth.RoleEditor.String())
		f.signsIn(t, auth.ProviderGitHub, f.bob.Email, "platform")
		f.s.Auth.SignupClosed, f.s.Auth.Store = true, noGroupsOn{f.as, "beta"}
		if w := f.password(t, f.bob.Email); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("password: %d %s, want 503", w.Code, w.Body)
		}
		if w := f.signIn(t, auth.ProviderGitHub, "new@test", "platform"); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("a newcomer: %d %s, want 503", w.Code, w.Body)
		}
	})
}

func TestOrganisationSSOSetsTeamConnectionAside(t *testing.T) {
	f := newSigninSSOFixture(t, auth.ProviderGoogle, auth.ProviderOIDC, "test")
	// On acme alone, so no other team's connection binds them.
	const email = "carol@test"
	f.person(t, email, "acme")
	signsInWith := func(yes, no string) {
		t.Helper()
		f.signsIn(t, yes, email)
		f.refused(t, no, email)
	}
	signsInWith(auth.ProviderOIDC, auth.ProviderGoogle)

	f.ok(t, f.as.LeaveOrganisation(context.Background(), "acme"))
	signsInWith(auth.ProviderGoogle, auth.ProviderOIDC)

	f.join(t, "acme")
	signsInWith(auth.ProviderOIDC, auth.ProviderGoogle)

	f.orgEnforce(t, false)
	signsInWith(auth.ProviderGoogle, auth.ProviderOIDC)
}

func TestOrganisationSSOAppliesEveryTeamsMapping(t *testing.T) {
	ctx := context.Background()
	// acme mapped a Google group before the organisation required OpenID Connect; beta and gamma map its groups.
	setup := func(t *testing.T, provider, domain string) (f signinSSOFixture, legacy string) {
		t.Helper()
		f = newSigninSSOFixture(t, auth.ProviderSAML, provider, domain)
		f.orgEnforce(t, false)
		legacy = createMappedGroupAs(t, f.s, f.alice.ID, "acme", "Legacy", "legacy", auth.RoleAdmin.String())
		f.ok(t, f.as.AddGroupMember(ctx, auth.GroupMember{GroupID: legacy, UserID: f.bob.ID}))
		f.orgEnforce(t, true)
		f.team(t, "gamma")
		f.join(t, "gamma")
		createMappedGroupAs(t, f.s, f.alice.ID, "beta", "Platform", "platform", auth.RoleEditor.String())
		createMappedGroupAs(t, f.s, f.alice.ID, "gamma", "Platform", "platform", auth.RoleViewer.String())
		return f, legacy
	}
	roles := func(t *testing.T, f signinSSOFixture, userID string, acme, beta, gamma authz.Role) {
		t.Helper()
		for team, want := range map[string]authz.Role{"acme": acme, "beta": beta, "gamma": gamma} {
			if got := f.role(t, team, userID); got != want {
				t.Errorf("role on %s = %q, want %q", team, got, want)
			}
		}
	}
	keepsLegacy := func(t *testing.T, f signinSSOFixture, legacy string) {
		t.Helper()
		if ids, err := f.as.GroupIDsForUser(ctx, "acme", f.bob.ID); err != nil || len(ids) != 1 || ids[0] != legacy {
			t.Errorf("bob's groups on acme = %v (%v), want the old mapping left alone", ids, err)
		}
	}

	for _, c := range []struct{ provider, domain string }{{auth.ProviderOIDC, "test"}, {auth.ProviderGitHub, "acme-gh"}} {
		t.Run(c.provider, func(t *testing.T) {
			f, legacy := setup(t, c.provider, c.domain)
			f.s.Auth.SignupClosed = true

			// Any team's mapped group opens a closed signup, and the old mapping's does not.
			f.refused(t, c.provider, "stranger@test", "legacy")
			f.signsIn(t, c.provider, "new@test", "platform")
			u, err := f.as.UserByEmail(ctx, "new@test")
			f.ok(t, err)
			roles(t, f, u.ID, auth.RoleNone, auth.RoleEditor, auth.RoleViewer)

			f.signsIn(t, c.provider, f.bob.Email, "platform")
			roles(t, f, f.bob.ID, auth.RoleEditor, auth.RoleEditor, auth.RoleViewer)
			f.signsIn(t, c.provider, f.bob.Email, "legacy")
			roles(t, f, f.bob.ID, auth.RoleEditor, auth.RoleNone, auth.RoleNone)
			keepsLegacy(t, f, legacy)
			for _, team := range []string{"beta", "gamma"} {
				events, err := f.ms.ListAudit(store.AuditFilter{OwnerID: team, Action: auditActionTeamMemberRemove})
				if err != nil || len(events) != 1 {
					t.Errorf("%s records %d removals (%v), want 1", team, len(events), err)
				}
			}
		})
	}

	t.Run("google recheck", func(t *testing.T) {
		f, legacy := setup(t, auth.ProviderGoogle, "test")
		dir := &countingDirectory{groups: []string{"platform"}}
		f.s.Directory = dir
		f.recheck(t, "")
		roles(t, f, f.bob.ID, auth.RoleEditor, auth.RoleEditor, auth.RoleViewer)
		if n := dir.calls.Load(); n != 1 {
			t.Errorf("the directory was asked %d times for three teams, want once", n)
		}
		dir.groups = nil
		f.recheck(t, "")
		roles(t, f, f.bob.ID, auth.RoleEditor, auth.RoleNone, auth.RoleNone)
		keepsLegacy(t, f, legacy)
	})
	t.Run("refresh", func(t *testing.T) {
		f, legacy := setup(t, auth.ProviderOIDC, "test")
		f.s.Auth.OIDC = fakeRefresher{fakeOIDC: fakeOIDC{claims: oidcClaims{Sub: "o-bob", Email: f.bob.Email, Groups: []string{"platform"}}}}
		f.recheck(t, auth.ProviderOIDC)
		roles(t, f, f.bob.ID, auth.RoleEditor, auth.RoleEditor, auth.RoleViewer)
		keepsLegacy(t, f, legacy)
	})
	t.Run("one team's store read fails", func(t *testing.T) {
		f, _ := setup(t, auth.ProviderOIDC, "test")
		f.s.Auth.Store = noGroupsOn{f.as, "beta"}
		f.s.syncOIDCGroups(httptest.NewRequest(http.MethodGet, "/", nil), auth.ProviderOIDC, f.bob, []string{"platform"})
		roles(t, f, f.bob.ID, auth.RoleEditor, auth.RoleEditor, auth.RoleViewer)
	})
	// A team that left on another provider has groups this sign-in says nothing about.
	t.Run("a team that left", func(t *testing.T) {
		f, legacy := setup(t, auth.ProviderOIDC, "test")
		f.ok(t, f.as.LeaveOrganisation(ctx, "acme"))
		f.s.syncOIDCGroups(httptest.NewRequest(http.MethodGet, "/", nil), auth.ProviderOIDC, f.bob, []string{"platform"})
		roles(t, f, f.bob.ID, auth.RoleEditor, auth.RoleEditor, auth.RoleViewer)
		keepsLegacy(t, f, legacy)
	})
	// A GitHub connection signs nobody in until it is verified, and moves nobody until it is required.
	t.Run("github not required", func(t *testing.T) {
		f := newSigninSSOFixture(t, auth.ProviderSAML, auth.ProviderOIDC, "test")
		f.ok(t, f.as.LeaveOrganisation(ctx, "beta"))
		createMappedGroupAs(t, f.s, f.alice.ID, "beta", "Platform", "platform", auth.RoleEditor.String())
		erin := f.person(t, "erin@elsewhere", "beta")
		f.s.Auth.SignupClosed = true
		f.ok(t, f.as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "beta", Provider: auth.ProviderGitHub, HDDomain: "acme-gh"}))
		f.refused(t, auth.ProviderGitHub, erin.Email)
		f.ok(t, f.as.VerifySSOConnection(ctx, "beta", time.Now()))
		f.signsIn(t, auth.ProviderGitHub, erin.Email)
		if got := f.role(t, "beta", erin.ID); got != auth.RoleEditor {
			t.Errorf("a connection nobody requires changed a role to %q", got)
		}
		f.refused(t, auth.ProviderGitHub, "new@elsewhere", "platform")
		f.ok(t, f.as.SetSSOEnforced(ctx, "beta", true))
		f.signsIn(t, auth.ProviderGitHub, "new@elsewhere", "platform")
	})
	t.Run("unused", func(t *testing.T) {
		f, legacy := setup(t, auth.ProviderOIDC, "test")
		unused := func(team string) map[string]bool {
			t.Helper()
			w := httptest.NewRecorder()
			f.s.listGroups(w, groupReq(http.MethodGet, "", f.alice.ID, team, "", ""))
			var views []groupView
			if err := json.Unmarshal(w.Body.Bytes(), &views); err != nil {
				t.Fatalf("groups of %s: %d %s", team, w.Code, w.Body)
			}
			out := map[string]bool{}
			for _, g := range views {
				out[g.Name] = g.Unused
			}
			return out
		}
		createGroupAs(t, f.s, f.alice.ID, "acme", "By hand")
		createMappedGroupAs(t, f.s, f.alice.ID, "acme", "Platform", "platform", auth.RoleViewer.String())
		check := func(when string, wantLegacy, wantPlatform bool) {
			t.Helper()
			if got := unused("acme"); len(got) != 3 || got["Legacy"] != wantLegacy || got["Platform"] != wantPlatform || got["By hand"] {
				t.Errorf("%s: unused = %v, want Legacy %v and Platform %v", when, got, wantLegacy, wantPlatform)
			}
		}
		check("while required", true, false)

		w := httptest.NewRecorder()
		f.s.updateGroup(w, groupReq(http.MethodPatch, `{"name":"Old"}`, f.alice.ID, "acme", legacy, ""))
		var renamed groupView
		if err := json.Unmarshal(w.Body.Bytes(), &renamed); err != nil || renamed.Name != "Old" || !renamed.Unused {
			t.Errorf("a renamed mapping: %d %s, want it still unused", w.Code, w.Body)
		}
		f.ok(t, f.as.RenameGroup(ctx, legacy, "Legacy"))

		f.orgEnforce(t, false)
		check("once it is not", false, true)
	})
}

// noGroupsOn fails the read one team's membership sync starts with.
type noGroupsOn struct {
	*auth.MemoryStore
	team string
}

func (s noGroupsOn) ListGroups(ctx context.Context, teamID string) ([]auth.Group, error) {
	if teamID == s.team {
		return nil, errReadDown
	}
	return s.MemoryStore.ListGroups(ctx, teamID)
}
