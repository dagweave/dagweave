package authz

// This file is the authorization model: the coarse role -> capability table the
// EmbeddedChecker enforces, plus the OpenFGA DSL sketch kept as a reference for
// model.fga. The embedded implementation is the table below; the DSL is
// documentation only.
//
// OpenFGA authorization model sketch:
//
//	type user
//	type team
//	  relations
//	    define owner:  [user]
//	    define admin:  [user]
//	    define editor: [user]
//	    define viewer: [user]
//	    define member: owner or admin or editor or viewer
//	    define can_manage_members: owner or admin
//	    define can_manage_billing: owner
//	type folder
//	  relations
//	    define owner_team: [team]
//	    define parent: [folder]
//	    define viewer: [user] or editor or owner_team#viewer or parent#viewer
//	    define editor: [user] or owner_team#editor or owner_team#admin or parent#editor
//	type workflow            # same shape for template, connector, source
//	  relations
//	    define owner_team: [team]
//	    define folder: [folder]
//	    define viewer:  [user] or editor or owner_team#viewer or folder#viewer
//	    define editor:  [user] or owner_team#editor or owner_team#admin or folder#editor
//	    define runner:  editor
//	    define deleter: editor or owner_team#admin
//	type run                 # artifact_viewer and log_viewer are in model.fga, not here
//	  relations
//	    define of_workflow: [workflow]
//	    define viewer: of_workflow#viewer
//	type repo                # GitHub repo (id = "owner/name")
//	  relations
//	    define owner_team: [team]
//	    define reader: [user] or writer or owner_team#viewer
//	    define writer: [user] or owner_team#editor or owner_team#admin

// roleCaps is the coarse role -> capability table:
//
//	viewer = reads
//	editor = viewer + create/write/run
//	admin  = editor + delete + member:manage
//	owner  = admin  + billing:manage
//
// Each higher role is a strict superset of the one below it, and capBillingManage is
// the one entry owner holds that admin does not. No route on this build checks
// billing:manage, so through this table owner and admin hold the same rights.
//
// The table is keyed by capability, not object type, so a new object type needs
// no entry here. The repo type rides the existing verb path (repo:read -> capRead,
// viewer and up; repo:write -> capWrite, editor/admin/owner), so a team viewer may
// read the team's repos and an editor and up may publish (write) to them, while
// explicit relation_tuples still widen access per-repo like any other object.
//
// capRunArtifacts and capRunLogs are written out on all four rows instead of
// derived from capRead, so this table holds the whole answer to "who reads a run's
// payloads". Deriving them would put it in actionCapability, which nobody opens to
// ask what a viewer gets, and would leave no line to delete: a team that wants an
// auditor who sees the schedule and not the CSV drops the two entries from
// RoleViewer here and changes nothing else. They start on every row that holds
// capRead because that is what run:read already granted.
var roleCaps = map[Role]map[capability]bool{
	RoleViewer: {
		capRead:         true,
		capRunArtifacts: true,
		capRunLogs:      true,
	},
	RoleEditor: {
		capRead:         true,
		capCreate:       true,
		capWrite:        true,
		capRun:          true,
		capRunArtifacts: true,
		capRunLogs:      true,
	},
	RoleAdmin: {
		capRead:         true,
		capCreate:       true,
		capWrite:        true,
		capRun:          true,
		capDelete:       true,
		capMemberManage: true,
		capApprove:      true,
		capClusterAdmin: true,
		capRunArtifacts: true,
		capRunLogs:      true,
	},
	RoleOwner: {
		capRead:          true,
		capCreate:        true,
		capWrite:         true,
		capRun:           true,
		capDelete:        true,
		capMemberManage:  true,
		capBillingManage: true,
		capApprove:       true,
		capClusterAdmin:  true,
		capRunArtifacts:  true,
		capRunLogs:       true,
	},
}

// Object-only relations an explicit grant may carry, on top of the four role names.
const (
	RelationRunner     = "runner"
	RelationDeleter    = "deleter"
	RelationDispatcher = "dispatcher"
	RelationApprover   = "approver"
	// The two halves of a run somebody may be handed without the other, named
	// after the relations model.fga defines on the run type so a tuple written
	// for one backend means the same thing to the other.
	RelationArtifactViewer = "artifact_viewer"
	RelationLogViewer      = "log_viewer"
)

// tupleRelations lists every relation a grant may carry, cheapest first.
var tupleRelations = []string{RoleViewer.String(), RelationRunner, RelationDeleter, RelationDispatcher, RelationApprover, RelationArtifactViewer, RelationLogViewer, RoleEditor.String(), RoleAdmin.String(), RoleOwner.String()}

// relationAllows is the one place both backends read which relation covers which capability.
func relationAllows(relation string, cap capability, objType string) bool {
	switch relation {
	// One verb each, which is what lets a group hold run-without-edit.
	case RelationRunner:
		return cap == capRun
	case RelationDeleter:
		return cap == capDelete
	// Absent from roleCaps below, so no role reaches it and an editor still cannot pick the namespace.
	case RelationDispatcher:
		return cap == capDispatch
	// Admin and owner hold capApprove too, which is the model's "or can_manage_members from owner_team".
	case RelationApprover:
		return cap == capApprove
	// One payload each and not the run row with it, which no role name can express.
	case RelationArtifactViewer:
		return cap == capRunArtifacts
	case RelationLogViewer:
		return cap == capRunLogs
	}
	// The relation came off relation_tuples or a grants body, so it is a role only if it parses as one.
	role, ok := ParseRole(relation)
	if !ok {
		return false
	}
	// An editor grant on one object is not the team editor role. model.fga defines
	// deleter (and runner) on a type as "editor or ...", so Can edit carries them
	// there, and only there. The team role table is untouched.
	if role == RoleEditor && (cap == capDelete || cap == capRun) {
		return editorGrantCarries[objType][cap]
	}
	return roleAllows(role, cap)
}

// editorGrantCarries is what an editor grant on one object of a type holds beyond
// write, read off the "editor or" in that type's deleter and runner lines in
// model.fga. A test holds it to the model.
var editorGrantCarries = map[string]map[capability]bool{
	"workflow":  {capDelete: true, capRun: true},
	"trigger":   {capDelete: true, capRun: true},
	"template":  {capDelete: true},
	"connector": {capDelete: true},
	"saspec":    {capDelete: true},
	"source":    {capDelete: true},
}

// RoleAllows reports whether a coarse role holds an action, off the same table both
// checkers read. It is what a gate asks when it has to hold with RBAC off, where
// there is no Checker to call.
func RoleAllows(role Role, act Action) bool {
	return roleAllows(role, actionCapability(act))
}

// roleAllows reports whether a coarse role holds the capability an action needs.
// RoleNone (a non-member, or a name that did not parse) holds nothing.
func roleAllows(role Role, cap capability) bool {
	caps, ok := roleCaps[role]
	if !ok {
		return false
	}
	return caps[cap]
}
