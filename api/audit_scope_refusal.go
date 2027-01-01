package api

// What a write refused for its token's scope was trying to do, so the trail names that and not the token.

import (
	"net/http"

	"github.com/dagweave/dagweave/store"
)

// v1Writes maps each public route that writes to the row a refusal on it leaves; v1Reads covers the rest.
var v1Writes = map[string]auditRead{
	"POST /api/v1/workflows/{id}/run":                               {auditActionWorkflowRun, "workflow", "id"},
	"POST /api/v1/runs/{id}/rerun":                                  {auditActionWorkflowRun, "run", "id"},
	"POST /api/v1/runs/{id}/stop":                                   {auditActionRunStop, "run", "id"},
	"POST /api/v1/runs/{id}/terminate":                              {auditActionRunTerminate, "run", "id"},
	"POST /api/v1/runs/{id}/suspend":                                {auditActionRunSuspend, "run", "id"},
	"POST /api/v1/runs/{id}/retry":                                  {auditActionRunRetry, "run", "id"},
	"POST /api/v1/runs/{id}/resume":                                 {auditActionRunResume, "run", "id"},
	"POST /api/v1/runs/{id}/cancel":                                 {auditActionRunCancel, "run", "id"},
	"POST /api/v1/triggers/{id}/fire":                               {auditActionTriggerFire, "trigger", "id"},
	"POST /api/v1/runs/{id}/share":                                  {auditActionRunShare, "run", "id"},
	"DELETE /api/v1/runs/{id}/share":                                {auditActionRunUnshare, "run", "id"},
	"POST /api/v1/workflows/{id}/inputs":                            {auditActionRunArtifactUpload, "workflow", "id"},
	"DELETE /api/v1/connectors/{id}":                                {auditActionConnectorDelete, "connector", "id"},
	"DELETE /api/v1/machines/{id}":                                  {auditActionMachineRevoke, "machine", "id"},
	"POST /api/v1/sources":                                          {auditActionSourceCreate, "source", ""},
	"DELETE /api/v1/sources/{id}":                                   {auditActionSourceDelete, "source", "id"},
	"POST /api/v1/triggers":                                         {auditActionTriggerCreate, "trigger", ""},
	"PUT /api/v1/triggers/{id}":                                     {auditActionTriggerUpdate, "trigger", "id"},
	"DELETE /api/v1/triggers/{id}":                                  {auditActionTriggerDelete, "trigger", "id"},
	"POST /api/v1/workflows":                                        {auditActionWorkflowCreate, "workflow", ""},
	"PUT /api/v1/workflows/{id}":                                    {auditActionWorkflowUpdate, "workflow", "id"},
	"PUT /api/v1/workflows/{id}/labels":                             {auditActionWorkflowLabels, "workflow", "id"},
	"DELETE /api/v1/workflows/{id}":                                 {auditActionWorkflowDelete, "workflow", "id"},
	"POST /api/v1/workflows/{id}/duplicate":                         {auditActionWorkflowCreate, "workflow", "id"},
	"POST /api/v1/workflows/{id}/upgrade":                           {auditActionWorkflowUpgrade, "workflow", "id"},
	"POST /api/v1/workflows/{id}/resources":                         {auditActionWorkflowRightsize, "workflow", "id"},
	"POST /api/v1/workflows/{id}/deploy-schedule":                   {"workflow.schedule.deploy", "workflow", "id"},
	"DELETE /api/v1/workflows/{id}/deploy-schedule":                 {"workflow.schedule.remove", "workflow", "id"},
	"POST /api/v1/import/bulk":                                      {auditActionWorkflowCreate, "workflow", ""},
	"POST /api/v1/git/import":                                       {auditActionWorkflowCreate, "workflow", ""},
	"POST /api/v1/cluster/import":                                   {auditActionWorkflowCreate, "workflow", ""},
	"POST /api/v1/templates/publish":                                {"template.publish", "template", ""},
	"PUT /api/v1/templates/{name}/published":                        {"template.publish", "template", "name"},
	"POST /api/v1/marketplace/install":                              {auditActionMarketplaceInstall, "template", ""},
	"POST /api/v1/workflows/{id}/decompose":                         {"workflow.decompose", "workflow", "id"},
	"POST /api/v1/git/link":                                         {"git.link", "", ""},
	"PUT /api/v1/workflows/{id}/git":                                {"git.link", "workflow", "id"},
	"DELETE /api/v1/workflows/{id}/git":                             {"git.unlink", "workflow", "id"},
	"POST /api/v1/workflows/{id}/git/sync":                          {"git.sync", "workflow", "id"},
	"POST /api/v1/workflows/{id}/publish":                           {auditActionWorkflowPublish, "workflow", "id"},
	"PATCH /api/v1/teams/{id}":                                      {auditActionTeamRename, "team", "id"},
	"POST /api/v1/teams/{id}/members":                               {auditActionTeamMemberAdd, "team", "id"},
	"PATCH /api/v1/teams/{id}/members/{userId}":                     {auditActionTeamMemberRole, "user", "userId"},
	"DELETE /api/v1/teams/{id}/members/{userId}":                    {auditActionTeamMemberRemove, "user", "userId"},
	"POST /api/v1/teams/{id}/waiting-permissions/hand-over":         {auditActionScopeGrant, "", ""},
	"PUT /api/v1/teams/{id}/notifications":                          {auditActionTeamNotifyUpdate, "team", "id"},
	"POST /api/v1/teams/{id}/invites":                               {auditActionTeamInvite, "team", "id"},
	"DELETE /api/v1/teams/{id}/invites/{inviteId}":                  {"team.invite.revoke", "team", "id"},
	"POST /api/v1/teams/{id}/groups":                                {auditActionGroupCreate, "group", ""},
	"PATCH /api/v1/teams/{id}/groups/{groupId}":                     {auditActionGroupUpdate, "group", "groupId"},
	"DELETE /api/v1/teams/{id}/groups/{groupId}":                    {auditActionGroupDelete, "group", "groupId"},
	"POST /api/v1/teams/{id}/groups/{groupId}/members":              {auditActionGroupMemberAdd, "group", "groupId"},
	"DELETE /api/v1/teams/{id}/groups/{groupId}/members/{userId}":   {auditActionGroupMemberRemove, "group", "groupId"},
	"DELETE /api/v1/teams/{id}/groups/{groupId}/invites/{inviteId}": {auditActionGroupMemberRemove, "group", "groupId"},
	"PUT /api/v1/teams/{id}/sso":                                    {"team.sso.update", "team", "id"},
	"PUT /api/v1/teams/{id}/sso/enforced":                           {"team.sso.enforce", "team", "id"},
	"PUT /api/v1/teams/{id}/sso/machine-sign-in":                    {auditActionSSOMachineLimit, "team", "id"},
	"DELETE /api/v1/teams/{id}/sso":                                 {auditActionSSORemove, "team", "id"},
	"PUT /api/v1/organisation/sso":                                  {auditActionOrganisationSSOUpdate, "organisation", ""},
	"PUT /api/v1/organisation/sso/enforced":                         {auditActionOrganisationSSOEnforce, "organisation", ""},
	"PUT /api/v1/organisation/sso/machine-sign-in":                  {auditActionOrganisationSSOMachineLimit, "organisation", ""},
	"DELETE /api/v1/organisation/sso":                               {auditActionOrganisationSSORemove, "organisation", ""},
	"POST /api/v1/grants/{objType}/{id}":                            {auditActionGrantCreate, "", "id"},
	"DELETE /api/v1/grants/{objType}/{id}":                          {auditActionGrantRevoke, "", "id"},
	"POST /api/v1/dispatch-scopes/grants":                           {auditActionScopeGrant, "", ""},
	"DELETE /api/v1/dispatch-scopes/{scopeId}/grants":               {auditActionScopeRevoke, "", ""},
	"DELETE /api/v1/dispatch-scopes/{scopeId}":                      {auditActionScopeDelete, "", ""},
	"PUT /api/v1/dispatch-scoping":                                  {auditActionScopeMode, "", ""},
	"POST /api/v1/dispatch-scopes/ephemeral":                        {auditActionScopeGrant, "", ""},
	"DELETE /api/v1/dispatch-scopes/{scopeId}/ephemeral":            {auditActionScopeDelete, "", ""},
	"POST /api/v1/sa-specs":                                         {auditActionSASpecCreate, "saspec", ""},
	"DELETE /api/v1/sa-specs/{specId}":                              {auditActionSASpecDelete, "saspec", "specId"},
	"POST /api/v1/sa-specs/{specId}/{action}":                       {"saspec.decide", "saspec", "specId"},
	"PUT /api/v1/sa-approval":                                       {auditActionSASpecMode, "", ""},
}

// auditScopeRefusal records a call turned away for a scope its token lacks, as the thing it tried.
func (s *Server) auditScopeRefusal(r *http.Request, owner, endpoint, scope string) {
	rd, ok := v1Writes[endpoint]
	if !ok {
		if rd, ok = v1Reads[endpoint]; !ok {
			rd = auditRead{action: auditActionAPITokenScope}
		}
	}
	objectType, objectID := rd.objectType, ""
	if rd.idParam != "" {
		objectID = r.PathValue(rd.idParam)
	}
	if t := r.PathValue("objType"); t != "" {
		objectType = t
	}
	details := map[string]string{"reason": "token lacks the scope " + scope, "scope": scope, "path": r.URL.Path}
	if objectType == "group" {
		details = s.withGroupName(r.Context(), owner, objectID, details)
	}
	s.recordAudit(r, owner, rd.action, store.AuditOutcomeDenied, objectType, objectID, details)
}
