// Once a team turns SSO on, SSO is the only way in. The password stays on the
// row and stops working, and GitHub sign-in stops working too. Turning
// enforcement back off has to give both back, so the hash is kept dormant.
package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

func TestEnforcedSSORefusesEveryOtherWayIn(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	s.Auth.Google = fakeOAuth{}
	ctx := context.Background()

	// quotaServer keys alice's membership on her email; enforcement reads it by user id.
	alice, err := as.UserByEmail(ctx, "alice@test")
	if err != nil {
		t.Fatalf("look up alice: %v", err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: alice.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatalf("seed alice's membership: %v", err)
	}

	// Her password works today, which is what makes the refusal below mean something.
	if w := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"alice@test","password":"correct-horse"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("the password login does not work before enforcement, so nothing below means anything: status %d, body %s", w.Code, w.Body)
	}

	// The domain these addresses are in, since a connection binds nobody outside its own.
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "alice@test", HDDomain: "test"}); err != nil {
		t.Fatalf("save connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, "alice@test", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// Configured but not enforced changes nothing.
	if w := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"alice@test","password":"correct-horse"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("a connection that is not enforced already blocked the password: status %d, body %s", w.Code, w.Body)
	}

	if err := as.SetSSOEnforced(ctx, "alice@test", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	w := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"alice@test","password":"correct-horse"}`, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("the password still works under enforcement: status %d, body %s", w.Code, w.Body)
	}

	// A wrong password is still a 401, so the refusal cannot be used to ask which addresses are enforced.
	if w := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"alice@test","password":"wrong"}`, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong password answered %d, which tells an attacker this address is SSO-enforced without holding the password", w.Code)
	}

	// Somebody outside the enforced team is untouched.
	if w := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"admin@test","password":"correct-horse"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("enforcing one team locked a different team out: status %d, body %s", w.Code, w.Body)
	}

	// Unenforcing gives the dormant password back, which is why it is not deleted.
	if err := as.SetSSOEnforced(ctx, "alice@test", false); err != nil {
		t.Fatalf("unenforce: %v", err)
	}
	if w := do(t, s, http.MethodPost, "/api/auth/login", `{"email":"alice@test","password":"correct-horse"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("turning SSO off left alice with no way in at all: status %d, body %s", w.Code, w.Body)
	}
}

// TestEnforcedSSORefusesTheVerificationLink covers the way in that is not a
// password. Somebody who signed up before their team turned SSO on still holds
// an unspent verification link, and spending it must not hand back a session
// without an SSO round trip.
//
// The link is single-use, so proving it works before enforcement takes a second
// account, and a third outside the team shows the 403 comes from enforcement.
func TestEnforcedSSORefusesTheVerificationLink(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	mm := &capturingMailer{}
	s.Auth.EmailVerification = true
	s.Auth.Tokens = as
	s.Auth.Mailer = mm
	s.Auth.BaseURL = "https://app.test"
	ctx := context.Background()

	// signupInto signs an address up, puts it in teamID unless that is blank, and hands back its link token.
	signupInto := func(email, teamID string) string {
		t.Helper()
		w := do(t, s, http.MethodPost, "/api/auth/signup", `{"email":"`+email+`","password":"correct-horse"}`, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("sign %s up: status %d, body %s", email, w.Code, w.Body)
		}
		u, err := as.UserByEmail(ctx, email)
		if err != nil {
			t.Fatalf("look up %s: %v", email, err)
		}
		if teamID != "" {
			// quotaServer keys alice's membership on her email; enforcement reads it by user id.
			if err := as.AddMember(ctx, auth.TeamMember{TeamID: teamID, UserID: u.ID, Role: auth.RoleViewer}); err != nil {
				t.Fatalf("seed %s's membership: %v", email, err)
			}
		}
		return tokenIn(t, mm.verifyLink)
	}

	early := signupInto("carol@test", "alice@test")
	late := signupInto("dave@test", "alice@test")
	outside := signupInto("erin@test", "")

	// The link signs its holder in today, which is what makes the refusal below mean something.
	w := do(t, s, http.MethodPost, "/api/auth/verify", `{"token":"`+early+`"}`, nil)
	if w.Code != http.StatusOK || sessionCookieFrom(w) == nil {
		t.Fatalf("the verification link does not sign anybody in before enforcement, so nothing below means anything: status %d, body %s", w.Code, w.Body)
	}

	// The domain these addresses are in, since a connection binds nobody outside its own.
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "alice@test", HDDomain: "test"}); err != nil {
		t.Fatalf("save connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, "alice@test", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := as.SetSSOEnforced(ctx, "alice@test", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}

	w = do(t, s, http.MethodPost, "/api/auth/verify", `{"token":"`+late+`"}`, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("an unspent verification link is still a way into an enforced team: status %d, body %s", w.Code, w.Body)
	}
	if c := sessionCookieFrom(w); c != nil {
		t.Fatalf("the refusal set a session cookie anyway: %q", c.Value)
	}

	// A link nobody holds is still a 400, so the refusal cannot be used to ask which addresses are enforced.
	if w := do(t, s, http.MethodPost, "/api/auth/verify", `{"token":"nobody-holds-this"}`, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("an unusable link answered %d, which tells an attacker this address is SSO-enforced without holding the link", w.Code)
	}

	// Somebody outside the enforced team is untouched.
	w = do(t, s, http.MethodPost, "/api/auth/verify", `{"token":"`+outside+`"}`, nil)
	if w.Code != http.StatusOK || sessionCookieFrom(w) == nil {
		t.Fatalf("enforcing one team broke the verification link for everybody else: status %d, body %s", w.Code, w.Body)
	}
}
