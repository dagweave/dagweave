// Package authz is the relationship-based authorization seam. It answers one
// question for every handler: may this subject take this action on this object? The
// interface is modelled on OpenFGA's Check API so the embedded coarse-role checker
// (the default backend) and the OpenFGA-backed FGAChecker (RBAC_BACKEND=fga) sit
// behind the same seam.
//
// The seam is opt-in: a nil Checker means RBAC is off (the RBAC_ENABLED-off
// default), and the composing authorize() helper skips the Can() call entirely,
// so wiring it into a handler adds no behaviour until the flag is on.
//
// The authorization model (the OpenFGA DSL sketch this embedded checker
// implements) is transcribed in model.go for reference; the deployed model is
// model.fga.
package authz

import (
	"context"
	"strings"
)

// Subject is who a tuple is about: one user, one group standing in for its members, or
// one team role standing in for everyone who holds it.
type Subject struct {
	UserID string
	// Set instead of UserID for a group grant. Can() never sees one; see GroupMemberships.
	GroupID string
	// Set together, instead of UserID, for a role grant: whoever holds Role or a higher
	// role in TeamID at the time of the check. The team is part of the subject so that
	// one team's grant names nobody in another. Only dispatcher takes one; see DispatchRoles.
	TeamID string
	Role   Role
}

// IsGroup reports whether the subject is a group rather than a user.
func (s Subject) IsGroup() bool { return s.GroupID != "" }

// IsRole reports whether the subject is a team role rather than a user.
func (s Subject) IsRole() bool { return s.Role != RoleNone }

// Object is the resource an action targets. Type is the object kind
// ("workflow", "connector", ...) and ID its store id. A collection-scoped
// action (a list endpoint) uses an empty ID.
//
// An ID here is not an ownership claim: Ownership.OwnerTeam reads it
// for repos alone and answers every other type with the caller's own team. So the
// id has to arrive already proved, which is what verified records.
type Object struct {
	Type string
	ID   string
	// Name is what people call the object, set only where ID is not that.
	Name string
	// verified says an owner-scoped store read returned this id for this caller.
	// Unexported, so no literal outside this package can claim it and the only way
	// to set it is VerifiedObject.
	verified bool
}

// Label is the object as a person knows it, for the audit trail.
func (o Object) Label() string {
	if o.Name != "" {
		return o.Name
	}
	return o.ID
}

// Verified reports whether an owner-scoped read produced this object's id. A
// collection-scoped Object has no id and nothing to verify, so it reports false
// and callers ask about the id first.
func (o Object) Verified() bool { return o.verified }

// VerifiedObject names an id that an owner-scoped read has just returned. Go gives
// one package no way to set another's unexported field, so this is exported for
// the store package to call after its read; store is the only caller it may have,
// and TestVerifiedObjectHasOneCaller in this package keeps it that way. Calling it
// anywhere else would stamp ids no read has proved.
func VerifiedObject(typ, id string) Object {
	return Object{Type: typ, ID: id, verified: true}
}

// Action is a "type:verb" capability string, e.g. "workflow:write". The
// verb (and the two team-management actions) map to a coarse capability the
// role table gates on; see actionCapability.
type Action string

