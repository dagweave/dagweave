package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// An admin turns enforcement on to get people off passwords today. A session lasts
// thirty days, so one minted before the switch has to go with it.
func TestEnforcingSSOSignsTheTeamsMembersOut(t *testing.T) {
	s, as := teamServer()
	ctx := context.Background()
	owner := mkTeamUser(t, as, "owner@test")
	member := mkTeamUser(t, as, "member@acme.co.uk")
	outsider := mkTeamUser(t, as, "outsider@test")
	// On the team but outside its domain: a manager adds anybody by address, and nobody added is asked.
	stranger := mkTeamUser(t, as, "stranger@elsewhere.test")
	tid := createTeamAs(t, s, owner, "Acme")
	for _, u := range []auth.User{member, stranger} {
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: tid, UserID: u.ID, Role: auth.RoleEditor, CreatedAt: time.Now()}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
	}

	session := func(u auth.User) string {
		t.Helper()
		token, err := s.Auth.Sessions.Issue(ctx, u.ID)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		return auth.HashToken(token)
	}
	live := func(hash string) bool {
		_, err := as.SessionByTokenHash(ctx, hash)
		return err == nil
	}
	put := func(h http.HandlerFunc, body string) {
		t.Helper()
		r := reqAsUser(http.MethodPut, body, owner)
		r.SetPathValue("id", tid)
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("PUT %s: status %d, body %s", body, w.Code, w.Body)
		}
	}

	put(s.putSSOConnection, `{"domain":"acme.co.uk"}`)
	if err := as.VerifySSOConnection(ctx, tid, time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	ownerSession, memberSession, outsiderSession, strangerSession := session(owner), session(member), session(outsider), session(stranger)

	put(s.putSSOEnforced, `{"enforced":false}`)
	if !live(memberSession) {
		t.Fatal("turning enforcement off signed a member out")
	}

	put(s.putSSOEnforced, `{"enforced":true}`)
	if live(memberSession) {
		t.Error("a member's session from before enforcement still works")
	}
	if !live(ownerSession) {
		t.Error("the admin who turned enforcement on was signed out of the page they did it from")
	}
	if !live(outsiderSession) {
		t.Error("enforcing one team signed out somebody who is not in it")
	}
	if !live(strangerSession) {
		t.Error("enforcing a domain signed out a member whose address is outside it")
	}
}

type failingGroupStore struct{ *auth.MemoryStore }

func (failingGroupStore) GroupIDsForUser(context.Context, string, string) ([]string, error) {
	return nil, errors.New("group read failed")
}

// A GitHub organisation has no email domain, so enforcing it signs out the people its mapped teams bind.
func TestEnforcingGitHubOrgSignsMappedTeamMembersOut(t *testing.T) {
	for _, route := range []string{"web", "v1"} {
		t.Run(route, func(t *testing.T) {
			f := newV1Fixture(t)
			// The v1 SSO routes are mounted only with a Google or OpenID Connect client.
			f.srv.Auth.OIDC = fakeOIDC{}
			ctx := context.Background()
			ownerID, ownerSession := f.user(t, "owner@test")
			mappedID, mappedSession := f.user(t, "mapped@test")
			unmappedID, unmappedSession := f.user(t, "unmapped@test")
			created := f.sessionWrite(http.MethodPost, "/api/teams", ownerSession, `{"name":"Acme"}`)
			var made struct{ ID string }
			if err := json.Unmarshal(created.Body.Bytes(), &made); err != nil || made.ID == "" {
				t.Fatalf("create team = %d %s", created.Code, created.Body)
			}
			tid := made.ID
			for _, id := range []string{mappedID, unmappedID} {
				if err := f.auth.AddMember(ctx, auth.TeamMember{TeamID: tid, UserID: id, Role: auth.RoleEditor, CreatedAt: time.Now()}); err != nil {
					t.Fatalf("AddMember: %v", err)
				}
			}
			if err := f.auth.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: tid, Provider: auth.ProviderGitHub, HDDomain: "acme"}); err != nil {
				t.Fatalf("save connection: %v", err)
			}
			if err := f.auth.VerifySSOConnection(ctx, tid, time.Now()); err != nil {
				t.Fatalf("verify: %v", err)
			}
			if err := f.auth.CreateGroup(ctx, auth.Group{ID: "g1", TeamID: tid, Name: "Engineers", Source: auth.GroupSourceIDP, IDPGroupID: "engineers", SSORole: auth.RoleEditor}); err != nil {
				t.Fatalf("CreateGroup: %v", err)
			}
			// The caller is mapped too, so only the caller exception keeps them in.
			for _, id := range []string{ownerID, mappedID} {
				if err := f.auth.AddGroupMember(ctx, auth.GroupMember{GroupID: "g1", UserID: id}); err != nil {
					t.Fatalf("AddGroupMember: %v", err)
				}
			}
			live := func(token string) bool {
				_, err := f.auth.SessionByTokenHash(ctx, auth.HashToken(token))
				return err == nil
			}
			var enforce func(key string) *httptest.ResponseRecorder
			if route == "web" {
				enforce = func(string) *httptest.ResponseRecorder {
					return f.sessionWrite(http.MethodPut, "/api/teams/"+tid+"/sso/enforced", ownerSession, `{"enforced":true}`)
				}
			} else {
				tok := f.mint(t, ownerSession, scopeTeamRead, scopeTeamWrite)
				enforce = func(key string) *httptest.ResponseRecorder {
					return f.send(http.MethodPut, "/api/v1/teams/"+tid+"/sso/enforced", tok.Token, key, `{"enforced":true}`)
				}
			}

			// A group read that fails must not read as "not bound".
			f.srv.Auth.Store = failingGroupStore{f.auth}
			if w := enforce("e-1"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), errSSOSignOutFailed.Error()) {
				t.Fatalf("enforce with a failing group read = %d %s, want 503", w.Code, w.Body)
			}
			f.srv.Auth.Store = f.auth

			if w := enforce("e-2"); w.Code != http.StatusOK {
				t.Fatalf("enforce = %d %s", w.Code, w.Body)
			}
			if live(mappedSession) {
				t.Error("a mapped member's session from before enforcement still works")
			}
			if !live(ownerSession) {
				t.Error("the caller was signed out")
			}
			if !live(unmappedSession) {
				t.Error("a member the organisation does not bind was signed out")
			}
		})
	}
}

// OpenID Connect and SAML share the refusal, so it must not name either.
func TestSSOAdminEmailRefusalFitsOIDCAndSAML(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	s.Auth.OIDC = fakeOIDC{}
	newSAMLTest(t, s)
	alice, err := as.UserByEmail(context.Background(), "alice@test")
	if err != nil {
		t.Fatal(err)
	}
	if err := as.AddMember(context.Background(), auth.TeamMember{TeamID: "alice@test", UserID: alice.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatal(err)
	}
	owner := issueCookie(t, s, as, "alice@test")
	for _, provider := range []string{auth.ProviderSAML, auth.ProviderOIDC} {
		w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"`+provider+`","domain":"acme.co.uk","adminSubject":"it@acme.co.uk"}`, owner)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no admin email") || strings.Contains(w.Body.String(), "OpenID Connect") || strings.Contains(w.Body.String(), "SAML") {
			t.Errorf("%s: status %d, body %s", provider, w.Code, w.Body)
		}
	}
}
