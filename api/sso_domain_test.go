package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// A manager adds members by address and nobody added is asked. Enforcement binds only the members
// it should: otherwise whoever held a verified domain could add an account from anywhere, turn
// enforcement on, and lock that account out when Google could not let it in either.
func TestEnforcementBindsOnlyTheDomainItProved(t *testing.T) {
	s, as := teamServer()
	ctx := context.Background()
	owner := mkTeamUser(t, as, "owner@acme.co.uk")
	insider := mkTeamUser(t, as, "dev@acme.co.uk")
	victim := mkTeamUser(t, as, "victim@elsewhere.test")
	tid := createTeamAs(t, s, owner, "Acme")

	for _, u := range []auth.User{insider, victim} {
		r := reqAsUser(http.MethodPost, `{"email":"`+u.Email+`","role":"viewer"}`, owner)
		r.SetPathValue("id", tid)
		w := httptest.NewRecorder()
		s.addMember(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("add %s: status %d, body %s", u.Email, w.Code, w.Body)
		}
	}
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: tid, HDDomain: "acme.co.uk"}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, tid, time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := as.SetSSOEnforced(ctx, tid, true); err != nil {
		t.Fatalf("enforce: %v", err)
	}

	login := func(email string) int {
		w := httptest.NewRecorder()
		s.login(w, credsReq("/api/auth/login", email, "correct-horse"))
		return w.Code
	}
	if code := login(victim.Email); code != http.StatusOK {
		t.Errorf("an account added to an enforced team from outside its domain lost its password: status %d", code)
	}
	if code := login(insider.Email); code != http.StatusForbidden {
		t.Errorf("a member inside the enforced domain still signed in with a password: status %d", code)
	}
}
