package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// The chart's team name and token reach the admin's team once. A rename or a
// revoke in the app is not undone by the next boot.
func TestSeedInstallTeam(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	ctx := context.Background()
	adminID, _ := f.user(t, "admin@dagweave.com")
	token := auth.APITokenPrefix + strings.Repeat("a", 43)

	if err := f.srv.SeedInstallTeam(ctx, "admin@dagweave.com", "", "Acme", token); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if team, _ := f.auth.GetTeam(ctx, adminID); team.Name != "Acme" {
		t.Errorf("team name = %q, want Acme", team.Name)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/workflows", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/workflows with the seeded token = %d %s", w.Code, w.Body.String())
	}

	// A second boot, after the team was renamed and the token revoked in the app.
	if err := f.auth.RenameTeam(ctx, adminID, "Acme platform"); err != nil {
		t.Fatal(err)
	}
	list, _ := f.auth.ListTeamTokens(ctx, adminID)
	if len(list) != 1 {
		t.Fatalf("team tokens = %d, want 1", len(list))
	}
	if err := f.auth.RevokeTeamToken(ctx, list[0].ID, adminID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.SeedInstallTeam(ctx, "admin@dagweave.com", "", "Acme", token); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if team, _ := f.auth.GetTeam(ctx, adminID); team.Name != "Acme platform" {
		t.Errorf("team name after a rename in the app = %q, want it kept", team.Name)
	}
	if _, err := f.auth.APITokenByHash(ctx, auth.HashToken(token)); err == nil {
		t.Error("a revoked install token came back on the next boot")
	}

	if err := f.srv.SeedInstallTeam(ctx, "admin@dagweave.com", "", "", "short"); err == nil {
		t.Error("a token that is not dwk_ and 32 characters was accepted")
	}
}

// ADMIN_EMAIL changed after the first boot: the new admin joins the team that owns
// the install's connector and starts there, and no second install token is made.
func TestSeedInstallTeamForANewAdmin(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	ctx := context.Background()
	firstID, _ := f.user(t, "admin@dagweave.com")
	token := auth.APITokenPrefix + strings.Repeat("b", 43)
	if err := f.srv.SeedInstallTeam(ctx, "admin@dagweave.com", firstID, "Acme", token); err != nil {
		t.Fatalf("first boot: %v", err)
	}
	nextID, _ := f.user(t, "tech@dagweave.com")
	for range 2 {
		if err := f.srv.SeedInstallTeam(ctx, "tech@dagweave.com", firstID, "Acme", token); err != nil {
			t.Fatalf("boot with the new admin: %v", err)
		}
	}
	if m, err := f.auth.GetMembership(ctx, firstID, nextID); err != nil || m.Role != auth.RoleOwner {
		t.Fatalf("new admin on the install team = %+v, %v; want owner", m, err)
	}
	if u, _ := f.auth.UserByEmail(ctx, "tech@dagweave.com"); u.DefaultTeamID == nil || *u.DefaultTeamID != firstID {
		t.Errorf("new admin default team = %v, want the install team %s", u.DefaultTeamID, firstID)
	}
	if list, _ := f.auth.ListTeamTokens(ctx, firstID); len(list) != 1 {
		t.Errorf("install team tokens = %d, want the one from the first boot", len(list))
	}

	// Someone already on the team keeps their role and starts there too.
	memberID, _ := f.user(t, "ops@dagweave.com")
	if err := f.auth.AddMember(ctx, auth.TeamMember{TeamID: firstID, UserID: memberID, Role: auth.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.SeedInstallTeam(ctx, "ops@dagweave.com", firstID, "", ""); err != nil {
		t.Fatalf("boot naming an existing member: %v", err)
	}
	if m, _ := f.auth.GetMembership(ctx, firstID, memberID); m.Role != auth.RoleEditor {
		t.Errorf("existing member role = %v, want it kept", m.Role)
	}
	if u, _ := f.auth.UserByEmail(ctx, "ops@dagweave.com"); u.DefaultTeamID == nil || *u.DefaultTeamID != firstID {
		t.Errorf("existing member default team = %v, want the install team %s", u.DefaultTeamID, firstID)
	}
}
