// The versioned public API. Every /api/v1 route DELEGATES to the very handler
// the session-authenticated UI already calls, so the authz check a route
// carries is not re-stated here and cannot drift: the
// same function body runs either way. All requireAPIToken adds is a narrower
// identity (an API token instead of a session cookie), a scope the token must
// carry, and the rate-limit budget; a write adds the idempotency claim under it.
// Nothing here can widen what the caller may do, because nothing here decides
// what the caller may do.

package api

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// v1Prefix is the whole public surface; the csrf middleware exempts it by this prefix.
const v1Prefix = "/api/v1/"

// v1Route is one public endpoint: the method and scope it demands, and the
// handler it delegates to. readOnly says the route changes nothing, which is not
// the same as being a GET: a body-carrying computation is a POST and still
// leaves no trace.
type v1Route struct {
	method   string
	pattern  string
	scope    string
	handler  http.HandlerFunc
	readOnly bool
	// compiles marks a route whose handler reaches the compiler. The token budget
	// counts requests a minute and never concurrency, so it cannot see a handful of
	// megabyte documents in the compiler at once; only the bound can.
	compiles bool
}

// v1Routes is the whole public surface, omitting what this server cannot serve.
func (s *Server) v1Routes() []v1Route {
	routes := []v1Route{}
	if s.Runs != nil && s.Dispatcher != nil {
		routes = append(routes,
			v1Route{http.MethodGet, "/api/v1/runs", scopeRunsRead, s.listRuns, true, false},
			v1Route{http.MethodGet, "/api/v1/runs/{id}", scopeRunsRead, s.getRun, true, false},
			// Its own scope, matching the run:logs the handler authorizes.
			v1Route{http.MethodGet, "/api/v1/runs/{id}/nodes/{nodeId}/logs", scopeRunsLogs, s.getNodeLogs, true, false},
		)
		// A write with nowhere to record its key would dispatch again on every retry, so the route is absent rather than unguarded.
		if s.Idempotency != nil {
			routes = append(routes,
				v1Route{http.MethodPost, "/api/v1/workflows/{id}/run", scopeRunsWrite, s.v1RunWorkflow, false, true},
				// A rerun starts a run, so it is priced and scoped as one.
				v1Route{http.MethodPost, "/api/v1/runs/{id}/rerun", scopeRunsWrite, s.v1RerunRun, false, true},
				// Stopping is acting on a run, so it takes the scope that starts one.
				v1Route{http.MethodPost, "/api/v1/runs/{id}/stop", scopeRunsWrite, s.v1StopRun, false, false},
				v1Route{http.MethodPost, "/api/v1/runs/{id}/terminate", scopeRunsWrite, s.v1TerminateRun, false, false},
				v1Route{http.MethodPost, "/api/v1/runs/{id}/suspend", scopeRunsWrite, s.v1SuspendRun, false, false},
				v1Route{http.MethodPost, "/api/v1/runs/{id}/retry", scopeRunsWrite, s.v1RetryRun, false, false},
				v1Route{http.MethodPost, "/api/v1/runs/{id}/resume", scopeRunsWrite, s.v1ResumeRun, false, false},
				v1Route{http.MethodPost, "/api/v1/runs/{id}/cancel", scopeRunsWrite, s.v1CancelRun, false, false},
			)
			// Run now starts a run, so it is scoped as one.
			if s.Triggers != nil {
				routes = append(routes,
					v1Route{http.MethodPost, "/api/v1/triggers/{id}/fire", scopeRunsWrite, s.v1FireTrigger, false, true})
			}
		}
		routes = append(routes,
			v1Route{http.MethodGet, "/api/v1/workflows/{id}/runs", scopeRunsRead, s.listWorkflowRuns, true, false},
			// The run picker, gated on permission to run the workflow, so it takes the scope that starts one.
			v1Route{http.MethodGet, "/api/v1/workflows/{id}/clusters", scopeRunsWrite, s.listRunClusters, true, false},
			v1Route{http.MethodGet, "/api/v1/runs/adopted", scopeRunsRead, s.listAdoptedRuns, true, false},
			v1Route{http.MethodGet, "/api/v1/runs/{id}/diff", scopeRunsRead, s.runDiffHandler, true, false},
			v1Route{http.MethodGet, "/api/v1/workflows/{id}/metrics", scopeRunsRead, s.workflowMetrics, true, false},
			v1Route{http.MethodGet, "/api/v1/metrics", scopeRunsRead, s.metrics, true, false},
			v1Route{http.MethodGet, "/api/v1/metrics/workflows", scopeRunsRead, s.workflowsHealth, true, false},
			v1Route{http.MethodGet, "/api/v1/analysis", scopeRunsRead, s.analysis, true, false},
			v1Route{http.MethodGet, "/api/v1/runs/{id}/artifacts", scopeRunsArtifacts, s.v1ListRunArtifacts, true, false},
		)
		if s.ArtifactBytes != nil {
			routes = append(routes, v1Route{http.MethodGet, "/api/v1/runs/{id}/artifacts/content", scopeRunsArtifacts, s.v1ReadRunArtifact, true, false})
		}
		if s.Idempotency != nil {
			routes = append(routes,
				// Sharing a run from your own machine is acting on a run.
				v1Route{http.MethodPost, "/api/v1/runs/{id}/share", scopeRunsWrite, strictBody[struct{}](s.shareRun), false, false},
				v1Route{http.MethodDelete, "/api/v1/runs/{id}/share", scopeRunsWrite, strictBody[struct{}](s.unshareRun), false, false},
			)
			if s.RunUploadSecret != "" {
				routes = append(routes, v1Route{http.MethodPost, "/api/v1/workflows/{id}/inputs", scopeRunsWrite, s.v1UploadRunInput, false, false})
			}
		}
	}
	if s.Connectors != nil {
		routes = append(routes,
			v1Route{http.MethodGet, "/api/v1/connectors", scopeClustersRead, s.listConnectors, true, false},
			v1Route{http.MethodGet, "/api/v1/machines", scopeClustersRead, s.listMachines, true, false},
			v1Route{http.MethodGet, "/api/v1/connectors/{id}/health", scopeClustersRead, s.v1ConnectorHealth, true, false},
		)
		if s.Idempotency != nil {
			routes = append(routes,
				v1Route{http.MethodDelete, "/api/v1/connectors/{id}", scopeClustersWrite, strictBody[struct{}](s.deleteConnector), false, false},
				v1Route{http.MethodDelete, "/api/v1/machines/{id}", scopeClustersWrite, strictBody[struct{}](s.deleteMachine), false, false},
			)
		}
		if s.Sources != nil {
			routes = append(routes, v1Route{http.MethodGet, "/api/v1/sources", scopeClustersRead, s.listSources, true, false})
			if s.Idempotency != nil {
				routes = append(routes,
					v1Route{http.MethodPost, "/api/v1/sources", scopeClustersWrite, strictBody[sourceCreateRequest](s.createSource), false, false},
					v1Route{http.MethodDelete, "/api/v1/sources/{id}", scopeClustersWrite, strictBody[struct{}](s.deleteSource), false, false},
				)
			}
		}
		// These talk to the connector, so they need the dispatcher the run routes need.
		if s.Runs != nil && s.Dispatcher != nil {
			routes = append(routes, v1Route{http.MethodGet, "/api/v1/connectors/{id}/logs", scopeClustersRead, s.connectorLogsHandler, true, false})
			if s.Sources != nil {
				routes = append(routes,
					v1Route{http.MethodGet, "/api/v1/sources/{id}/items", scopeClustersRead, s.listSourceItemsHandler, true, false},
					v1Route{http.MethodGet, "/api/v1/sources/{id}/items/{itemId}", scopeClustersRead, s.getSourceItemHandler, true, false},
				)
			}
		}
	}
	if s.Triggers != nil {
		routes = append(routes, v1Route{http.MethodGet, "/api/v1/triggers", scopeTriggersRead, s.listTriggers, true, false})
		if s.Idempotency != nil {
			routes = append(routes,
				v1Route{http.MethodPost, "/api/v1/triggers", scopeTriggersWrite, s.v1CreateTrigger, false, false},
				// A rotation's secret is held out of the replay record by updateTrigger itself.
				v1Route{http.MethodPut, "/api/v1/triggers/{id}", scopeTriggersWrite, s.updateTrigger, false, false},
				v1Route{http.MethodDelete, "/api/v1/triggers/{id}", scopeTriggersWrite, s.deleteTrigger, false, false},
			)
		}
	}
	routes = append(routes,
		v1Route{http.MethodGet, "/api/v1/workflows", scopeWorkflowsRead, s.v1ListWorkflows, true, false},
		// The read half of the pair a machine needs: PUT has been here since 0003 and nothing could read back what it wrote.
		v1Route{http.MethodGet, "/api/v1/workflows/{id}", scopeWorkflowsRead, s.getWorkflow, true, false},
		v1Route{http.MethodPost, "/api/v1/workflows/validate", scopeWorkflowsRead, s.v1ValidateWorkflow, true, true},
		// The registry, not the caller's workspace, so it needs no store and is always served.
		v1Route{http.MethodGet, "/api/v1/node-types", scopeWorkflowsRead, s.v1NodeTypes, true, false},
	)
	if s.Idempotency != nil {
		routes = append(routes,
			v1Route{http.MethodPost, "/api/v1/workflows", scopeWorkflowsWrite, s.v1CreateWorkflow, false, true},
			v1Route{http.MethodPut, "/api/v1/workflows/{id}", scopeWorkflowsWrite, s.v1UpdateWorkflow, false, true},
			v1Route{http.MethodPut, "/api/v1/workflows/{id}/labels", scopeWorkflowsWrite, s.v1SetWorkflowLabels, false, false},
			// Destroying is not editing, so it is a scope of its own.
			v1Route{http.MethodDelete, "/api/v1/workflows/{id}", scopeWorkflowsDelete, s.deleteWorkflow, false, false},
		)
	}
	if s.Audit != nil {
		routes = append(routes, v1Route{http.MethodGet, "/api/v1/audit", scopeAuditRead, s.listAudit, true, false})
	}
	// What the builder asks while you edit. None of it is stored.
	routes = append(routes,
		v1Route{http.MethodPost, "/api/v1/decompile", scopeWorkflowsRead, s.v1Decompile, true, true},
		v1Route{http.MethodGet, "/api/v1/ir-schema", scopeWorkflowsRead, s.irSchema, true, false},
		v1Route{http.MethodGet, "/api/v1/blueprints", scopeWorkflowsRead, s.listBlueprints, true, false},
		v1Route{http.MethodGet, "/api/v1/catalog", scopeWorkflowsRead, s.listCatalog, true, false},
		v1Route{http.MethodPost, "/api/v1/expressions/check", scopeWorkflowsRead, strictBody[expressionRequest](s.checkExpression), true, true},
		v1Route{http.MethodPost, "/api/v1/expressions/evaluate", scopeWorkflowsRead, strictBody[expressionRequest](s.evaluateExpression), true, true},
		v1Route{http.MethodGet, "/api/v1/expressions/vocabulary", scopeWorkflowsRead, s.expressionWords, true, false},
		v1Route{http.MethodGet, "/api/v1/schedule-preview", scopeWorkflowsRead, s.schedulePreview, true, false},
	)
	if s.Idempotency != nil {
		routes = append(routes,
			v1Route{http.MethodPost, "/api/v1/workflows/{id}/duplicate", scopeWorkflowsWrite, strictBody[struct{}](s.duplicateWorkflow), false, false},
			// Update N workflows in the WorkflowTemplates view.
			v1Route{http.MethodPost, "/api/v1/workflows/{id}/upgrade", scopeWorkflowsWrite, strictBody[struct {
				Base string `json:"base"`
			}](s.upgradeWorkflow), false, false},
			// A run's recommendation, applied. A Git-linked workflow also needs git:write, checked in the handler.
			v1Route{http.MethodPost, "/api/v1/workflows/{id}/resources", scopeWorkflowsWrite, s.rightsizeWorkflow, false, true},
		)
		if s.Runs != nil && s.Dispatcher != nil && s.Connectors != nil {
			// A schedule starts runs on the cluster, so it is scoped as a run.
			routes = append(routes, v1Route{http.MethodPost, "/api/v1/workflows/{id}/deploy-schedule", scopeRunsWrite, strictBody[v1ScheduleTarget](s.deploySchedule), false, true})
			if s.Schedules != nil {
				routes = append(routes,
					v1Route{http.MethodGet, "/api/v1/workflows/{id}/deploy-schedule", scopeRunsRead, s.listWorkflowSchedules, true, false},
					v1Route{http.MethodDelete, "/api/v1/workflows/{id}/deploy-schedule", scopeRunsWrite, strictBody[scheduleRemoveRequest](s.removeSchedule), false, false},
				)
			}
		}
	}
	if s.Triggers != nil {
		routes = append(routes, v1Route{http.MethodGet, "/api/v1/workflows/{id}/triggers", scopeTriggersRead, s.listWorkflowTriggers, true, false})
	}
	if s.Audit != nil {
		routes = append(routes, v1Route{http.MethodGet, "/api/v1/audit/actions", scopeAuditRead, s.listAuditActions, true, false})
	}
	// The Import dialog: a paste, a GitHub repo, or a connected cluster.
	if s.Idempotency != nil {
		routes = append(routes,
			v1Route{http.MethodPost, "/api/v1/import/bulk", scopeWorkflowsWrite, s.v1ImportBulk, false, true},
			v1Route{http.MethodPost, "/api/v1/git/import", scopeWorkflowsWrite, strictBody[gitImportRequest](s.gitImport), false, true},
		)
	}
	if s.Runs != nil && s.Dispatcher != nil && s.Connectors != nil {
		routes = append(routes, v1Route{http.MethodPost, "/api/v1/cluster/list", scopeClustersRead, strictBody[clusterListRequest](s.clusterList), true, false})
		if s.Idempotency != nil {
			routes = append(routes, v1Route{http.MethodPost, "/api/v1/cluster/import", scopeWorkflowsWrite, strictBody[clusterImportRequest](s.clusterImport), false, true})
		}
	}
	// WorkflowTemplates and the marketplace, as the Workspace and Library show them.
	routes = append(routes,
		v1Route{http.MethodGet, "/api/v1/templates", scopeTemplatesRead, s.listTemplates, true, false},
		v1Route{http.MethodGet, "/api/v1/templates/{name}", scopeTemplatesRead, s.getTemplate, true, false},
		v1Route{http.MethodGet, "/api/v1/marketplace/listings", scopeTemplatesRead, s.marketplaceListings, true, false},
		v1Route{http.MethodGet, "/api/v1/marketplace/listings/{name}", scopeTemplatesRead, s.marketplaceListing, true, false},
	)
	if s.Idempotency != nil {
		routes = append(routes,
			v1Route{http.MethodPost, "/api/v1/templates/publish", scopeTemplatesWrite, s.v1PublishTemplate, false, true},
			v1Route{http.MethodPut, "/api/v1/templates/{name}/published", scopeTemplatesWrite, strictBody[v1PublishedRequest](s.setPublished), false, false},
			v1Route{http.MethodPost, "/api/v1/marketplace/install", scopeTemplatesWrite, strictBody[v1InstallRequest](s.marketplaceInstall), false, false},
			v1Route{http.MethodPost, "/api/v1/workflows/{id}/decompose", scopeTemplatesWrite, s.v1Decompose, false, true},
		)
	}
	routes = append(routes, s.v1TeamRoutes()...)
	// Git links and Push to Git.
	routes = append(routes,
		v1Route{http.MethodGet, "/api/v1/git/status", scopeGitRead, s.gitStatus, true, false},
		v1Route{http.MethodGet, "/api/v1/git/repos", scopeGitRead, s.listGitRepos, true, false},
		v1Route{http.MethodGet, "/api/v1/workflows/{id}/git", scopeGitRead, s.getWorkflowGitLink, true, false},
	)
	if s.Idempotency != nil {
		routes = append(routes,
			v1Route{http.MethodPost, "/api/v1/git/link", scopeGitWrite, strictBody[gitLinkRequest](s.linkFolder), false, false},
			v1Route{http.MethodPut, "/api/v1/workflows/{id}/git", scopeGitWrite, strictBody[gitLinkRequest](s.linkWorkflow), false, false},
			v1Route{http.MethodDelete, "/api/v1/workflows/{id}/git", scopeGitWrite, strictBody[struct{}](s.unlinkWorkflow), false, false},
			v1Route{http.MethodPost, "/api/v1/workflows/{id}/git/sync", scopeGitWrite, strictBody[struct{}](s.syncWorkflowGitLink), false, false},
			v1Route{http.MethodPost, "/api/v1/workflows/{id}/publish", scopeGitWrite, s.v1Publish, false, true},
		)
	}
	return routes
}

