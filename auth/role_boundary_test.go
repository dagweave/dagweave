package auth

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
)

// fakeRow stands in for a pgx row so the two scanners that read a role column can
// be asked what they do with one, without a database behind them.
type fakeRow []any

func (r fakeRow) Scan(dest ...any) error {
	for i := range dest {
		d := reflect.ValueOf(dest[i]).Elem()
		if r[i] == nil {
			d.Set(reflect.Zero(d.Type()))
			continue
		}
		d.Set(reflect.ValueOf(r[i]))
	}
	return nil
}

// TestScanInviteParsesTheRoleColumn holds the team_invites boundary. A row older
// than the 0078 CHECK can still name a role nobody defined, and the scan refuses
// it before it can reach AddMember.
func TestScanInviteParsesTheRoleColumn(t *testing.T) {
	for _, stored := range []string{"member", ""} {
		_, err := scanInvite(fakeRow{"i1", "acme", "ann@x.io", stored, "h1", "",
			time.Now(), time.Now().Add(time.Hour), (*time.Time)(nil)})
		if !errors.Is(err, authz.ErrUndefinedRole) {
			t.Errorf("a team_invites row holding %q scanned with err %v, want ErrUndefinedRole", stored, err)
		}
	}
	for _, tc := range []struct {
		stored string
		want   authz.Role
	}{
		{"owner", authz.RoleOwner},
		{"viewer", authz.RoleViewer},
	} {
		inv, err := scanInvite(fakeRow{"i1", "acme", "ann@x.io", tc.stored, "h1", "",
			time.Now(), time.Now().Add(time.Hour), (*time.Time)(nil)})
		if err != nil {
			t.Fatalf("scanInvite(role=%q): %v", tc.stored, err)
		}
		if inv.Role != tc.want {
			t.Errorf("a team_invites row holding %q redeemed as %v, want %v", tc.stored, inv.Role, tc.want)
		}
	}
}

// TestScanGroupParsesTheSSORoleColumn holds the groups boundary. ” is that
// column's default and means nobody has mapped the group, which the sync reads as
// no role; a name nobody defines has to read the same way rather than reaching
// UpdateMemberRole.
func TestScanGroupParsesTheSSORoleColumn(t *testing.T) {
	for _, tc := range []struct {
		stored string
		want   authz.Role
	}{
		{"editor", authz.RoleEditor},
		{"", authz.RoleNone},
		{"member", authz.RoleNone},
	} {
		g, err := scanGroup(fakeRow{"g1", "acme", "Platform", GroupSourceIDP,
			"platform@acme.co.uk", tc.stored, time.Now(), ""})
		if err != nil {
			t.Fatalf("scanGroup(sso_role=%q): %v", tc.stored, err)
		}
		if g.SSORole != tc.want {
			t.Errorf("a groups row holding sso_role %q read back as %v, want %v", tc.stored, g.SSORole, tc.want)
		}
	}
}

// TestSyncAdoptsNoRoleFromAGroupWithNone is the SSO half: a mapped group carrying
// no role leaves the member alone instead of joining them as one, which is what
// roleRank's zero rung is for.
func TestSyncAdoptsNoRoleFromAGroupWithNone(t *testing.T) {
	if got := roleRank(authz.RoleNone); got != 0 {
		t.Fatalf("roleRank(RoleNone) = %d, want 0; an unmapped group would outrank a viewer", got)
	}
	if roleRank(RoleViewer) <= roleRank(authz.RoleNone) {
		t.Fatal("a viewer does not outrank no role, so the highest mapped group cannot win")
	}
}
