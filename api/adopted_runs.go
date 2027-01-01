// Who may read a run nobody dispatched. An adopted run belongs to the reporting
// connector's team and to no user: nobody clicked run, so there is no author to
// inherit from and no workflow whose viewers could stand in. Left alone it would
// fall through to the team-wide can_read every other run rolls up to, and a viewer
// seat with no cluster access could read the names, failure messages and logs of
// every namespace on the cluster. So it gets its own gate: team admins and owners,
// plus anyone explicitly granted namespace:dispatch on the reporting connector.
package api

import (
	"net/http"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// adoptedRunConnectors returns the connectors whose adopted runs the caller may
// read. Empty means none, which the store honours by returning no rows rather
// than every row. With RBAC off there is no role or grant to consult and every
// object in the install is already team-wide, so every connector qualifies.
func (s *Server) adoptedRunConnectors(r *http.Request) ([]string, error) {
	if s.Connectors == nil {
		return nil, nil
	}
	conns, err := s.Connectors.ListConnectors(s.ownerID(r))
	if err != nil {
		return nil, err
	}
	all := make([]string, 0, len(conns))
	for _, c := range conns {
		all = append(all, c.ID)
	}
	if s.Authz == nil {
		return all, nil
	}
	admin, err := s.administersClusters(r)
	if err != nil {
		return nil, err
	}
	if admin {
		return all, nil
	}
	out := []string{}
	for _, id := range all {
		ok, err := s.holdsDispatchOnConnector(r, id)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, id)
		}
	}
	return out, nil
}

// maySeeRun is the single-run form of the same decision, for the detail, logs,
// diff and SSE endpoints. A dispatched run passes untouched, so nothing anyone
// could see yesterday is hidden today.
func (s *Server) maySeeRun(r *http.Request, run store.Run) (bool, error) {
	if run.LocalOwnerUserID != "" {
		return maySeeLocalRun(r, run), nil
	}
	if !run.Adopted || s.Authz == nil {
		return true, nil
	}
	admin, err := s.administersClusters(r)
	if err != nil || admin {
		return admin, err
	}
	return s.holdsDispatchOnConnector(r, run.ConnectorID)
}

// requireMaySeeRun is maySeeRun in the shape a handler wants: nil to carry on, or
// an error to hand straight to writeSentinelErr. A refusal reads as ErrNotFound, the
// same 404 a run belonging to another team gets, so neither answer says whether
// the id exists.
func (s *Server) requireMaySeeRun(r *http.Request, run store.Run) error {
	ok, err := s.maySeeRun(r, run)
	if err != nil {
		return err
	}
	if !ok {
		return store.ErrNotFound
	}
	return nil
}

// administersClusters reports whether the caller runs this team's clusters rather
// than just works in them. We ask connector:delete because it is the question the
// model already answers at admin-or-owner and nowhere lower.
func (s *Server) administersClusters(r *http.Request) (bool, error) {
	return s.Authz.Can(r.Context(), authzSubject(r), authz.ActionConnectorDelete, authz.Object{Type: "connector"})
}

// holdsDispatchOnConnector reports whether the caller was explicitly granted this
// connector's namespaces. dispatcher is the one relation in the model no coarse
// role rolls up to, so holding it is always somebody's deliberate act. That is the
// bar we want for reading a cluster dagweave does not run.
func (s *Server) holdsDispatchOnConnector(r *http.Request, connectorID string) (bool, error) {
	if connectorID == "" {
		return false, nil
	}
	return s.Authz.Can(r.Context(), authzSubject(r), authz.ActionNamespaceDispatch,
		authz.Object{Type: "connector", ID: connectorID})
}

// authzSubject reads the caller off the request. An unauthenticated request has no
// user id, which every relation in the model denies.
func authzSubject(r *http.Request) authz.Subject {
	if u, ok := userFromContext(r.Context()); ok {
		return authz.Subject{UserID: u.ID}
	}
	return authz.Subject{}
}

// listAdoptedRuns is GET /api/runs/adopted: the runs on the user's clusters
// that dagweave never started, newest first. It has its own endpoint instead of a
// flag on GET /api/runs because it is a different population answering a different
// question, read by a different set of people.
func (s *Server) listAdoptedRuns(w http.ResponseWriter, r *http.Request) {
	// Authz-only: these ran on the user's own cluster.
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	connectorIDs, err := s.adoptedRunConnectors(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	q := r.URL.Query()
	f, err := runFilterOf(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	f.Archived = "none"
	runs, err := s.Runs.ListAdoptedRuns(s.ownerID(r), viewerID(r), connectorIDs, atoiOr(q.Get("limit"), 0), atoiOr(q.Get("offset"), 0), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// A child of a schedule we deployed is named after its workflow, like any other row.
	names, err := s.workflowNames(s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("adopted runs: the workflow names", err))
		return
	}
	out := make([]runSummary, 0, len(runs))
	for _, run := range runs {
		out = append(out, toRunSummary(run, names[run.WorkflowID]))
	}
	s.fillDeletedNames(r.Context(), s.ownerID(r), out)
	s.fillLocal(r, runs, out)
	writeJSON(w, http.StatusOK, out)
}