// v1TeamRoutes are the Team settings screens, mounted on the same seams the UI's are.
func (s *Server) v1TeamRoutes() []v1Route {
	routes := []v1Route{
		v1Route{http.MethodGet, "/api/v1/usage", scopeTeamRead, s.logUsage, true, false},
	}
	writes := s.Idempotency != nil
	if _, ok := s.teamStore(); ok {
		routes = append(routes,
			v1Route{http.MethodGet, "/api/v1/teams", scopeTeamRead, s.listTeams, true, false},
			v1Route{http.MethodGet, "/api/v1/teams/{id}/members", scopeTeamRead, s.listMembers, true, false},
			v1Route{http.MethodGet, "/api/v1/teams/{id}/members/{userId}/removal", scopeTeamRead, s.getMemberRemoval, true, false},
			v1Route{http.MethodGet, "/api/v1/teams/{id}/waiting-permissions", scopeTeamRead, s.listWaitingPermissions, true, false},
			v1Route{http.MethodGet, "/api/v1/teams/{id}/notifications", scopeTeamRead, s.getNotificationSettings, true, false},
		)
		if writes {
			routes = append(routes,
				v1Route{http.MethodPatch, "/api/v1/teams/{id}", scopeTeamWrite, strictBody[v1NameRequest](s.renameTeam), false, false},
				v1Route{http.MethodPost, "/api/v1/teams/{id}/members", scopeTeamWrite, strictBody[v1MemberRequest](s.addMember), false, false},
				v1Route{http.MethodPatch, "/api/v1/teams/{id}/members/{userId}", scopeTeamWrite, strictBody[v1RoleRequest](s.updateMemberRole), false, false},
				v1Route{http.MethodDelete, "/api/v1/teams/{id}/members/{userId}", scopeTeamWrite, strictBody[removeMemberRequest](s.removeMember), false, false},
				v1Route{http.MethodPost, "/api/v1/teams/{id}/waiting-permissions/hand-over", scopeTeamWrite, strictBody[waitingHandOver](s.handOverWaitingPermission), false, false},
				v1Route{http.MethodPut, "/api/v1/teams/{id}/notifications", scopeTeamWrite, strictBody[notificationSettingsView](s.updateNotificationSettings), false, false},
			)
		}
		if _, ok := s.inviteStore(); ok {
			routes = append(routes, v1Route{http.MethodGet, "/api/v1/teams/{id}/invites", scopeTeamRead, s.listInvites, true, false})
			if writes {
				routes = append(routes,
					v1Route{http.MethodPost, "/api/v1/teams/{id}/invites", scopeTeamWrite, strictBody[v1MemberRequest](s.v1CreateInvite), false, false},
					v1Route{http.MethodDelete, "/api/v1/teams/{id}/invites/{inviteId}", scopeTeamWrite, strictBody[struct{}](s.revokeInvite), false, false},
				)
			}
		}
		if _, ok := s.groupStore(); ok {
			routes = append(routes,
				v1Route{http.MethodGet, "/api/v1/teams/{id}/groups", scopeTeamRead, s.listGroups, true, false},
				v1Route{http.MethodGet, "/api/v1/teams/{id}/groups/{groupId}/members", scopeTeamRead, s.listGroupMembers, true, false},
			)
			if writes {
				routes = append(routes,
					v1Route{http.MethodPost, "/api/v1/teams/{id}/groups", scopeTeamWrite, strictBody[v1GroupRequest](s.createGroup), false, false},
					v1Route{http.MethodPatch, "/api/v1/teams/{id}/groups/{groupId}", scopeTeamWrite, strictBody[v1NameRequest](s.updateGroup), false, false},
					v1Route{http.MethodDelete, "/api/v1/teams/{id}/groups/{groupId}", scopeTeamWrite, strictBody[struct{}](s.deleteGroup), false, false},
					v1Route{http.MethodPost, "/api/v1/teams/{id}/groups/{groupId}/members", scopeTeamWrite, strictBody[v1GroupMemberRequest](s.addGroupMember), false, false},
					v1Route{http.MethodDelete, "/api/v1/teams/{id}/groups/{groupId}/members/{userId}", scopeTeamWrite, strictBody[struct{}](s.removeGroupMember), false, false},
				)
				if _, ok := s.inviteStore(); ok {
					routes = append(routes, v1Route{http.MethodDelete, "/api/v1/teams/{id}/groups/{groupId}/invites/{inviteId}", scopeTeamWrite, strictBody[struct{}](s.removeGroupInvite), false, false})
				}
			}
		}
		if s.ssoRoutesOn() {
			routes = append(routes, v1Route{http.MethodGet, "/api/v1/teams/{id}/sso", scopeTeamRead, s.getSSOConnection, true, false})
			if writes {
				routes = append(routes,
					v1Route{http.MethodPut, "/api/v1/teams/{id}/sso", scopeTeamWrite, strictBody[v1SSORequest](s.putSSOConnection), false, false},
					v1Route{http.MethodPut, "/api/v1/teams/{id}/sso/enforced", scopeTeamWrite, strictBody[v1EnforcedRequest](s.putSSOEnforced), false, false},
					v1Route{http.MethodPut, "/api/v1/teams/{id}/sso/machine-sign-in", scopeTeamWrite, strictBody[v1MachineSignInRequest](s.putSSOMachineSignIn), false, false},
					v1Route{http.MethodDelete, "/api/v1/teams/{id}/sso", scopeTeamWrite, strictBody[struct{}](s.deleteSSOConnection), false, false},
				)
			}
			if _, ok := s.orgStore(); ok {
				routes = append(routes, v1Route{http.MethodGet, "/api/v1/organisation/sso", scopeTeamRead, s.getOrganisationSSO, true, false})
				if writes {
					routes = append(routes,
						v1Route{http.MethodPut, "/api/v1/organisation/sso", scopeTeamWrite, strictBody[v1SSORequest](s.putOrganisationSSO), false, false},
						v1Route{http.MethodPut, "/api/v1/organisation/sso/enforced", scopeTeamWrite, strictBody[v1EnforcedRequest](s.putOrganisationSSOEnforced), false, false},
						v1Route{http.MethodPut, "/api/v1/organisation/sso/machine-sign-in", scopeTeamWrite, strictBody[v1MachineSignInRequest](s.putOrganisationSSOMachineSignIn), false, false},
						v1Route{http.MethodDelete, "/api/v1/organisation/sso", scopeTeamWrite, strictBody[struct{}](s.deleteOrganisationSSO), false, false},
					)
				}
			}
		}
	}
	if s.Authz != nil {
		// One path for every shareable type: /api/v1/{type}/{id}/grants would collide with the other v1 routes.
		routes = append(routes, v1Route{http.MethodGet, "/api/v1/grants/{objType}/{id}", scopeTeamRead, s.listGrants, true, false})
		if writes {
			routes = append(routes,
				v1Route{http.MethodPost, "/api/v1/grants/{objType}/{id}", scopeTeamWrite, strictBody[v1GrantRequest](s.createGrant), false, false},
				v1Route{http.MethodDelete, "/api/v1/grants/{objType}/{id}", scopeTeamWrite, s.v1RevokeGrant, false, false},
			)
		}
		if s.DispatchScopes != nil {
			routes = append(routes,
				v1Route{http.MethodGet, "/api/v1/dispatch-scopes", scopeTeamRead, s.listDispatchScopes, true, false},
				v1Route{http.MethodGet, "/api/v1/dispatch-scoping", scopeTeamRead, s.getDispatchScoping, true, false},
			)
			if writes {
				routes = append(routes,
					v1Route{http.MethodPost, "/api/v1/dispatch-scopes/grants", scopeTeamWrite, strictBody[v1DispatchGrantRequest](s.grantDispatchScope), false, false},
					v1Route{http.MethodDelete, "/api/v1/dispatch-scopes/{scopeId}/grants", scopeTeamWrite, s.v1RevokeDispatchGrant, false, false},
					v1Route{http.MethodDelete, "/api/v1/dispatch-scopes/{scopeId}", scopeTeamWrite, strictBody[struct{}](s.deleteDispatchScope), false, false},
					v1Route{http.MethodPut, "/api/v1/dispatch-scoping", scopeTeamWrite, strictBody[v1ScopingRequest](s.setDispatchScoping), false, false},
					v1Route{http.MethodPost, "/api/v1/dispatch-scopes/ephemeral", scopeTeamWrite, strictBody[v1EphemeralRequest](s.createEphemeralScope), false, false},
					v1Route{http.MethodDelete, "/api/v1/dispatch-scopes/{scopeId}/ephemeral", scopeTeamWrite, strictBody[struct{}](s.deleteEphemeralScope), false, false},
				)
			}
		}
		if s.SASpecs != nil {
			routes = append(routes,
				v1Route{http.MethodGet, "/api/v1/sa-specs", scopeTeamRead, s.listSASpecs, true, false},
				v1Route{http.MethodGet, "/api/v1/sa-approval", scopeTeamRead, s.getSAApproval, true, false},
				v1Route{http.MethodGet, "/api/v1/run-identity-templates", scopeTeamRead, s.listRunIdentityTemplates, true, false},
			)
			if writes {
				routes = append(routes,
					v1Route{http.MethodPost, "/api/v1/sa-specs", scopeTeamWrite, strictBody[saSpecBody](s.createSASpec), false, false},
					v1Route{http.MethodDelete, "/api/v1/sa-specs/{specId}", scopeTeamWrite, strictBody[struct{}](s.deleteSASpec), false, false},
					v1Route{http.MethodPost, "/api/v1/sa-specs/{specId}/{action}", scopeTeamWrite, s.v1DecideSASpec, false, false},
					v1Route{http.MethodPut, "/api/v1/sa-approval", scopeTeamWrite, strictBody[v1AutoApproveRequest](s.setSAApproval), false, false},
				)
			}
		}
	}
	return routes
}

