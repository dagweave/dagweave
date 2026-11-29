package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The defect this guards: ADMIN_EMAIL/ADMIN_PASSWORD seed an account and
// ADMIN_EMAILS makes the same address a superadmin, so without a check the
// superadmin surface would have a password sitting in a config file. Boot must
// refuse, and it must refuse over an existing row too, because the account
// outlives the write that made it.
func TestSeedAdminRefusesSuperadminPassword(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	admins := map[string]bool{"admin@example.com": true}

	created, err := SeedAdmin(ctx, st, "admin@example.com", "hunter2pass", admins)
	if !errors.Is(err, ErrSeededSuperadmin) || created {
		t.Fatalf("seeding a superadmin password: created=%v err=%v, want false ErrSeededSuperadmin", created, err)
	}
	if _, err := st.UserByEmail(ctx, "admin@example.com"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("a refused seed must leave no account behind: %v", err)
	}

	// ADMIN_EMAILS is normalised at startup and ADMIN_EMAIL is not, so the compare has to be.
	if _, err := SeedAdmin(ctx, st, " Admin@Example.COM ", "hunter2pass", admins); !errors.Is(err, ErrSeededSuperadmin) {
		t.Fatalf("mixed-case seed email: err=%v, want ErrSeededSuperadmin", err)
	}

	// Off the allowlist, so an ordinary seeded operator account still works.
	if created, err := SeedAdmin(ctx, st, "ops@example.com", "hunter2pass", admins); err != nil || !created {
		t.Fatalf("non-superadmin seed: created=%v err=%v, want true nil", created, err)
	}

	// The row already exists and the combination comes back: still a refusal, not a shrug.
	if _, err := SeedAdmin(ctx, st, "ops@example.com", "hunter2pass", map[string]bool{"ops@example.com": true}); !errors.Is(err, ErrSeededSuperadmin) {
		t.Fatalf("existing account named a superadmin: err=%v, want ErrSeededSuperadmin", err)
	}
}

func TestSeedAdmin(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()

	// Empty credentials seed nothing.
	if created, err := SeedAdmin(ctx, st, "", "", nil); err != nil || created {
		t.Fatalf("empty creds: created=%v err=%v, want false nil", created, err)
	}

	// First seed creates the account and it can log in.
	created, err := SeedAdmin(ctx, st, "admin@example.com", "hunter2pass", nil)
	if err != nil || !created {
		t.Fatalf("first seed: created=%v err=%v, want true nil", created, err)
	}
	u, err := st.UserByEmail(ctx, "admin@example.com")
	if err != nil {
		t.Fatalf("UserByEmail after seed: %v", err)
	}
	if ok, _ := Verify(u.PasswordHash, "hunter2pass"); !ok {
		t.Fatal("seeded password does not verify")
	}
	// A seeded admin is a trusted operator, minted verified so the onboarding gate
	// never applies to it.
	if !u.EmailVerified {
		t.Fatal("freshly seeded admin should be email-verified")
	}

	// Seeding again is idempotent: no new account, no error.
	if created, err := SeedAdmin(ctx, st, "admin@example.com", "hunter2pass", nil); err != nil || created {
		t.Fatalf("second seed: created=%v err=%v, want false nil", created, err)
	}
}

// A pre-existing account that later becomes the seeded admin must be flipped to
// verified on the idempotent path, otherwise the onboarding gate locks it out.
func TestSeedAdminVerifiesExistingUnverified(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()

	// An account exists but is unverified, and only later is named the admin.
	hash, err := Hash("hunter2pass")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	id, err := NewUserID()
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if err := st.CreateUser(ctx, User{ID: id, Email: "admin@example.com", PasswordHash: hash, EmailVerified: false}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	// Seeding is idempotent (no new account) but must leave the admin verified.
	created, err := SeedAdmin(ctx, st, "admin@example.com", "hunter2pass", nil)
	if err != nil || created {
		t.Fatalf("seed over existing: created=%v err=%v, want false nil", created, err)
	}
	u, err := st.UserByEmail(ctx, "admin@example.com")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	if !u.EmailVerified {
		t.Fatal("seeding over an existing unverified admin should verify it")
	}
}

// ensurePersonalTeamContract is the store-agnostic half, so the Memory and
// Postgres twins are held to the same behaviour: one call mints the row, the
// owner membership and the default-team pointer, and a second
// call leaves a team that already exists alone. The second half matters because
// every social sign-in runs this, and rewriting the team there would undo a
// rename.
func ensurePersonalTeamContract(t *testing.T, st Store, ts TeamStore) {
	t.Helper()
	ctx := context.Background()
	u := mkUser(t, st, "ensure-"+time.Now().Format("150405.000000")+"@example.com")

	if err := EnsurePersonalTeam(ctx, ts, u); err != nil {
		t.Fatalf("EnsurePersonalTeam: %v", err)
	}
	tm, err := ts.GetTeam(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetTeam after ensure: %v", err)
	}
	if !tm.Personal || tm.Name != PersonalTeamName(u.Email) {
		t.Fatalf("minted team = %+v, want a personal team named for the account", tm)
	}
	if m, err := ts.GetMembership(ctx, u.ID, u.ID); err != nil || m.Role != RoleOwner {
		t.Fatalf("membership = %+v (err %v), want the account owning its own team", m, err)
	}
	back, err := st.UserByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}
	if back.DefaultTeamID == nil || *back.DefaultTeamID != u.ID {
		t.Fatalf("default_team_id = %v, want %s", back.DefaultTeamID, u.ID)
	}

	if err := ts.RenameTeam(ctx, u.ID, "Renamed"); err != nil {
		t.Fatalf("RenameTeam: %v", err)
	}
	if err := EnsurePersonalTeam(ctx, ts, u); err != nil {
		t.Fatalf("EnsurePersonalTeam over an existing team: %v", err)
	}
	if again, _ := ts.GetTeam(ctx, u.ID); again.Name != "Renamed" {
		t.Fatalf("name after a second ensure = %q, want Renamed: a team that exists is never rewritten", again.Name)
	}
}

func TestMemoryEnsurePersonalTeam(t *testing.T) {
	st := NewMemoryStore()
	ensurePersonalTeamContract(t, st, st)
}

func TestPersonalTeamName(t *testing.T) {
	for email, want := range map[string]string{
		"ops@example.com":         "Ops's team",
		"alice.smith@example.com": "Alice's team",
		"j_doe+ci@example.com":    "J's team",
		".odd@example.com":        "Odd's team",
		"...@example.com":         "...@example.com",
	} {
		if got := PersonalTeamName(email); got != want {
			t.Errorf("PersonalTeamName(%q) = %q, want %q", email, got, want)
		}
	}
}
