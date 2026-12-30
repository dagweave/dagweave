package authz

import (
	"context"
	"errors"
	"log"
)

// EmbeddedChecker is the default (coarse-role) Checker: it needs no extra process
// and resolves every decision against the relation_tuples table plus the store's
// owner_id column. It is the auth-off / small-self-host / dev backend;
// RBAC_BACKEND=fga swaps in the OpenFGA-backed FGAChecker behind the same Checker
// interface.
//
// A decision for (subject, action, object) resolves in this order:
//  1. Resolve the object's owning team via Ownership (its owner_id).
//  2. GlobalOwner ("") object: read-only for everyone. Reads pass, writes never
//     do, matching the store's examples-are-read-only semantics.
//  3. Explicit grant: an in-relation_tuples tuple granting the subject a role
//     that covers the action's capability.
//  4. Coarse role: the subject's team_members role in the owning team, mapped
//     through the role -> capability table.
//  5. Role grant, for dispatch only: a tuple naming that same role, or one below it.
//
// Grants are additive: an explicit tuple can only widen access, never narrow it.
type EmbeddedChecker struct {
	tuples  TupleStore
	members Memberships
	owners  Ownership
	// Nil leaves only direct user grants in play.
	groups GroupMemberships
}

// NewEmbedded builds the embedded checker. tuples may be nil (no explicit-grant
// support, coarse roles only); members and owners are required.
func NewEmbedded(tuples TupleStore, members Memberships, owners Ownership, groups GroupMemberships) *EmbeddedChecker {
	return &EmbeddedChecker{tuples: tuples, members: members, owners: owners, groups: groups}
}

// Can implements Checker.
func (c *EmbeddedChecker) Can(ctx context.Context, sub Subject, act Action, obj Object) (bool, error) {
	need := actionCapability(act)

	ownerTeam, err := c.owners.OwnerTeam(ctx, obj)
	if err != nil {
		return false, err
	}
	// GlobalOwner (public/seeded) objects are read-only to everyone.
	if ownerTeam == GlobalOwner {
		return isReadCapability(need), nil
	}

	// (a) Explicit grant honoured first: a tuple granting a role that covers the
	// capability. Additive: a miss falls through to the coarse role.
	granted, err := c.hasGrant(ctx, sub, need, obj, ownerTeam)
	if err != nil {
		return false, err
	}
	if granted {
		return true, nil
	}

	// (b) Coarse role in the owning team.
	role, err := c.members.Role(ctx, ownerTeam, sub.UserID)
	// A role nobody defined holds nothing, and this is where we say so, naming the team, the user and the stored name.
	if errors.Is(err, ErrUndefinedRole) {
		log.Printf("authz: REFUSED %s for user %s on team %s: %v", act, sub.UserID, ownerTeam, err)
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// (c) A personal team is its user, and has no membership row to read: the team
	// id is the user id by the aliasing resolveOwner already depends on
	// (api/auth.go). So no role on a team whose id is your own user id means
	// "personal team", not "stranger", and the owner of it is you. Without this the
	// empty role denies, and with RBAC on that is every read and every write: a
	// solo account that has never made a named team cannot use the product at all.
	//
	// This is a fallback only. An explicit row still wins, so a real role in a
	// real team is never widened by an id that happens to match.
	if role == RoleNone && ownerTeam == sub.UserID {
		role = RoleOwner
	}
	if roleAllows(role, need) {
		return true, nil
	}
	return c.hasRoleGrant(ctx, role, need, obj, ownerTeam)
}

// hasRoleGrant reports whether the object was granted to the role the caller holds in
// its owning team, or to one below it. Only dispatcher takes a role, as in model.fga.
func (c *EmbeddedChecker) hasRoleGrant(ctx context.Context, role Role, need capability, obj Object, ownerTeam string) (bool, error) {
	if c.tuples == nil || obj.ID == "" || need != capDispatch {
		return false, nil
	}
	for _, granted := range DispatchRoles {
		if !role.CoversDispatchGrant(granted) {
			continue
		}
		ok, err := c.tuples.Has(ctx, obj, RelationDispatcher, Subject{TeamID: ownerTeam, Role: granted})
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// hasGrant reports whether an explicit tuple grants the subject a role covering
// the capability on the object. It probes only the roles that actually cover the
// capability, cheapest first.
func (c *EmbeddedChecker) hasGrant(ctx context.Context, sub Subject, need capability, obj Object, ownerTeam string) (bool, error) {
	if c.tuples == nil || obj.ID == "" {
		return false, nil
	}
	subjects, err := c.subjectsFor(ctx, sub, ownerTeam)
	if err != nil {
		return false, err
	}
	for _, relation := range tupleRelations {
		if !relationAllows(relation, need, obj.Type) {
			continue
		}
		for _, s := range subjects {
			ok, err := c.tuples.Has(ctx, obj, relation, s)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
	}
	return false, nil
}

// subjectsFor expands a caller into every subject a tuple could name them by: themselves, then each of the owning team's groups they are in.
func (c *EmbeddedChecker) subjectsFor(ctx context.Context, sub Subject, ownerTeam string) ([]Subject, error) {
	subjects := []Subject{sub}
	if c.groups == nil || sub.UserID == "" {
		return subjects, nil
	}
	ids, err := c.groups.GroupsFor(ctx, ownerTeam, sub.UserID)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		subjects = append(subjects, Subject{GroupID: id})
	}
	return subjects, nil
}

// ListObjects implements Checker. The embedded coarse checker answers it from
// explicit grants only: team-owned visibility is served by the store's
// owner_id = activeTeam filter, not this call, so list
// endpoints keep their single indexed query. Returns the ids the subject can act
// on via an explicit tuple whose relation covers the action.
func (c *EmbeddedChecker) ListObjects(ctx context.Context, sub Subject, act Action, objType string) ([]string, error) {
	out := []string{}
	if c.tuples == nil {
		return out, nil
	}
	need := actionCapability(act)
	pairs, err := c.tuples.ListForSubject(ctx, sub, objType)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, p := range pairs {
		if seen[p.ObjectID] {
			continue
		}
		if relationAllows(p.Relation, need, objType) {
			out = append(out, p.ObjectID)
			seen[p.ObjectID] = true
		}
	}
	return out, nil
}

// Grant implements Checker: it writes an explicit relation tuple.
func (c *EmbeddedChecker) Grant(ctx context.Context, obj Object, relation string, sub Subject) error {
	if c.tuples == nil {
		return nil
	}
	return c.tuples.Put(ctx, obj, relation, sub)
}

// Revoke implements Checker: it removes the tuple written by Grant.
func (c *EmbeddedChecker) Revoke(ctx context.Context, obj Object, relation string, sub Subject) error {
	if c.tuples == nil {
		return nil
	}
	return c.tuples.Delete(ctx, obj, relation, sub)
}

// GrantsFor implements Checker: it returns the explicit grants on obj straight
// from the relation_tuples store. A nil tuple store (coarse-only) has none.
func (c *EmbeddedChecker) GrantsFor(ctx context.Context, obj Object) ([]Grantee, error) {
	if c.tuples == nil {
		return []Grantee{}, nil
	}
	return c.tuples.ListForObject(ctx, obj)
}
