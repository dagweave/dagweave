// Successful reads in the audit trail. Every read on an API token or the MCP
// server writes a row. A signed-in browser writes one for a run's logs and for an
// audit export, and repeats of the same log read inside browserReadFold are
// dropped, because an open log view re-reads every few seconds. Read rows are
// kept for store.AuditReadRetention.

package api

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/dagweave/dagweave/store"
)

const (
	auditActionRunList          = "run.list"
	auditActionRunRead          = "run.read"
	auditActionRunLogsRead      = "run.logs.read"
	auditActionWorkflowList     = "workflow.list"
	auditActionWorkflowRead     = "workflow.read"
	auditActionWorkflowValidate = "workflow.validate"
	auditActionWorkflowRunList  = "workflow.runs.list"
	auditActionWorkflowClusters = "workflow.clusters.list"
	auditActionConnectorList    = "connector.list"
	auditActionTriggerList      = "trigger.list"
	auditActionNodeTypeList     = "nodetype.list"
	auditActionAuditRead        = "audit.read"
	auditActionAuditExport      = "audit.export"
	// A public read nobody named below, so a new route is never silently unrecorded.
	auditActionAPIRead = "api.read"
)

// auditRead is the row one read writes. idParam names the path value holding the object's id.
type auditRead struct {
	action     string
	objectType string
	idParam    string
}

// v1Reads maps each read-only public route to its row.
var v1Reads = map[string]auditRead{
	"GET /api/v1/runs":                                {auditActionRunList, "run", ""},
	"GET /api/v1/runs/{id}":                           {auditActionRunRead, "run", "id"},
	"GET /api/v1/runs/{id}/nodes/{nodeId}/logs":       {auditActionRunLogsRead, "run", "id"},
	"GET /api/v1/workflows":                           {auditActionWorkflowList, "workflow", ""},
	"GET /api/v1/workflows/{id}":                      {auditActionWorkflowRead, "workflow", "id"},
	"GET /api/v1/workflows/{id}/runs":                 {auditActionWorkflowRunList, "workflow", "id"},
	"GET /api/v1/workflows/{id}/clusters":             {auditActionWorkflowClusters, "workflow", "id"},
	"POST /api/v1/workflows/validate":                 {auditActionWorkflowValidate, "", ""},
	"GET /api/v1/connectors":                          {auditActionConnectorList, "", ""},
	"GET /api/v1/triggers":                            {auditActionTriggerList, "", ""},
	"GET /api/v1/node-types":                          {auditActionNodeTypeList, "", ""},
	"GET /api/v1/audit":                               {auditActionAuditRead, "", ""},
	"GET /api/v1/runs/adopted":                        {"run.adopted.list", "", ""},
	"GET /api/v1/runs/{id}/diff":                      {"run.diff.read", "run", "id"},
	"GET /api/v1/workflows/{id}/metrics":              {"workflow.metrics.read", "workflow", "id"},
	"GET /api/v1/metrics":                             {"metrics.read", "", ""},
	"GET /api/v1/metrics/workflows":                   {"metrics.workflows.read", "", ""},
	"GET /api/v1/analysis":                            {"analysis.read", "", ""},
	"GET /api/v1/runs/{id}/artifacts":                 {"run.artifacts.list", "run", "id"},
	"GET /api/v1/runs/{id}/artifacts/content":         {"run.artifacts.read", "run", "id"},
	"GET /api/v1/usage":                               {"team.usage.read", "", ""},
	"GET /api/v1/teams":                               {"team.list", "", ""},
	"GET /api/v1/teams/{id}/members":                  {"team.members.list", "team", "id"},
	"GET /api/v1/teams/{id}/members/{userId}/removal": {"team.member.removal.read", "user", "userId"},
	"GET /api/v1/teams/{id}/waiting-permissions":      {"team.waiting_permissions.read", "team", "id"},
	"GET /api/v1/teams/{id}/notifications":            {"team.notifications.read", "team", "id"},
	"GET /api/v1/teams/{id}/invites":                  {"team.invites.list", "team", "id"},
	"GET /api/v1/teams/{id}/groups":                   {"team.groups.list", "team", "id"},
	"GET /api/v1/teams/{id}/groups/{groupId}/members": {"group.members.list", "group", "groupId"},
	"GET /api/v1/teams/{id}/sso":                      {"team.sso.read", "team", "id"},
	"GET /api/v1/organisation/sso":                    {"organisation.sso.read", "organisation", ""},
	"GET /api/v1/grants/{objType}/{id}":               {"grant.list", "", "id"},
	"GET /api/v1/dispatch-scopes":                     {"dispatchscope.list", "", ""},
	"GET /api/v1/dispatch-scoping":                    {"dispatchscoping.read", "", ""},
	"GET /api/v1/sa-specs":                            {"saspec.list", "", ""},
	"GET /api/v1/sa-approval":                         {"saapproval.read", "", ""},
	"GET /api/v1/run-identity-templates":              {"runidentity.templates.list", "", ""},
	"GET /api/v1/machines":                            {"machine.list", "", ""},
	"GET /api/v1/sources":                             {"source.list", "", ""},
	"GET /api/v1/connectors/{id}/logs":                {"connector.logs.read", "connector", "id"},
	"GET /api/v1/connectors/{id}/health":              {"connector.health.read", "connector", "id"},
	"GET /api/v1/sources/{id}/items":                  {"source.items.list", "source", "id"},
	"GET /api/v1/sources/{id}/items/{itemId}":         {"source.item.read", "source", "id"},
	"GET /api/v1/templates":                           {"template.list", "", ""},
	"GET /api/v1/templates/{name}":                    {"template.read", "template", "name"},
	"GET /api/v1/marketplace/listings":                {"marketplace.list", "", ""},
	"GET /api/v1/marketplace/listings/{name}":         {"marketplace.read", "template", "name"},
	"POST /api/v1/decompile":                          {"workflow.decompile", "", ""},
	"GET /api/v1/ir-schema":                           {"irschema.read", "", ""},
	"GET /api/v1/blueprints":                          {"blueprint.list", "", ""},
	"GET /api/v1/catalog":                             {"catalog.list", "", ""},
	"POST /api/v1/expressions/check":                  {"expression.check", "", ""},
	"POST /api/v1/expressions/evaluate":               {"expression.evaluate", "", ""},
	"GET /api/v1/expressions/vocabulary":              {"expression.vocabulary.read", "", ""},
	"GET /api/v1/schedule-preview":                    {"schedule.preview", "", ""},
	"GET /api/v1/workflows/{id}/triggers":             {"workflow.triggers.list", "workflow", "id"},
	"GET /api/v1/workflows/{id}/deploy-schedule":      {"workflow.schedules.list", "workflow", "id"},
	"GET /api/v1/audit/actions":                       {"audit.actions.read", "", ""},
	"POST /api/v1/cluster/list":                       {"cluster.definitions.list", "", ""},
	"GET /api/v1/git/status":                          {"git.status.read", "", ""},
	"GET /api/v1/git/repos":                           {"git.repos.list", "", ""},
	"GET /api/v1/workflows/{id}/git":                  {"workflow.git.read", "workflow", "id"},
}

