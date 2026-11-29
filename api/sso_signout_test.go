package api

import (
	"context"
	"net/http"
	"net/http/httptest"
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
