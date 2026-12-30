package authz

import (
	"context"
	_ "embed"
	"errors"
	"log"
	"strings"
)

// ModelDSL is the OpenFGA authorization model (schema 1.1) this checker enforces,
// embedded so the deployed model can be bootstrapped from the same source the code
// reasons about. Its relations mirror model.go's coarse role -> capability table
// (viewer/editor/admin/owner -> can_read/can_write/can_delete/can_manage_*), so the
// FGAChecker and EmbeddedChecker decide the same way behind the Checker interface.
//
//go:embed model.fga
var ModelDSL string

// ContextualTuple is one relation edge supplied to a Check as a contextual
// (non-persisted) tuple. FGAChecker derives every edge a decision needs per-request
// from the same data the embedded checker uses (the caller's team role and the
// object's owning team), so the store needs zero backfill. Exported so the api
// package's SDK adapter can name it when satisfying FGAClient.
type ContextualTuple struct {
	User     string
	Relation string
	Object   string
}

// FGAClient is the narrow slice of the OpenFGA SDK the checker depends on. Keeping
// it an interface (rather than reaching for *client.OpenFgaClient directly) lets
// the unit test drive Can with a fake that records the Check request and returns a
// scripted decision, so it needs no live OpenFGA server; the real adapter lives in
// the api package (BuildFGAChecker) where the SDK is imported.
type FGAClient interface {
	// Check evaluates relation of object for user, with contextual tuples layered
	// on top of the store, and returns whether it is allowed.
	Check(ctx context.Context, user, relation, object string, contextual []ContextualTuple) (bool, error)
	// Write persists a single fine-grained tuple (user, relation, object).
	Write(ctx context.Context, user, relation, object string) error
	// Delete removes a single fine-grained tuple (user, relation, object).
	Delete(ctx context.Context, user, relation, object string) error
	// Read returns the persisted tuples on object as (user, relation) pairs, the
	// explicit shares Grant wrote. Contextual (per-request) tuples are never
	// persisted, so this only sees fine-grained grants.
	Read(ctx context.Context, object string) ([]Grantee, error)
}

// FGAChecker is the OpenFGA-backed Checker. It holds an
// OpenFGA client plus the exact same Memberships (coarse team roles) and Ownership
// (request-scoped owning team) the EmbeddedChecker uses. Every Can decision ships
// the edges it needs as contextual tuples derived per-request, so no relation data
// is ever pre-written: the store stays empty except for the fine-grained tuples
// Grant writes. It sits behind the same Checker interface as EmbeddedChecker and is
// selected by RBAC_BACKEND=fga; embedded stays the default.
type FGAChecker struct {
	client  FGAClient
	members Memberships
	owners  Ownership
	// Nil leaves only direct user grants in play.
	groups       GroupMemberships
	teamsEnabled bool
}

// NewFGA builds the OpenFGA-backed checker. members and owners are the same
// adapters the embedded checker uses (team roles and request-scoped ownership).
func NewFGA(cl FGAClient, members Memberships, owners Ownership, groups GroupMemberships, teamsEnabled bool) *FGAChecker {
	return &FGAChecker{client: cl, members: members, owners: owners, groups: groups, teamsEnabled: teamsEnabled}
}

