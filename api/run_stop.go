package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"sigs.k8s.io/yaml"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

var (
	errRunNotStoppable = errors.New("This run isn't running, so there's nothing to stop.")
	errRunNotOnCluster = errors.New("This run hasn't reached its cluster. Try again in a moment.")
	errRunStopping     = errors.New("This run is already stopping, so it can't be suspended.")
	errControlAdopted  = errors.New("Dagweave didn't start this run, so it can't act on it. Use its cluster instead.")

	errRunNotTerminable  = errors.New("This run isn't running, so there's nothing to terminate.")
	errRunNotSuspendable = errors.New("This run isn't running, so there's nothing to suspend.")
)

// runControl is one of the actions that flip a field in a running Workflow's
// spec: what to write, what the person sees if it is refused, what the trail
// calls it.
type runControl struct {
	spec     map[string]any
	audit    string
	notLive  error
	failVerb string
	noAck    string
	// refuse, when set, says why this run may not take the action even though it is live.
	refuse func(s *Server, owner string, run store.Run) error
	// marksStopping records that the run is now stopping, once the cluster has taken the action.
	marksStopping bool
}

var (
	stopControl = runControl{
		spec: map[string]any{"shutdown": "Stop"}, audit: auditActionRunStop, notLive: errRunNotStoppable,
		failVerb: "stop the run", noAck: "stop", marksStopping: true,
	}
	terminateControl = runControl{
		spec: map[string]any{"shutdown": "Terminate"}, audit: auditActionRunTerminate, notLive: errRunNotTerminable,
		failVerb: "terminate the run", noAck: "termination", marksStopping: true,
	}
	suspendControl = runControl{
		spec: map[string]any{"suspend": true}, audit: auditActionRunSuspend, notLive: errRunNotSuspendable,
		failVerb: "suspend the run", noAck: "suspend",
		refuse: func(s *Server, owner string, run store.Run) error { return s.refuseSuspendOfStopping(owner, run) },
	}
)

// stopRun is POST /api/runs/{id}/stop: ask the cluster to stop a run that is
// already there. It is what `argo stop` does, setting spec.shutdown to Stop on
// the Workflow, so exit handlers still run and Argo marks the run Failed. The
// verdict comes back on the ordinary status channel like any other ending.
//
// No command exists for this, and none is needed: ApplyWorkflowTemplate is a
// server-side apply of any Argo kind the connector allows, Workflow included,
// and a manifest naming only spec.shutdown leaves every other field alone.
// Same gate as starting or cancelling the run.
func (s *Server) stopRun(w http.ResponseWriter, r *http.Request) { s.controlRun(w, r, stopControl) }

// terminateRun is POST /api/runs/{id}/terminate: `argo terminate`, spec.shutdown
// set to Terminate, which ends the run at once without running its exit handlers.
func (s *Server) terminateRun(w http.ResponseWriter, r *http.Request) {
	s.controlRun(w, r, terminateControl)
}

// suspendRun is POST /api/runs/{id}/suspend: `argo suspend`, spec.suspend set to
// true, so the controller starts no further steps until the run is resumed.
func (s *Server) suspendRun(w http.ResponseWriter, r *http.Request) {
	s.controlRun(w, r, suspendControl)
}

// controlRun is the one gate every spec-patching action on a run goes through.
func (s *Server) controlRun(w http.ResponseWriter, r *http.Request, c runControl) {
	run, err := s.runToControl(r)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	if c.refuse != nil {
		if err := c.refuse(s, s.ownerID(r), run); err != nil {
			if errors.Is(err, errRunStopping) {
				writeError(w, http.StatusConflict, err)
			} else {
				writeError(w, http.StatusInternalServerError, err)
			}
			return
		}
	}
	status, err := s.sendSpecPatch(run, c)
	// An ack that never came may still have landed, so it counts as asked.
	if c.marksStopping && (err == nil || status == http.StatusGatewayTimeout) {
		if rs, ok := s.Runs.(store.RunStopStore); ok {
			if merr := rs.MarkRunStopRequested(run.ID, s.ownerID(r)); merr != nil {
				log.Printf("run %s: remember the stop: %v", run.ID, merr)
			}
		}
	}
	if err != nil {
		if status == 0 {
			writeDispatchErr(w, err)
		} else {
			writeError(w, status, err)
		}
		return
	}
	s.recordAudit(r, s.ownerID(r), c.audit, store.AuditOutcomeSuccess, "run", run.ID,
		map[string]string{"workflowId": run.WorkflowID})
	w.WriteHeader(http.StatusNoContent)
}

// refusal is a refusal runToControl has worked out the answer to, and how to write it.
type refusal struct{ write func(http.ResponseWriter) }

func (refusal) Error() string { return "refused" }

func refuseWith(status int, err error) refusal {
	return refusal{func(w http.ResponseWriter) { writeError(w, status, err) }}
}