// guarded is the route as it is actually served. Both the mux and the MCP tool
// dispatcher go through here, so a tool call can never miss a gate the HTTP
// route carries.
func (s *Server) guarded(rt v1Route) http.HandlerFunc {
	inner := rt.handler
	// The replay guard exists so a retry cannot dispatch twice; a route that dispatches nothing has nothing to guard.
	if !rt.readOnly {
		inner = s.idempotentUpTo(inner, v1BodyLimit(rt))
	}
	// Outside the replay guard, which reads the body, so a shed call is still refused before a byte of the document is read.
	if rt.compiles {
		inner = boundPublicCompute(inner)
	}
	return s.requireAPIToken(rt, inner)
}

// v1UploadLimit fits one 3 MiB file sent as base64 JSON, which the replay guard reads whole.
const v1UploadLimit = maxHandleUploadBytes*4/3 + multipartOverhead

// v1BodyLimit is maxBody for every route but the one that takes a file.
func v1BodyLimit(rt v1Route) int {
	if rt.method+" "+rt.pattern == "POST /api/v1/workflows/{id}/inputs" {
		return v1UploadLimit
	}
	return maxBody
}

// v1RouteFor returns the route serving method at pattern, or false when this
// server omits it. Both halves matter: one pattern carries a read and a write.
func (s *Server) v1RouteFor(method, pattern string) (v1Route, bool) {
	for _, rt := range s.v1Routes() {
		if rt.method == method && rt.pattern == pattern {
			return rt, true
		}
	}
	return v1Route{}, false
}