// Actions for the resource types that exist today. Verbs: read, write, create,
// run, delete. The two team-management actions (member/billing) are gated by the
// can_manage_* team relations in the model.
const (
	ActionWorkflowRead   Action = "workflow:read"
	ActionWorkflowWrite  Action = "workflow:write"
	ActionWorkflowCreate Action = "workflow:create"
	ActionWorkflowRun    Action = "workflow:run"
	ActionWorkflowDelete Action = "workflow:delete"

	ActionTemplateRead   Action = "template:read"
	ActionTemplateWrite  Action = "template:write"
	ActionTemplateCreate Action = "template:create"
	ActionTemplateDelete Action = "template:delete"

	ActionConnectorRead   Action = "connector:read"
	ActionConnectorWrite  Action = "connector:write"
	ActionConnectorCreate Action = "connector:create"
	ActionConnectorDelete Action = "connector:delete"

	// Asked against a dispatch_scopes row, or a connector to cover every namespace it serves.
	ActionNamespaceDispatch Action = "namespace:dispatch"

	// Reading a connector's own pod logs. Not a "read" verb; see actionCapability.
	ActionConnectorLogs Action = "connector:logs"

	// saspec is a reviewed run identity: a permission template id plus its form
	// answers, held in sa_specs. approve is the separate right to decide on a
	// submitted one, so building an identity and blessing it are different jobs.
	ActionSASpecRead    Action = "saspec:read"
	ActionSASpecWrite   Action = "saspec:write"
	ActionSASpecCreate  Action = "saspec:create"
	ActionSASpecDelete  Action = "saspec:delete"
	ActionSASpecApprove Action = "saspec:approve"

	// source is the registered data-source object type: an
	// owner-scoped, connector-bound readable DB/bucket. Same verb set as connector;
	// the read path additionally checks the owning connector (authorizeOwnedConnector).
	ActionSourceRead   Action = "source:read"
	ActionSourceWrite  Action = "source:write"
	ActionSourceCreate Action = "source:create"
	ActionSourceDelete Action = "source:delete"

	// run:read is the run row: a name, a phase, a duration, a node list. The two
	// below are the payloads that row points at, and they are separate actions for
	// the same reason connector:logs is: an artifact can be a CSV of the records
	// that failed and a log line carries whatever the step printed, while
	// the row carries neither. Both default to every role that holds run:read, so
	// nothing an existing grant could do changes; see roleCaps in model.go.
	ActionRunRead      Action = "run:read"
	ActionRunArtifacts Action = "run:artifacts"
	ActionRunLogs      Action = "run:logs"

	// repo is the GitHub-repository object type: its ID is the "owner/name" full
	// name, not a store id, and it has no owner_id column. The embedded checker
	// resolves its owning team the same request-scoped way as every other object.
	// read = may see the repo, write = may publish to it (the Publish dropdown's
	// writable set).
	ActionRepoRead  Action = "repo:read"
	ActionRepoWrite Action = "repo:write"

	ActionTriggerRead   Action = "trigger:read"
	ActionTriggerWrite  Action = "trigger:write"
	ActionTriggerCreate Action = "trigger:create"
	ActionTriggerRun    Action = "trigger:run"
	ActionTriggerDelete Action = "trigger:delete"

	ActionMemberManage  Action = "member:manage"
	ActionBillingManage Action = "billing:manage"
)

// GlobalOwner is the sentinel owning-team id for read-shared public objects (the
// seeded examples), mirroring store.GlobalOwner. An object owned by it is
// read-only to everyone: reads pass, writes never do. Kept as a local constant so
// this package depends on neither store nor auth.
const GlobalOwner = ""

// Checker is the authorization seam handlers call through. EmbeddedChecker is the
// default (coarse-role) implementation; FGAChecker is the fine-grained
// one. A nil Checker is never called (RBAC off).
type Checker interface {
	// Can reports whether sub may take act on obj.
	Can(ctx context.Context, sub Subject, act Action, obj Object) (bool, error)
	// ListObjects returns the object ids of type objType that sub may take act on.
	// It powers filtered list endpoints. The embedded coarse checker answers it
	// from explicit grants only; broad team-owned visibility is the store's
	// owner_id filter, so this is not the list path in coarse mode. The
	// fine-grained backend answers it from tuples.
	ListObjects(ctx context.Context, sub Subject, act Action, objType string) ([]string, error)
	// Grant writes an explicit relation tuple (role assignment or fine-grained
	// share): sub gains relation on obj.
	Grant(ctx context.Context, obj Object, relation string, sub Subject) error
	// Revoke removes the explicit tuple written by Grant.
	Revoke(ctx context.Context, obj Object, relation string, sub Subject) error
	// GrantsFor lists the explicit grants (fine-grained shares) held on obj: one
	// Grantee per (user, relation) tuple written by Grant. It powers the per-object
	// share view. Coarse team roles are not included: they live in
	// team_members, not the relation_tuples this reads.
	GrantsFor(ctx context.Context, obj Object) ([]Grantee, error)
}

// Grantee is one explicit grant on an object: who holds it, under which relation.
type Grantee struct {
	// Exactly one of UserID, GroupID and TeamID with Role is set, matching the tuple's subject.
	UserID   string
	GroupID  string
	TeamID   string
	Role     Role
	Relation string
}

// Subject projects a Grantee back onto the Subject that Grant/Revoke take.
func (g Grantee) Subject() Subject {
	return Subject{UserID: g.UserID, GroupID: g.GroupID, TeamID: g.TeamID, Role: g.Role}
}

// GroupMemberships resolves which of a team's groups a user belongs to, so a grant made to a group reaches its members.
type GroupMemberships interface {
	// GroupsFor returns the ids of teamID's groups that userID belongs to.
	GroupsFor(ctx context.Context, teamID, userID string) ([]string, error)
}

// Memberships resolves a subject's coarse role in a team. auth.TeamStore backs it
// in production (via a thin adapter); it is a separate interface so this package
// depends on neither auth nor store. Role returns RoleNone when the subject is
// not a member of the team, and the type is what stops an undefined name from
// being one of the answers.
type Memberships interface {
	Role(ctx context.Context, teamID, userID string) (Role, error)
}

