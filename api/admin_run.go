package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// endedByOperatorMessage is what an ended run says about itself afterwards. It
// names the operator: dagweave never saw the Workflow go, and the reason for
// reaching in is the person's.
const endedByOperatorMessage = "an operator ended this run because the cluster had stopped reporting on it"

// errRunAlreadyEnded and errRunStillQueued are the two runs this refuses, both 409.
var (
	errRunAlreadyEnded = errors.New("this run has already finished")
	errRunStillQueued  = errors.New("this run is still queued. Cancel it instead")
)

// endRunResponse is the run and the phase it now holds.
type endRunResponse struct {
	RunID string `json:"runId"`
	Phase string `json:"phase"`
}

// endRunAudit is the audit detail: the phase displaced, so the row says what was
// ended as well as that something was.
type endRunAudit struct {
	OldPhase   string `json:"oldPhase"`
	WorkflowID string `json:"workflowId"`
}

// endRunOverride ends one dispatched run by hand. A run whose Workflow the cluster
// has deleted has nothing that can finish it: not the reaper, which spares acked
// runs and whose second bound only covers PENDING runs; not cancel, which only
// reaches a run still queued; and not the connector, whose object is gone.
// Mounted under requireSuperadmin and audited. The team is in the path, not
// resolved from the run, so the read stays the owner-scoped GetRun every other run
// handler uses: an operator says which team they mean, and a run id that is not
// that team's is a 404.
//
// The write goes through UpdateRunStatus, so it is the same transition a connector
// report makes: JustFailed fires the failure notifier once, JustTerminal posts the
// check run, and a connector that does report later still overturns it.
func (s *Server) endRunOverride(w http.ResponseWriter, r *http.Request) {
	admin, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	teamID, runID := r.PathValue("id"), r.PathValue("runId")

	run, err := s.Runs.GetRun(runID, teamID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if isTerminalRunPhase(run.Phase) {
		writeError(w, http.StatusConflict, errRunAlreadyEnded)
		return
	}
	// A queued run holds no command id, which is the key the patch below matches on.
	if strings.EqualFold(run.Phase, store.PhaseQueued) {
		writeError(w, http.StatusConflict, errRunStillQueued)
		return
	}

	updated, err := s.writeRunEnded(run, endedByOperatorMessage)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}

	s.auditEvent(r, teamID, admin.ID, admin.Email, auditActionAdminRunEnd,
		store.AuditOutcomeSuccess, "run", runID, endRunAudit{
			OldPhase:   run.Phase,
			WorkflowID: run.WorkflowID,
		})

	writeJSON(w, http.StatusOK, endRunResponse{RunID: runID, Phase: updated.Phase})
}

// writeRunEnded writes FAILED onto a dispatched run and fires what any ending fires.
func (s *Server) writeRunEnded(run store.Run, message string) (store.Run, error) {
	now := time.Now()
	updated, err := s.Runs.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID:     run.OwnerID,
		ConnectorID: run.ConnectorID,
		CommandID:   run.CommandID,
		Phase:       "FAILED",
		Message:     message,
		FinishedAt:  &now,
	})
	if err != nil {
		return updated, err
	}
	if s.Events != nil {
		s.Events.PublishRun(s.Runs, updated)
	}
	if updated.JustFailed && s.RunFailures != nil {
		s.RunFailures.NotifyRunFailed(context.Background(), updated)
	}
	// Spelled as the queue and connector paths spell it, so the commit is owed one answer.
	if (updated.JustTerminal || updated.JustOverturned) && s.RunChecks != nil {
		s.RunChecks.ReportRunCheck(context.Background(), updated)
	}
	return updated, nil
}

// endedByOwnerMessage is what a run the owner cleared says about itself.
const endedByOwnerMessage = "the owner ended this run by deleting its Workflow from the cluster"

var errEndAdopted = errors.New("Dagweave didn't start this run, so it won't delete its Workflow. Remove it on its cluster instead.")

// endOwnRun is POST /api/runs/{id}/end: the run owner's way to clear a run the
// cluster stopped reporting on. It asks the connector to delete the Workflow and
// ends the row only once the connector says it is deleted or already gone, so a
// live run really stops and the concurrency cap is not given away.
func (s *Server) endOwnRun(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	runID := r.PathValue("id")

	run, err := s.Runs.GetRun(runID, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionConnectorDelete, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		s.refuseUnread(r, authz.ActionConnectorDelete, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if run.Adopted {
		writeError(w, http.StatusConflict, errEndAdopted)
		return
	}
	// The bar administersClusters uses: deleting a Workflow is an admin's call.
	_, obj, err := store.OwnedConnector(s.Connectors, run.ConnectorID, owner)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionConnectorDelete, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if isTerminalRunPhase(run.Phase) {
		writeError(w, http.StatusConflict, errRunAlreadyEnded)
		return
	}
	if strings.EqualFold(run.Phase, store.PhaseQueued) {
		writeError(w, http.StatusConflict, errRunStillQueued)
		return
	}
	if run.ArgoName == "" {
		writeError(w, http.StatusConflict, errRunNotOnCluster)
		return
	}
	// Queued for later is worse than refused: the row must not end before the Workflow does.
	if !s.Dispatcher.CanReachConnector(run.ConnectorID) {
		writeError(w, http.StatusServiceUnavailable, errConnectorOffline)
		return
	}
	cmdID, err := newCommandID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	manifest := fmt.Appendf(nil, "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: %q\n  namespace: %q\n", run.ArgoName, run.ArgoNamespace)
	ack, _, err := s.awaitApplyAck(run.ConnectorID, cmdID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_DeleteResource{
			DeleteResource: &connectorv1.DeleteResource{
				Target:       &connectorv1.ResourceTarget{Namespace: run.ArgoNamespace, ArgoInstanceId: run.ArgoInstanceID},
				ManifestYaml: manifest,
			},
		},
	})
	switch {
	case err != nil:
		writeDispatchErr(w, err)
		return
	case ack == nil:
		writeError(w, http.StatusGatewayTimeout, fmt.Errorf("The cluster didn't confirm the delete within %s. The run is unchanged, so try again in a minute.", applyAckTimeout))
		return
	case !ack.GetOk():
		writeError(w, http.StatusBadGateway, fmt.Errorf("The cluster wouldn't delete the Workflow: %s", ack.GetError()))
		return
	}

	updated, err := s.writeRunEnded(run, endedByOwnerMessage)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionRunEnd, store.AuditOutcomeSuccess, "run", runID,
		endRunAudit{OldPhase: run.Phase, WorkflowID: run.WorkflowID})
	writeJSON(w, http.StatusOK, endRunResponse{RunID: runID, Phase: updated.Phase})
}