// mountTokenAPI registers token management plus the public surface.
func (s *Server) mountTokenAPI(mux *http.ServeMux) {
	if _, ok := s.apiTokenStore(); !ok {
		return
	}
	// Session-authed: a token may never mint another token, so widening the public surface always costs a login.
	mux.HandleFunc("GET /api/tokens", s.requireAuth(s.listAPITokens))
	mux.HandleFunc("GET /api/tokens/usage", s.requireAuth(s.apiTokenUsage))
	// The token screen's calls per token per hour.
	mux.HandleFunc("GET /api/tokens/usage/history", s.requireAuth(s.apiTokenUsageHistory))
	mux.HandleFunc("POST /api/tokens", s.requireAuth(s.requireNotImpersonating(s.createAPIToken)))
	mux.HandleFunc("DELETE /api/tokens/{id}", s.requireAuth(s.requireNotImpersonating(s.revokeAPIToken)))
	// Changing scopes is the same rule: widening a token costs a login, never another token.
	mux.HandleFunc("PATCH /api/tokens/{id}", s.requireAuth(s.requireNotImpersonating(s.updateAPIToken)))

	// Team tokens and trust rules, which Owners and Admins manage.
	mux.HandleFunc("GET /api/tokens/team", s.requireAuth(s.listTeamTokens))
	mux.HandleFunc("POST /api/tokens/team", s.requireAuth(s.requireNotImpersonating(s.createTeamToken)))
	mux.HandleFunc("DELETE /api/tokens/team/{id}", s.requireAuth(s.requireNotImpersonating(s.revokeTeamToken)))
	mux.HandleFunc("PATCH /api/tokens/team/{id}", s.requireAuth(s.requireNotImpersonating(s.updateTeamToken)))
	if _, ok := s.githubTrustStore(); ok {
		mux.HandleFunc("GET /api/tokens/github-trust", s.requireAuth(s.listGitHubTrust))
		mux.HandleFunc("POST /api/tokens/github-trust", s.requireAuth(s.requireNotImpersonating(s.createGitHubTrust)))
		mux.HandleFunc("DELETE /api/tokens/github-trust/{id}", s.requireAuth(s.requireNotImpersonating(s.deleteGitHubTrust)))
		mux.HandleFunc("PATCH /api/tokens/github-trust/{id}", s.requireAuth(s.requireNotImpersonating(s.updateGitHubTrust)))
		// No bearer or cookie here. The GitHub ID token in the body is the credential.
		mux.HandleFunc("POST /api/v1/oidc/github/token", s.exchangeGitHubToken)
	}

	// No bearer token or cookie here. The machine's own assertion is the credential.
	if _, ok := s.apiTokenStore(); ok && s.Connectors != nil {
		mux.HandleFunc("POST /api/v1/machine/token", s.exchangeMachineToken)
	}

	// Each of these answers once with a secret, so they stay in the app.
	mux.HandleFunc("POST /api/v1/tokens", pointToApp(errTokenOverAPI))
	if s.Connectors != nil {
		mux.HandleFunc("POST /api/v1/connectors", pointToApp(errConnectorOverAPI))
	}

	for _, rt := range s.v1Routes() {
		mux.HandleFunc(rt.method+" "+rt.pattern, s.guarded(rt))
	}
	s.mountMCP(mux)
}