// runToControl loads the run and applies the checks every action on a dispatched
// run shares. Any error it returns is a refusal, to be written with writeRefusal.
func (s *Server) runToControl(r *http.Request) (store.Run, error) {
	run, err := s.Runs.GetRun(r.PathValue("id"), s.ownerID(r))
	if err != nil {
		return run, refusal{func(w http.ResponseWriter) { writeSentinelErr(w, err) }}
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		return run, refusal{func(w http.ResponseWriter) { writeSentinelErr(w, err) }}
	}
	if run.Adopted {
		return run, refuseWith(http.StatusConflict, errControlAdopted)
	}
	if err := s.authorize(r, authz.ActionWorkflowRun, run.WorkflowObject()); err != nil {
		return run, refusal{func(w http.ResponseWriter) { writeAuthzErr(w, err) }}
	}
	// A shared run is anyone's to watch, and still only its owner's laptop to act on.
	m, onMachine, err := s.machineOf(run)
	if err != nil {
		return run, refuseWith(http.StatusInternalServerError, err)
	}
	if onMachine && m.OwnerUserID != s.actorID(r) {
		return run, refuseWith(http.StatusForbidden, errors.New("This run is on someone else's machine, so only they can act on it."))
	}
	return run, nil
}

// writeRefusal writes what runToControl decided.
func writeRefusal(w http.ResponseWriter, err error) {
	var rf refusal
	if errors.As(err, &rf) {
		rf.write(w)
		return
	}
	writeError(w, http.StatusInternalServerError, err)
}

// refuseSuspendOfStopping refuses a suspend once a stop or terminate has been accepted for the run. Each of
// these is a server-side apply from one field manager, which drops what the manager applied before, so a
// suspend sent after a stop would clear spec.shutdown and un-stop the run. The run row is the record, because
// the audit trail is off by default.
func (s *Server) refuseSuspendOfStopping(owner string, run store.Run) error {
	rs, ok := s.Runs.(store.RunStopStore)
	if !ok {
		return errors.New("this deployment's run store cannot say whether the run is stopping")
	}
	requested, err := rs.RunStopRequested(run.ID, owner)
	if err != nil {
		return err
	}
	if requested {
		return errRunStopping
	}
	return nil
}

// sendStop asks the run's cluster to stop it and waits for the ack. A zero status means map the error with writeDispatchErr.
func (s *Server) sendStop(run store.Run) (int, error) { return s.sendSpecPatch(run, stopControl) }

// sendSpecPatch applies a manifest naming only c.spec to the run's Workflow and waits for the ack.
func (s *Server) sendSpecPatch(run store.Run, c runControl) (int, error) {
	if run.Phase != "PENDING" && run.Phase != "RUNNING" {
		return http.StatusConflict, c.notLive
	}
	if run.ArgoName == "" {
		return http.StatusConflict, errRunNotOnCluster
	}
	// Queued for later is worse than refused: a stop that lands after the run finished stops nothing and says it did.
	if !s.Dispatcher.CanReachConnector(run.ConnectorID) {
		return http.StatusServiceUnavailable, errConnectorOffline
	}

	manifest, err := yaml.Marshal(map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Workflow",
		"metadata":   map[string]any{"name": run.ArgoName, "namespace": run.ArgoNamespace},
		"spec":       c.spec,
	})
	if err != nil {
		return http.StatusInternalServerError, err
	}
	cmdID, err := newCommandID()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	ack, _, err := s.awaitApplyAck(run.ConnectorID, cmdID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_ApplyWorkflowTemplate{
			ApplyWorkflowTemplate: &connectorv1.ApplyWorkflowTemplate{
				Target:       &connectorv1.ResourceTarget{Namespace: run.ArgoNamespace, ArgoInstanceId: run.ArgoInstanceID},
				ManifestYaml: manifest,
			},
		},
	})
	if err != nil {
		return 0, err
	}
	if ack == nil {
		return http.StatusGatewayTimeout, fmt.Errorf("The cluster didn't confirm the %s within %s. The run may be unchanged, so check it again in a minute.", c.noAck, applyAckTimeout)
	}
	if !ack.GetOk() {
		return http.StatusBadGateway, fmt.Errorf("The cluster wouldn't %s: %s", c.failVerb, ack.GetError())
	}
	return 0, nil
}

// stopForReplace ends a cron trigger's earlier run so a Replace firing can start the next one.
func (s *Server) stopForReplace(t store.Trigger, run store.Run) error {
	if strings.EqualFold(run.Phase, store.PhaseQueued) {
		// A queued run has nothing on a cluster, so stopping it is taking it out of the queue.
		if err := s.Runs.DeleteQueuedRun(run.ID, run.OwnerID); err != nil {
			return err
		}
		s.auditEvent(nil, t.OwnerID, "", "cron", auditActionRunCancel, store.AuditOutcomeSuccess, "run", run.ID,
			map[string]string{"workflowId": run.WorkflowID, "triggerId": t.ID})
		return nil
	}
	if _, err := s.sendStop(run); err != nil {
		return err
	}
	s.auditEvent(nil, t.OwnerID, "", "cron", auditActionRunStop, store.AuditOutcomeSuccess, "run", run.ID,
		map[string]string{"workflowId": run.WorkflowID, "triggerId": t.ID})
	return nil
}
