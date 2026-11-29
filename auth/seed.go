package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrSeededSuperadmin refuses the one combination that turns a config file into
// the credential for the superadmin surface. ADMIN_PASSWORD and ADMIN_EMAILS are
// read by code that does not know about the other, so this is the only place
// that can see the contradiction.
var ErrSeededSuperadmin = errors.New("a seeded password may not belong to a superadmin: drop ADMIN_PASSWORD, or take the address off ADMIN_EMAILS")

// SeedAdmin ensures a single admin account exists, for a self-host deploy that
// runs with auth on but no open signup. It is a no-op when
// either email or password is empty, and idempotent when the account already
// exists. It reports whether a new account was created. superadmins is the
// ADMIN_EMAILS allowlist keyed by normalised address; an email in it gets
// ErrSeededSuperadmin instead of an account, whether or not the row is there
// already, because the danger is the configuration and not the write.
func SeedAdmin(ctx context.Context, store Store, email, password string, superadmins map[string]bool) (bool, error) {
	if email == "" || password == "" {
		return false, nil
	}
	if superadmins[NormalizeEmail(email)] {
		return false, fmt.Errorf("%s: %w", email, ErrSeededSuperadmin)
	}
	if existing, err := store.UserByEmail(ctx, email); err == nil {
		// Already seeded. Keep the trusted admin verified even if the account
		// predates this seed (e.g. it signed up unverified before being named the
		// admin), otherwise the onboarding gate locks it out.
		if !existing.EmailVerified {
			if v, ok := store.(interface {
				SetEmailVerified(context.Context, string) error
			}); ok {
				if err := v.SetEmailVerified(ctx, existing.ID); err != nil {
					return false, err
				}
			}
		}
		return false, nil
	}
	hash, err := Hash(password)
	if err != nil {
		return false, err
	}
	id, err := NewUserID()
	if err != nil {
		return false, err
	}
	// A seeded admin is a trusted operator, minted verified so the onboarding
	// gate never applies to it.
	if err := store.CreateUser(ctx, User{ID: id, Email: email, PasswordHash: hash, EmailVerified: true}); err != nil {
		// A concurrent seed (or a stale read above) means the account is there.
		if errors.Is(err, ErrEmailTaken) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// SeedTeams backfills a personal team for every user that lacks one (id =
// user.id, an owner membership, and default_team_id set), gated in main by
// TEAMS_ENABLED. It mirrors SeedAdmin: idempotent and safe to run on every
// startup. Returns the number of personal teams newly created.
func SeedTeams(ctx context.Context, store TeamStore) (int, error) {
	return store.BackfillPersonalTeams(ctx)
}

// EnsurePersonalTeam mints the personal team SeedTeams would otherwise leave
// until the next boot: same id as the user, an owner membership, default_team_id
// pointed at it. Signup calls it so a brand-new account has a real row on its
// first request.
func EnsurePersonalTeam(ctx context.Context, ts TeamStore, u User) error {
	return EnsurePersonalTeamOn(ctx, ts, u, PersonalTeamName(u.Email))
}

// PersonalTeamName is what a new account's own team is called: the first word of
// the address's local part, capitalised, as in "Alice's team". An account carries no
// display name, so the address is all there is. db/migrations/0084 renames the
// teams that were still called after an address, and must say the same thing.
func PersonalTeamName(email string) string {
	local, _, _ := strings.Cut(email, "@")
	first := strings.FieldsFunc(local, func(r rune) bool { return strings.ContainsRune("._+-", r) })
	if len(first) == 0 {
		return email
	}
	r, size := utf8.DecodeRuneInString(first[0])
	return string(unicode.ToUpper(r)) + first[0][size:] + "'s team"
}

// EnsurePersonalTeamOn is EnsurePersonalTeam with the name somebody chose,
// which only a superadmin letting an address in does. A team that already exists
// keeps its name.
func EnsurePersonalTeamOn(ctx context.Context, ts TeamStore, u User, name string) error {
	now := time.Now()
	err := ts.CreateTeam(ctx, Team{ID: u.ID, Name: name, Personal: true, CreatedAt: now})
	// An account that already has its team keeps it, exactly as the backfill's ON CONFLICT DO NOTHING does.
	if errors.Is(err, ErrTeamExists) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := ts.AddMember(ctx, TeamMember{TeamID: u.ID, UserID: u.ID, Role: RoleOwner, CreatedAt: now}); err != nil {
		return err
	}
	return ts.SetDefaultTeam(ctx, u.ID, u.ID)
}
