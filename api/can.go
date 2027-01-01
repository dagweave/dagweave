package api

import (
	"net/http"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// canView is what the web may offer a caller, so it never copies the role table.
// Every flag comes from authz.RoleAllows, which is what both checkers read.
type canView struct {
	Create bool `json:"create"`
	Write  bool `json:"write"`
	Run    bool `json:"run"`
	Delete bool `json:"delete"`
	Manage bool `json:"manage"`
}

func canFor(role authz.Role) canView {
	return canView{
		Create: authz.RoleAllows(role, authz.ActionWorkflowCreate),
		Write:  authz.RoleAllows(role, authz.ActionWorkflowWrite),
		Run:    authz.RoleAllows(role, authz.ActionWorkflowRun),
		Delete: authz.RoleAllows(role, authz.ActionWorkflowDelete),
		Manage: authz.RoleAllows(role, authz.ActionMemberManage),
	}
}

// callerRole is the caller's role in the team the request is scoped to. ok is false
// when there is nobody to hold a role (auth off), where nothing is gated.
func (s *Server) callerRole(r *http.Request) (authz.Role, bool) {
	u, signedIn := userFromContext(r.Context())
	if !signedIn {
		return authz.RoleNone, false
	}
	ts, hasTeams := s.teamStore()
	if !hasTeams {
		//failopen:allow callerRole open=false 0326-the-error-that-became-an-answer.md -- teams off means the caller owns their own scope, so there is no role to gate; the server still decides every write
		return authz.RoleNone, false
	}
	m, err := ts.GetMembership(r.Context(), s.ownerID(r), u.ID)
	if err != nil {
		//failopen:allow callerRole open=true 0326-the-error-that-became-an-answer.md -- a roster fault is answered as RoleNone, gated, so the caller is shown view only and the server still decides every write
		return authz.RoleNone, true
	}
	return m.Role, true
}

// rowCan answers one flag for one object: the team role when it holds, else a
// per-object grant, which only exists when a Checker is wired.
func (s *Server) rowCan(r *http.Request, roleHolds bool, act authz.Action, obj authz.Object) bool {
	if roleHolds {
		return true
	}
	return s.Authz != nil && canQuietly(r, s.Authz, act, obj)
}

// tokenAllows reports whether the request's API token carries scope. A browser session has no token.
func tokenAllows(r *http.Request, scope string) bool {
	tok, ok := apiTokenFromContext(r.Context())
	return !ok || tok.HasScope(scope)
}

// canRunWorkflows reports, per workflow id, whether the caller may run it.
type runCan struct {
	s      *Server
	r      *http.Request
	role   bool
	gated  bool
	byWork map[string]bool
}

func (s *Server) newRunCan(r *http.Request) *runCan {
	role, gated := s.callerRole(r)
	return &runCan{s: s, r: r, gated: gated, role: authz.RoleAllows(role, authz.ActionWorkflowRun), byWork: map[string]bool{}}
}

func (c *runCan) workflow(obj authz.Object) bool {
	if !tokenAllows(c.r, scopeRunsWrite) {
		return false
	}
	if !c.gated || c.role {
		return true
	}
	if v, ok := c.byWork[obj.ID]; ok {
		return v
	}
	v := c.s.rowCan(c.r, false, authz.ActionWorkflowRun, obj)
	c.byWork[obj.ID] = v
	return v
}

// fillCanRun sets each list row's canRun, asking once per distinct workflow.
func (s *Server) fillCanRun(r *http.Request, runs []store.Run, out []runSummary) {
	rc := s.newRunCan(r)
	for i := range runs {
		out[i].CanRun = rc.workflow(runs[i].WorkflowObject())
	}
}

// markCan fills each workflow row's own flags. A row the role already covers is
// not asked about, so the common case costs nothing.
func (s *Server) markCan(r *http.Request, list []store.Summary) {
	role, gated := s.callerRole(r)
	cv := canFor(role)
	owner := s.ownerID(r)
	for i := range list {
		c := &store.SummaryCan{Write: cv.Write, Run: cv.Run, Delete: cv.Delete}
		if !gated {
			c = &store.SummaryCan{Write: true, Run: true, Delete: true}
		} else if (!cv.Write || !cv.Run || !cv.Delete) && s.Authz != nil {
			if _, obj, err := store.OwnedWorkflow(s.Store, list[i].ID, owner); err == nil {
				c.Write = s.rowCan(r, cv.Write, authz.ActionWorkflowWrite, obj)
				c.Run = s.rowCan(r, cv.Run, authz.ActionWorkflowRun, obj)
				c.Delete = s.rowCan(r, cv.Delete, authz.ActionWorkflowDelete, obj)
			}
		}
		c.Write = c.Write && tokenAllows(r, scopeWorkflowsWrite)
		c.Run = c.Run && tokenAllows(r, scopeRunsWrite)
		c.Delete = c.Delete && tokenAllows(r, scopeWorkflowsDelete)
		list[i].Can = c
	}
}