// apiTokenIdentity is who a bearer token resolves to, and the owner its reads are scoped to.
type apiTokenIdentity struct {
	token  auth.APIToken
	ctx    context.Context
	userID string
	owner  string
	// refusal is the audit reason when a live token is turned away.
	refusal string
}

// authenticateAPIToken narrows a request to its bearer token, deciding nothing about what may be read.
func (s *Server) authenticateAPIToken(r *http.Request) (apiTokenIdentity, int, error) {
	tokens, ok := s.apiTokenStore()
	if !ok {
		return apiTokenIdentity{}, http.StatusNotFound, errAPITokenDenied
	}
	plaintext := bearerToken(r)
	if plaintext == "" {
		return apiTokenIdentity{}, http.StatusUnauthorized, errUnauthorized
	}
	// Re-read every call, so revocation and expiry bite on the next request.
	tok, err := tokens.APITokenByHash(r.Context(), auth.HashToken(plaintext))
	if failedToAsk(err, auth.ErrAPITokenNotFound) {
		return apiTokenIdentity{}, http.StatusServiceUnavailable, signInUnavailable("api token: reading the token", err)
	}
	if err != nil {
		return apiTokenIdentity{}, http.StatusUnauthorized, errAPITokenDenied
	}
	if tok.TeamOwned() {
		return s.teamTokenIdentity(r, tok)
	}
	u, err := s.Auth.Store.UserByID(r.Context(), tok.UserID)
	if failedToAsk(err, auth.ErrUserNotFound) {
		return apiTokenIdentity{}, http.StatusServiceUnavailable, signInUnavailable("api token: reading the owner", err)
	}
	if err != nil {
		return apiTokenIdentity{}, http.StatusUnauthorized, errAPITokenDenied
	}

	ctx := contextWithAPIToken(contextWithUser(r.Context(), u), tok)
	owner := u.ID
	// A token pinned to a shared team works only while its owner is still a member.
	if s.TeamsEnabled && tok.TeamID != "" {
		if tok.TeamID != u.ID {
			member, err := s.stillMember(r.Context(), tok.TeamID, u.ID)
			if err != nil {
				return apiTokenIdentity{}, http.StatusServiceUnavailable, signInUnavailable("api token: reading the owner's membership", err)
			}
			if !member {
				// Refused, and still attributable, so the identity goes back for the trail.
				return apiTokenIdentity{token: tok, ctx: ctx, userID: u.ID, owner: tok.TeamID, refusal: "owner_left_the_team"}, http.StatusForbidden, errAuthzDenied
			}
		}
		ctx = contextWithActiveTeam(ctx, tok.TeamID)
		owner = tok.TeamID
	}
	return apiTokenIdentity{token: tok, ctx: ctx, userID: u.ID, owner: owner}, 0, nil
}

