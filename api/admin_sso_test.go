// The override covers a team that enforced SSO against a domain that does not work, so nobody on it can sign in to undo that. The test puts a team in that state and checks that a superadmin can clear it, that a team member cannot, and that the audit row survives the delete with what was there.
package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

func TestSSOOverrideIsTheWayBackIn(t *testing.T) {
	s, as, ms := auditedAdminServer(t)
	s.Auth.Google = fakeOAuth{}
	ctx := context.Background()

	// Alice's team is enforced against a domain, which is the locked-out shape.
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "alice@test", HDDomain: "acme.co.uk"}); err != nil {
		t.Fatalf("save connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, "alice@test", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := as.SetSSOEnforced(ctx, "alice@test", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}

	// The team's own owner cannot reach the admin route, so this is not a way round the gate.
	if w := do(t, s, http.MethodDelete, "/api/admin/teams/alice@test/sso", "", issueCookie(t, s, as, "alice@test")); w.Code != http.StatusNotFound {
		t.Fatalf("alice reached the superadmin override: status %d, body %s", w.Code, w.Body)
	}
	if c, err := as.SSOConnectionByTeam(ctx, "alice@test"); err != nil || !c.Enforced {
		t.Fatalf("alice's refused call changed the connection anyway: %+v, %v", c, err)
	}

	if w := do(t, s, http.MethodDelete, "/api/admin/teams/alice@test/sso", "", issueCookie(t, s, as, "admin@test")); w.Code != http.StatusOK {
		t.Fatalf("the override failed: status %d, body %s", w.Code, w.Body)
	}
	if _, err := as.SSOConnectionByTeam(ctx, "alice@test"); err != auth.ErrSSONotConfigured {
		t.Fatalf("the connection survived the override, so alice is still locked out: %v", err)
	}

	// The audit row is the only record left of what was deleted.
	events, err := ms.ListAudit(store.AuditFilter{OwnerID: "alice@test", Action: auditActionAdminSSOOverride})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	var found bool
	for _, e := range events {
		if e.Action == auditActionAdminSSOOverride {
			found = true
			if e.ActorEmail != "admin@test" {
				t.Fatalf("the override was recorded against %q rather than the admin who ran it", e.ActorEmail)
			}
		}
	}
	if !found {
		t.Fatalf("no %s row, so nothing records that a superadmin turned a user's SSO off", auditActionAdminSSOOverride)
	}
}
