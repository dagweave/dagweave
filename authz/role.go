// The coarse team role is a type, not a string, so the four names in model.fga
// are the only values that exist. A team_members row carrying an undefined name
// such as "member" would reach OpenFGA as a contextual tuple and fail every gated
// action on that account. db/migrations/0075 constrains the database side; this
// is the Go side.
package authz

import "errors"

var ErrUndefinedRole = errors.New("a stored role names none of owner, admin, editor or viewer, so it holds nothing and is refused rather than read as no role")

// Role is a coarse team role. Its underlying type is not string, so no name can
// become one by assignment or conversion: ParseRole is the only door.
//
// RoleNone is the zero value and means no role. A non-member, an unmapped group
// and a name this system does not define all land on it, and it holds no
// capability, so each of them denies.
type Role uint8

const (
	RoleNone Role = iota
	RoleViewer
	RoleEditor
	RoleAdmin
	RoleOwner
)

// roleNames is the one place the wire and storage spelling of a role lives.
// Every name here is an assignable ([user]) relation on type team in model.fga,
// which is what makes a Role safe to send as a contextual tuple. The test of
// that name in role_test.go holds the two files to each other.
var roleNames = map[Role]string{
	RoleViewer: "viewer",
	RoleEditor: "editor",
	RoleAdmin:  "admin",
	RoleOwner:  "owner",
}

// ParseRole turns a name read from the database, an API body or a directory
// mapping into a Role. ok is false for anything that is not one of the four, and
// that includes "": the empty string is the absence of a role, not a role, so a
// handler that refuses on !ok refuses a missing one as well as an undefined one.
//
// ok answers only whether s names a role. A caller that has to tell an absent
// value from an undefined one still holds s, and the two are different facts:
// team_invites.role is never empty, while groups.sso_role is empty on every
// group nobody has mapped.
func ParseRole(s string) (Role, bool) {
	for r, name := range roleNames {
		if name == s {
			return r, true
		}
	}
	return RoleNone, false
}

// String is the storage and wire spelling, and "" for RoleNone.
func (r Role) String() string { return roleNames[r] }