// requireAPIToken swaps the session cookie for a bearer token, counts the call
// against that token, and puts the token where the audit path can read it.
//
// A write lands in the trail from the handler it delegates to, with its own verb.
// A read that succeeds lands here, one row per call, on the MCP server's calls
// too, since they come through guarded. Reads are kept for 90 days.
func (s *Server) requireAPIToken(rt v1Route, next http.HandlerFunc) http.HandlerFunc {
	// Built once per mount, so the counter's endpoint costs the hot path nothing.
	endpoint := rt.method + " " + rt.pattern
	return func(w http.ResponseWriter, r *http.Request) {
		id, status, err := s.authenticateAPIToken(r)
		if err != nil {
			// An unknown bearer names no token and no team, so an owner-scoped row for it would be read by nobody.
			if id.token.ID != "" {
				s.recordAudit(r.WithContext(id.ctx), id.owner, auditActionAPITokenTeam, store.AuditOutcomeDenied,
					"api_token", id.token.ID, map[string]string{"reason": id.refusal, "teamId": id.token.TeamID})
			}
			// Nothing to charge it to, so a call with a dead or absent token is one the counters cannot see.
			writeError(w, status, err)
			return
		}

		now := time.Now()
		// Every reply below goes through rec, so one deferred count covers the 429, the scope refusal and the handler.
		rec := &statusWriter{ResponseWriter: w}
		w = rec
		defer func() { s.APIUsage.Record(id.token.ID, endpoint, apiUsageOutcome(rec.code()), now) }()

		st, err := s.chargeAPIRate(id.ctx, id.userID, id.owner, now)
		if err != nil {
			// Postgres gone, not the limiter: the handler behind this needs it too.
			log.Printf("api rate limit: charging %s: %v", endpoint, err)
			writeError(w, http.StatusServiceUnavailable, errRateBudgetUnavailable)
			return
		}
		writeRateLimitHeaders(w, st, now)
		if !st.allowed {
			writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
			return
		}

		if !id.token.HasScope(rt.scope) {
			// A refusal this early never reaches authorize(), which is where every other attempt is recorded.
			s.auditScopeRefusal(r.WithContext(id.ctx), id.owner, endpoint, rt.scope)
			writeError(w, http.StatusForbidden, errScopeMissing(id.token, rt.scope))
			return
		}
		if tokens, ok := s.apiTokenStore(); ok && auth.APITokenNeedsTouch(id.token, now) {
			_ = tokens.TouchAPIToken(r.Context(), id.token.TokenHash, now)
		}
		r = r.WithContext(id.ctx)
		next(w, r)
		if rt.readOnly && rec.code() < http.StatusBadRequest {
			s.recordRead(r, id.owner, v1ReadFor(endpoint))
		}
	}
}

// stillMember reports whether userID currently holds a role on teamID, and an error when the store couldn't say.
func (s *Server) stillMember(ctx context.Context, teamID, userID string) (bool, error) {
	ts, ok := s.teamStore()
	if !ok {
		return false, nil
	}
	m, err := ts.GetMembership(ctx, teamID, userID)
	if failedToAsk(err, auth.ErrMemberNotFound) {
		return false, err
	}
	return err == nil && m.Role != authz.RoleNone, nil
}
