package api

import (
	"log"
	"net/http"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// A tree this deep or this wide is a runaway, not a workflow of workflows.
const (
	maxTreeDepth = 8
	maxTreeRuns  = 200
)

// runTree is GET /api/runs/{id}/tree: every run in the same parent and child tree
// as this one, flat, each row naming its parent. A run the caller may not see is
// left out and the walk does not pass through it.
func (s *Server) runTree(w http.ResponseWriter, r *http.Request) {
	run, obj, err := store.OwnedRun(s.Runs, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionRunRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		writeSentinelErr(w, err)
		return
	}
	owner := s.ownerID(r)
	root := run
	for i := 0; i < maxTreeDepth && root.ParentRunID != ""; i++ {
		parent, err := s.Runs.GetRun(root.ParentRunID, owner)
		if err != nil || !s.mayList(r, parent) {
			break
		}
		root = parent
	}
	runs := []store.Run{root}
	for i, depth := 0, map[string]int{root.ID: 0}; i < len(runs) && len(runs) < maxTreeRuns; i++ {
		if depth[runs[i].ID] >= maxTreeDepth {
			continue
		}
		kids, err := s.Runs.ListChildRuns(owner, viewerID(r), runs[i].ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, k := range kids {
			if _, seen := depth[k.ID]; seen || !s.mayList(r, k) || len(runs) >= maxTreeRuns {
				continue
			}
			depth[k.ID] = depth[runs[i].ID] + 1
			runs = append(runs, k)
		}
	}
	names, err := s.workflowNames(owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("run tree: the workflow names", err))
		return
	}
	out := make([]runSummary, 0, len(runs))
	for _, tr := range runs {
		out = append(out, toRunSummary(tr, names[tr.WorkflowID]))
	}
	s.fillDeletedNames(r.Context(), owner, out)
	writeJSON(w, http.StatusOK, map[string]any{"rootId": root.ID, "runs": out})
}

func (s *Server) mayList(r *http.Request, run store.Run) bool {
	ok, err := s.maySeeRun(r, run)
	return err == nil && ok
}

// linkParentRun makes run a child of the run for the Workflow that owns it in
// Argo, once, and returns run as it now stands. A failure is logged and left: the
// next report tries again.
func linkParentRun(runs store.RunStore, run store.Run, u store.RunStatusUpdate) store.Run {
	if u.ParentArgoUID == "" || run.ParentRunID != "" {
		return run
	}
	if err := runs.LinkRunParentByArgoUID(run.ID, run.OwnerID, u.ConnectorID, u.ParentArgoUID); err != nil {
		log.Printf("link run %s to the run of workflow %s: %v", run.ID, u.ParentArgoUID, err)
		return run
	}
	if linked, err := runs.GetRun(run.ID, run.OwnerID); err == nil {
		run.ParentRunID = linked.ParentRunID
	}
	return run
}