// Can implements Checker. It resolves the object's owning team, then asks OpenFGA
// whether the caller holds the action's mapped relation on the object, supplying
// two contextual tuples that stand in for the store's own scoping:
//
//  1. object -> team parentage: {team:<T>, owner_team, <type>:<id>}, only for a
//     concrete resource object (not a team-scoped or collection check).
//  2. caller's coarse role: {user:<U>, <role>, team:<T>} where <role> is the
//     caller's team_members role (owner/admin/editor/viewer == the team relation
//     names), omitted for a non-member (RoleNone), which then denies.
//
// GlobalOwner ("") objects short-circuit exactly like the embedded checker: no FGA
// call, allowed iff the action is a read.
func (c *FGAChecker) Can(ctx context.Context, sub Subject, act Action, obj Object) (bool, error) {
	ownerTeam, err := c.owners.OwnerTeam(ctx, obj)
	if err != nil {
		return false, err
	}
	// GlobalOwner (public/seeded) objects are read-only to everyone, as in the
	// embedded checker, so the FGA round-trip is skipped.
	if ownerTeam == GlobalOwner {
		return isReadCapability(actionCapability(act)), nil
	}
	if sub.UserID == "" {
		return false, nil
	}

	objRel, teamRel, teamScoped := fgaRelation(act)

	user := "user:" + sub.UserID
	teamObject := "team:" + ownerTeam

	var contextual []ContextualTuple
	// Caller's coarse role in the owning team, as a contextual tuple. A non-member
	// contributes nothing, so OpenFGA denies.
	role, err := c.members.Role(ctx, ownerTeam, sub.UserID)
	// Refused and logged the same way as the embedded checker, so both backends agree.
	if errors.Is(err, ErrUndefinedRole) {
		log.Printf("authz: REFUSED %s for user %s on team %s: %v", act, sub.UserID, ownerTeam, err)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A personal team is its user: the team id is the user id by the aliasing
	// resolveOwner depends on (api/auth.go), and such a team has no membership row to
	// read. Without this fallback the empty role contributes no tuple, OpenFGA is handed
	// nothing and denies every read and write for a user who never made a named team.
	// The embedded checker has the same fallback (authz/embedded.go); both backends must
	// agree.
	//
	// This is a fallback only. A real row still wins, so no role in a real team is
	// widened by an id that happens to match.
	if role == RoleNone && ownerTeam == sub.UserID {
		role = RoleOwner
	}
	// Gated on the name rather than the value, so the only relation this can ever send is one of the four model.fga marks assignable.
	if relation := role.String(); relation != "" {
		contextual = append(contextual, ContextualTuple{User: user, Relation: relation, Object: teamObject})
	}

	// Membership edges, so a tuple naming group:<id>#member resolves to the caller. Postgres stays the one source of truth an IdP sync will write to.
	groupIDs, err := c.groupsFor(ctx, ownerTeam, sub.UserID)
	if err != nil {
		return false, err
	}
	for _, id := range groupIDs {
		contextual = append(contextual, ContextualTuple{User: user, Relation: "member", Object: "group:" + id})
	}

	// A team-scoped action (create, member:manage, billing:manage) or a
	// collection-scoped check (empty obj.ID) is decided against the team object with
	// the team capability relation (can_read/can_write/can_delete/can_manage_*).
	// Owner/admin/editor hold the capability via the model's rollup but are not
	// direct object-relation (viewer/editor) members of the team, so the object
	// relation would wrongly deny them here. A concrete object is decided against
	// <type>:<id> with the object relation, its owning team supplied as owner_team.
	object := teamObject
	relation := teamRel
	if !teamScoped && obj.ID != "" {
		object = obj.Type + ":" + obj.ID
		relation = objRel
		contextual = append(contextual, ContextualTuple{User: teamObject, Relation: "owner_team", Object: object})
	}
	if relation == "" {
		return false, nil
	}

	return c.client.Check(ctx, user, relation, object, contextual)
}

// fgaRelation maps an Action to the OpenFGA relations it checks: objRel is the
// relation on a concrete resource object (<type>:<id>), teamRel is the team
// capability used for a team-scoped action or a collection check (empty id).
// teamScoped == true means the action only ever decides against the team object
// (create + the two management actions); for those objRel is empty. repo uses
// reader/writer instead of viewer/editor.
//
// connector:logs is team-scoped for a reason of its own. The object relation that
// matches its capability is deleter, which the model defines as "editor or
// can_delete from owner_team", so an editor share on one connector would carry
// log access with it. Deciding against can_delete on the team instead keeps the
// gate at admin-or-owner, matching what the embedded checker does.
//
// The two run payload actions are object-scoped, on relations the run type defines
// as "or viewer", so they answer exactly what run:read answers. That "or viewer" in
// model.fga is what keeps them separable in this backend, because the model is data
// an operator pins and can deploy without it.
func fgaRelation(act Action) (objRel, teamRel string, teamScoped bool) {
	switch act {
	case ActionMemberManage:
		return "", "can_manage_members", true
	case ActionBillingManage:
		return "", "can_manage_billing", true
	case ActionConnectorLogs, ActionConnectorCreate:
		return "", "can_delete", true
	case ActionRunArtifacts:
		return RelationArtifactViewer, "can_read", false
	case ActionRunLogs:
		return RelationLogViewer, "can_read", false
	}
	typ, verb, ok := strings.Cut(string(act), ":")
	if !ok {
		return "", "", false
	}
	switch verb {
	case "create":
		return "", "can_write", true
	case "read":
		if typ == "repo" {
			return "reader", "can_read", false
		}
		return "viewer", "can_read", false
	case "write":
		if typ == "repo" {
			return "writer", "can_write", false
		}
		return "editor", "can_write", false
	case "run":
		return "runner", "can_write", false
	case "delete":
		return "deleter", "can_delete", false
	// The empty team relation matters: a collection check has no object id and denies below without calling OpenFGA.
	case "dispatch":
		return RelationDispatcher, "", false
	// Approving is always about one concrete spec, so there is no team-wide form of it either.
	case "approve":
		return RelationApprover, "", false
	}
	return "", "", false
}

// ListObjects implements Checker. The contextual-tuple design leaves the store with
// no relation edges to enumerate except explicit Grant tuples, and team-owned
// visibility is served by the store's owner_id filter as in the embedded backend, so
// this returns empty. Explicit-share enumeration is not implemented.
func (c *FGAChecker) ListObjects(ctx context.Context, sub Subject, act Action, objType string) ([]string, error) {
	return []string{}, nil
}

// Grant implements Checker: it persists a fine-grained tuple granting the subject
// the relation on the object (an explicit per-object share, additive to the coarse
// role).
func (c *FGAChecker) Grant(ctx context.Context, obj Object, relation string, sub Subject) error {
	if obj.ID == "" {
		return nil
	}
	return c.client.Write(ctx, fgaSubject(sub), relation, obj.Type+":"+obj.ID)
}

// Revoke implements Checker: it removes the tuple written by Grant.
func (c *FGAChecker) Revoke(ctx context.Context, obj Object, relation string, sub Subject) error {
	if obj.ID == "" {
		return nil
	}
	return c.client.Delete(ctx, fgaSubject(sub), relation, obj.Type+":"+obj.ID)
}

// GrantsFor implements Checker: it reads the explicit grants on obj from OpenFGA
// via a Read on the resource object. The SDK adapter already strips the "user:"
// prefix, so the Grantees come back keyed on the raw user id.
func (c *FGAChecker) GrantsFor(ctx context.Context, obj Object) ([]Grantee, error) {
	if obj.ID == "" {
		return []Grantee{}, nil
	}
	return c.client.Read(ctx, obj.Type+":"+obj.ID)
}

// groupsFor returns the caller's groups in the owning team, or nothing when no group seam is wired.
func (c *FGAChecker) groupsFor(ctx context.Context, ownerTeam, userID string) ([]string, error) {
	if c.groups == nil || userID == "" {
		return nil, nil
	}
	return c.groups.GroupsFor(ctx, ownerTeam, userID)
}

// dispatchUsersets are the team relations model.fga lets a dispatcher tuple name. Each
// is held by that role and the ones above it, through the caller's contextual role tuple.
var dispatchUsersets = map[Role]string{
	RoleEditor: "editor_or_above",
	RoleAdmin:  "admin_or_above",
	RoleOwner:  "owner",
}

// RoleOfUserset is the inverse of dispatchUsersets, for reads.
func RoleOfUserset(relation string) (Role, bool) {
	for r, name := range dispatchUsersets {
		if name == relation {
			return r, true
		}
	}
	return RoleNone, false
}

// fgaSubject renders a Subject as an OpenFGA user string: a plain user, the group's
// member userset, or the team's userset for a role.
func fgaSubject(sub Subject) string {
	if sub.IsRole() {
		return "team:" + sub.TeamID + "#" + dispatchUsersets[sub.Role]
	}
	if sub.IsGroup() {
		return "group:" + sub.GroupID + "#member"
	}
	return "user:" + sub.UserID
}
