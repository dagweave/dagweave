package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
)

// The v1 audit routes carry the same role gate as the session ones: a token's scope
// says what it may ask for, and its owner's role still has to be owner or admin.
func TestV1AuditNeedsAnAdminOwner(t *testing.T) {
	for _, role := range allRoles {
		f := newV1Fixture(t)
		f.srv.TeamsEnabled = true
		u := mkTeamUser(t, f.auth, "x@test")
		if err := f.auth.CreateTeam(context.Background(), auth.Team{ID: "acme", Name: "Acme"}); err != nil {
			t.Fatalf("team: %v", err)
		}
		addMemberDirect(t, f.auth, "acme", u, role)

		plain := "dwk_test_" + string(role)
		scoped := func(scopes ...string) {
			t.Helper()
			_, err := f.auth.CreateAPIToken(context.Background(), auth.APIToken{
				UserID: u.ID, Kind: auth.APITokenKindPersonal, TeamID: "acme", Name: string(role),
				TokenHash: auth.HashToken(plain), Scopes: scopes, CreatedAt: time.Now(),
			})
			if err != nil {
				t.Fatalf("token: %v", err)
			}
		}
		scoped(scopeAuditRead)

		want := http.StatusForbidden
		if authz.RoleAllows(role, authz.ActionMemberManage) {
			want = http.StatusOK
		}
		for _, path := range []string{"/api/v1/audit", "/api/v1/audit/actions"} {
			if w := f.get(path, plain); w.Code != want {
				t.Fatalf("role %q GET %s = %d, want %d: %s", role, path, w.Code, want, w.Body)
			}
		}
	}
}

// The scope still counts: an owner's token without audit:read is refused, so the
// role check above is not what lets everything through.
func TestV1AuditStillNeedsTheScope(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	u := mkTeamUser(t, f.auth, "o@test")
	_ = f.auth.CreateTeam(context.Background(), auth.Team{ID: "acme", Name: "Acme"})
	addMemberDirect(t, f.auth, "acme", u, authz.RoleOwner)
	_, err := f.auth.CreateAPIToken(context.Background(), auth.APIToken{
		UserID: u.ID, Kind: auth.APITokenKindPersonal, TeamID: "acme", Name: "n",
		TokenHash: auth.HashToken("dwk_test_noscope"), Scopes: []string{scopeWorkflowsRead}, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := f.get("/api/v1/audit", "dwk_test_noscope"); w.Code != http.StatusForbidden {
		t.Fatalf("owner token without audit:read = %d, want 403", w.Code)
	}
}
