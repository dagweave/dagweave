// A run on somebody's own machine, reported by a kind=local connector, is theirs
// alone until they share it with the team. Nobody else sees it, admins included,
// and it is never metered. The store decides the lists and the counts off
// runs.local_owner_user_id and runs.shared_at; this file is the single-run gate,
// the labels a row carries, and the share action.
package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

var (
	errShareNotLocal = errors.New("you can only share a run you started locally. Runs on your team's clusters are already visible to the team")
	errShareNotYours = errors.New("only the person whose machine ran this can change who sees it")
)

// runLocal is what a row says about the machine it ran on. Absent on a cluster run.
type runLocal struct {
	// Machine is the connector's name, or empty once the machine has been removed.
	Machine  string     `json:"machine"`
	Mine     bool       `json:"mine"`
	SharedAt *time.Time `json:"sharedAt,omitempty"`
}

// viewerID is the signed-in user, or empty, which owns no machine.
func viewerID(r *http.Request) string {
	if u, ok := userFromContext(r.Context()); ok {
		return u.ID
	}
	return ""
}

// maySeeLocalRun is maySeeRun's answer for a machine's run: its owner, or anyone once shared.
func maySeeLocalRun(r *http.Request, run store.Run) bool {
	return run.SharedAt != nil || (viewerID(r) != "" && run.LocalOwnerUserID == viewerID(r))
}

func localView(r *http.Request, run store.Run, machine string) *runLocal {
	if run.LocalOwnerUserID == "" {
		return nil
	}
	return &runLocal{Machine: machine, Mine: run.LocalOwnerUserID == viewerID(r), SharedAt: run.SharedAt}
}

// fillLocal names the machine each local run on a page came from, reading each machine once.
func (s *Server) fillLocal(r *http.Request, runs []store.Run, rows []runSummary) {
	names := map[string]string{}
	for i, run := range runs {
		if run.LocalOwnerUserID == "" {
			continue
		}
		name, seen := names[run.ConnectorID]
		if !seen && s.Connectors != nil {
			if c, err := s.Connectors.GetConnectorByID(run.ConnectorID); err == nil {
				name = c.Name
			}
			names[run.ConnectorID] = name
		}
		rows[i].Local = localView(r, run, name)
	}
}

// shareRun is POST /api/runs/{id}/share and unshareRun is DELETE on the same path.
func (s *Server) shareRun(w http.ResponseWriter, r *http.Request)   { s.setRunShared(w, r, true) }
func (s *Server) unshareRun(w http.ResponseWriter, r *http.Request) { s.setRunShared(w, r, false) }

func (s *Server) setRunShared(w http.ResponseWriter, r *http.Request, share bool) {
	owner := s.ownerID(r)
	act := authz.Action("run:unshare")
	if share {
		act = "run:share"
	}
	run, obj, err := store.OwnedRun(s.Runs, r.PathValue("id"), owner)
	if err != nil {
		s.refuseUnread(r, act, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionRunRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		s.refuseUnread(r, act, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if run.LocalOwnerUserID == "" {
		writeError(w, http.StatusConflict, errShareNotLocal)
		return
	}
	if run.LocalOwnerUserID != viewerID(r) {
		writeError(w, http.StatusForbidden, errShareNotYours)
		return
	}

	var at *time.Time
	action := auditActionRunUnshare
	if share {
		// Sharing twice keeps the first time, which is when the team could first see it.
		at = run.SharedAt
		if at == nil {
			now := time.Now().UTC()
			at = &now
		}
		action = auditActionRunShare
	}
	updated, err := s.Runs.ShareRun(run.ID, owner, viewerID(r), at)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, owner, action, store.AuditOutcomeSuccess, "run", run.ID,
		map[string]string{"connectorId": run.ConnectorID})

	machine := ""
	if s.Connectors != nil {
		if c, err := s.Connectors.GetConnectorByID(run.ConnectorID); err == nil {
			machine = c.Name
		}
	}
	writeJSON(w, http.StatusOK, localView(r, updated, machine))
}
