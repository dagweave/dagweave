package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

var (
	errRunNotRetryable = errors.New("This run hasn't failed, so there's nothing to retry. Re-run it to start a new run.")
	errRunRejected     = errors.New("This run was rejected. Re-run it to ask for approval again.")
	errRunNotResumable = errors.New("This run isn't running, so there's nothing to resume.")
	// Said in the run view next to the disabled button, and as the refusal when the button is bypassed.
	errConnectorCannotControl = errors.New("This connector is too old to retry or resume runs. Update the connector to turn them on.")
)

// retryRun is POST /api/runs/{id}/retry: `argo retry`. The same Workflow goes on
// from its failed steps, which Argo does by rewriting the Workflow's node status
// and deleting the failed steps' pods. A server-side apply of the spec cannot do
// either, so, unlike stop, this is a command the connector has to understand.
func (s *Server) retryRun(w http.ResponseWriter, r *http.Request) {
	s.commandRun(w, r, auditActionRunRetry, "retry the run", "retry",
		func(run store.Run) error {
			if run.Phase != "FAILED" && run.Phase != "ERROR" {
				return errRunNotRetryable
			}
			return nil
		},
		func(run store.Run) *connectorv1.Command {
			return &connectorv1.Command{Payload: &connectorv1.Command_RetryWorkflow{RetryWorkflow: &connectorv1.RetryWorkflow{
				Target:       &connectorv1.ResourceTarget{Namespace: run.ArgoNamespace, ArgoInstanceId: run.ArgoInstanceID},
				WorkflowName: run.ArgoName,
			}}}
		})
}

// resumeRun is POST /api/runs/{id}/resume: `argo resume`. It clears spec.suspend
// and lets every suspend step that is waiting go, the second of which is a write
// to node status, so it is a command too.
func (s *Server) resumeRun(w http.ResponseWriter, r *http.Request) {
	s.commandRun(w, r, auditActionRunResume, "resume the run", "resume",
		func(run store.Run) error {
			if run.Phase != "PENDING" && run.Phase != "RUNNING" {
				return errRunNotResumable
			}
			return nil
		},
		func(run store.Run) *connectorv1.Command {
			return &connectorv1.Command{Payload: &connectorv1.Command_ResumeWorkflow{ResumeWorkflow: &connectorv1.ResumeWorkflow{
				Target:       &connectorv1.ResourceTarget{Namespace: run.ArgoNamespace, ArgoInstanceId: run.ArgoInstanceID},
				WorkflowName: run.ArgoName,
			}}}
		})
}

// commandRun is the gate stop's handler has, for the actions that are a connector command of their own.
func (s *Server) commandRun(w http.ResponseWriter, r *http.Request, audit, failVerb, noAck string,
	phaseOK func(store.Run) error, build func(store.Run) *connectorv1.Command) {
	run, err := s.runToControl(r)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	if audit == auditActionRunRetry && run.Rejection() != nil {
		writeError(w, http.StatusConflict, errRunRejected)
		return
	}
	var claim store.RunDecision
	if audit == auditActionRunResume {
		if claim, err = s.claimRunDecision(w, r, run, store.RunApproved); err != nil {
			writeClaimErr(w, err)
			return
		}
	}
	if status, err := s.sendRunCommand(run, failVerb, noAck, phaseOK, build); err != nil {
		if status == http.StatusGatewayTimeout {
			s.unconfirmRunDecision(r, run, claim)
			// A retry that was never confirmed may still have landed.
			if audit == auditActionRunRetry {
				s.clearRunStop(run)
			}
		} else {
			s.dropRunDecision(r, run, claim)
		}
		if status == 0 {
			writeDispatchErr(w, err)
		} else {
			writeError(w, status, err)
		}
		return
	}
	details := map[string]string{"workflowId": run.WorkflowID}
	if audit == auditActionRunResume {
		details["steps"] = claim.Steps
	}
	switch audit {
	case auditActionRunRetry:
		s.clearRunStop(run)
	case auditActionRunResume:
		s.setRunSuspended(run, false)
	}
	s.recordAudit(r, s.ownerID(r), audit, store.AuditOutcomeSuccess, "run", run.ID, details)
	w.WriteHeader(http.StatusNoContent)
}

// clearRunStop forgets a stop once the run goes on, as it no longer says anything about how the run ends.
func (s *Server) clearRunStop(run store.Run) {
	if rs, ok := s.Runs.(store.RunStopStore); ok {
		if err := rs.ClearRunStop(run.ID, run.OwnerID); err != nil {
			log.Printf("run %s: forget the stop: %v", run.ID, err)
		}
	}
}

// sendRunCommand sends the command and waits for the connector's ack. A zero status means map the error with writeDispatchErr.
func (s *Server) sendRunCommand(run store.Run, failVerb, noAck string,
	phaseOK func(store.Run) error, build func(store.Run) *connectorv1.Command) (int, error) {
	if err := phaseOK(run); err != nil {
		return http.StatusConflict, err
	}
	if run.ArgoName == "" {
		return http.StatusConflict, errRunNotOnCluster
	}
	if !s.Dispatcher.CanReachConnector(run.ConnectorID) {
		return http.StatusServiceUnavailable, errConnectorOffline
	}
	// An older connector decodes the variant as nothing and reports a dispatch error, so it is never sent one.
	if controls, known := s.Dispatcher.ControlsRuns(run.ConnectorID); known && !controls {
		return http.StatusConflict, errConnectorCannotControl
	}
	cmdID, err := newCommandID()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	cmd := build(run)
	cmd.CommandId = cmdID
	ack, _, err := s.awaitApplyAck(run.ConnectorID, cmdID, cmd)
	if err != nil {
		return 0, err
	}
	if ack == nil {
		return http.StatusGatewayTimeout, fmt.Errorf("The cluster didn't confirm the %s within %s. Check the run again in a minute.", noAck, applyAckTimeout)
	}
	if !ack.GetOk() {
		return http.StatusBadGateway, fmt.Errorf("The cluster wouldn't %s: %s", failVerb, ack.GetError())
	}
	return 0, nil
}

// runControlsReason is why the retry and resume buttons are off for a run's connector, or empty when they are not.
func (s *Server) runControlsReason(connectorID string) string {
	if s.Dispatcher == nil || connectorID == "" {
		return ""
	}
	if controls, known := s.Dispatcher.ControlsRuns(connectorID); known && !controls {
		return errConnectorCannotControl.Error()
	}
	return ""
}