func v1ReadFor(endpoint string) auditRead {
	if rd, ok := v1Reads[endpoint]; ok {
		return rd
	}
	return auditRead{action: auditActionAPIRead}
}

// recordRead writes one successful read. The details say which node and which
// filters, never what came back.
func (s *Server) recordRead(r *http.Request, owner string, rd auditRead) {
	details := map[string]string{}
	if node := r.PathValue("nodeId"); node != "" {
		details["nodeId"] = node
	}
	if q := r.URL.RawQuery; q != "" {
		details["query"] = q
	}
	if rd.action == auditActionAPIRead {
		details["path"] = r.URL.Path
	}
	objectID := ""
	if rd.idParam != "" {
		objectID = r.PathValue(rd.idParam)
	}
	var d any
	if len(details) > 0 {
		d = details
	}
	s.recordAuditRow(r, true, owner, rd.action, store.AuditOutcomeSuccess, rd.objectType, objectID, d)
}

// browserReadFold is how long a browser's repeat read of the same object goes unrecorded.
const browserReadFold = 10 * time.Minute

// readFoldMax bounds the fold's memory; past it, stale keys go first and then everything.
const readFoldMax = 10000

// readFold remembers when each person last had a read of one object recorded.
// It is per process, so each app box records its own first read.
type readFold struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// due reports whether key's read should be recorded now, and if so notes that it was.
func (f *readFold) due(key string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.last[key]; ok && now.Sub(t) < browserReadFold {
		return false
	}
	if f.last == nil || len(f.last) >= readFoldMax {
		f.prune(now)
	}
	f.last[key] = now
	return true
}

func (f *readFold) prune(now time.Time) {
	for k, t := range f.last {
		if now.Sub(t) >= browserReadFold {
			delete(f.last, k)
		}
	}
	if f.last == nil || len(f.last) >= readFoldMax {
		f.last = map[string]time.Time{}
	}
}

// sessionLogRead records a signed-in read of a step's logs, once per person,
// step and browserReadFold. A token never comes this way: it reads on /api/v1.
func (s *Server) sessionLogRead(next http.HandlerFunc) http.HandlerFunc {
	rd := auditRead{auditActionRunLogsRead, "run", "id"}
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &statusWriter{ResponseWriter: w}
		next(rec, r)
		if s.Audit == nil || rec.code() >= http.StatusBadRequest {
			return
		}
		actor := ""
		if u, ok := userFromContext(r.Context()); ok {
			actor = u.ID
		}
		owner := s.ownerID(r)
		key := actor + "\x00" + owner + "\x00" + r.PathValue("id") + "\x00" + r.PathValue("nodeId")
		if s.readFold.due(key, time.Now()) {
			s.recordRead(r, owner, rd)
		}
	}
}

// recordSessionRead records a signed-in browser's read of a page that is not a
// change: once per person, owner and action inside browserReadFold, because a pane
// that stays open re-reads on every visit. It is marked as a read, so "Changes
// only" hides it.
func (s *Server) recordSessionRead(r *http.Request, owner, action, objectType string, details any) {
	actor := ""
	if u, ok := userFromContext(r.Context()); ok {
		actor = u.ID
	}
	if s.readFold.due(actor+"\x00"+owner+"\x00"+action, time.Now()) {
		s.recordAuditRow(r, true, owner, action, store.AuditOutcomeSuccess, objectType, "", details)
	}
}

// auditReadSweepInterval is how often read rows past retention are deleted.
const auditReadSweepInterval = time.Hour

// RunAuditReadSweep deletes read rows past retention, hourly, until ctx ends.
func (s *Server) RunAuditReadSweep(ctx context.Context) {
	t := time.NewTicker(auditReadSweepInterval)
	defer t.Stop()
	for {
		n, err := s.Audit.PruneAuditReads(ctx)
		if err != nil {
			log.Printf("audit: prune reads: %v", err)
		} else if n > 0 {
			log.Printf("audit: pruned %d read rows past retention", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