// Ownership resolves the owning team id of an object (its owner_id). The embedded
// checker maps object -> owning team through it, then gates on the subject's role
// in that team. Returns GlobalOwner ("") for a public/seeded object.
type Ownership interface {
	OwnerTeam(ctx context.Context, obj Object) (string, error)
}

// ObjectRelation is one (object id, relation) pair a subject holds via an
// explicit tuple, returned by TupleStore.ListForSubject for ListObjects.
type ObjectRelation struct {
	ObjectID string
	Relation string
}

// TupleStore persists explicit relation tuples: the fine-grained grants and role
// assignments the embedded checker consults before falling back to coarse roles.
// Its backing table is relation_tuples, which lives in the
// auth pool; auth.MemoryStore and auth.PostgresStore both implement it. A
// subject is a user, a group or a team role, and the kind is stored with the id.
type TupleStore interface {
	// Has reports whether the tuple (obj, relation, user:sub) exists.
	Has(ctx context.Context, obj Object, relation string, sub Subject) (bool, error)
	// Put writes the tuple, idempotently.
	Put(ctx context.Context, obj Object, relation string, sub Subject) error
	// Delete removes the tuple; absent is not an error.
	Delete(ctx context.Context, obj Object, relation string, sub Subject) error
	// ListForSubject returns every (object id, relation) of type objType granted
	// to the subject by an explicit tuple.
	ListForSubject(ctx context.Context, sub Subject, objType string) ([]ObjectRelation, error)
	// ListForObject returns every (user, relation) tuple granted on obj: the
	// explicit shares held on one resource. Backs GrantsFor / the share view.
	ListForObject(ctx context.Context, obj Object) ([]Grantee, error)
}

// capability is a coarse permission class the role table gates on. Every Action
// maps to exactly one via actionCapability.
type capability int

const (
	capNone capability = iota
	capRead
	capCreate
	capWrite
	capRun
	capDelete
	capMemberManage
	capBillingManage
	// No coarse role holds this one, so only an explicit grant ever does. The grant may name a role.
	capDispatch
	// Whoever manages members holds this, matching the model's rollup from can_manage_members.
	capApprove
	// Cluster administration that a grant on one connector must not carry: reading its
	// pod logs and enrolling a cluster. Admin and owner by role only.
	capClusterAdmin
	// A run's bytes rather than its row. Both read and neither writes, so
	// isReadCapability counts them; roleCaps says who starts out holding them.
	capRunArtifacts
	capRunLogs
)

// isReadCapability reports whether a capability only ever reads. It is what a
// GlobalOwner (public/seeded) object answers yes to, and the reason a run payload
// read is not turned away there while every write still is.
func isReadCapability(cap capability) bool {
	return cap == capRead || cap == capRunArtifacts || cap == capRunLogs
}

// actionCapability maps an Action to the capability a role must hold to perform
// it. The two team-management actions are their own capabilities; everything else
// is classified by the verb after the ':'.
//
// connector:logs is the exception that is not a verb. Reading a connector's own
// pod logs shows target namespaces, Argo instance ids and raw cluster errors, so
// it must not fall out of capRead, which every viewer holds and which every
// connector list already passes. capDelete cannot carry it: an editor grant on
// one connector holds delete, and must not read logs.
//
// connector:create is the second exception. Enrolling a cluster hands out a token
// that reaches the team's cluster, and removing one is already admin-or-owner, so an
// editor who could add a cluster could not take it away. It rides
// capClusterAdmin with the logs, for the same reason: admin and owner, no grant.
//
// run:artifacts and run:logs are not verbs either. Unlike connector:logs they get
// a capability each. Borrowing capRead would make them aliases of run:read that
// nothing could separate; borrowing capDelete would take a run's logs away from
// viewers who read them. Their own row starts out held by exactly the roles that
// hold capRead and can later be dropped from one of them.
func actionCapability(a Action) capability {
	switch a {
	case ActionMemberManage:
		return capMemberManage
	case ActionBillingManage:
		return capBillingManage
	case ActionConnectorLogs, ActionConnectorCreate:
		return capClusterAdmin
	case ActionRunArtifacts:
		return capRunArtifacts
	case ActionRunLogs:
		return capRunLogs
	}
	_, verb, ok := strings.Cut(string(a), ":")
	if !ok {
		return capNone
	}
	switch verb {
	case "read":
		return capRead
	case "create":
		return capCreate
	case "write":
		return capWrite
	case "run":
		return capRun
	case "delete":
		return capDelete
	case "dispatch":
		return capDispatch
	case "approve":
		return capApprove
	default:
		return capNone
	}
}
