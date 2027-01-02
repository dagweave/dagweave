package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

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
	// Terminating a run that waits for an approval is how it is rejected.
	var claim store.RunDecision
	if c.audit == auditActionRunTerminate {
		if claim, err = s.claimRunDecision(w, r, run, store.RunRejected); err != nil {
			writeClaimErr(w, err)
			return
		}
	}
	status, err := s.sendSpecPatch(run, c)
	// A gateway timeout may still have landed, so only an outright failure takes the decision back.
	if err != nil && status != http.StatusGatewayTimeout {
		s.dropRunDecision(r, run, claim)
	} else if status == http.StatusGatewayTimeout {
		s.unconfirmRunDecision(r, run, claim)
	}
	// An ack that never came may still have landed, so it counts as asked.
	if c.marksStopping && (err == nil || status == http.StatusGatewayTimeout) {
		if rs, ok := s.Runs.(store.RunStopStore); ok {
			if merr := rs.MarkRunStopRequested(run.ID, s.ownerID(r), decider(r)); merr != nil {
				log.Printf("run %s: remember the stop: %v", run.ID, merr)
			}
		}
	}
	if c.audit == auditActionRunSuspend && (err == nil || status == http.StatusGatewayTimeout) {
		s.setRunSuspended(run, true)
	}
	if err != nil {
		if status == 0 {
			writeDispatchErr(w, err)
		} else {
			writeError(w, status, err)
		}
		return
	}
	details := map[string]string{"workflowId": run.WorkflowID}
	if claim.Steps != "" {
		details["steps"] = claim.Steps
	}
	if claim.Steps != "" && claim.Reason != "" {
		details["reason"] = claim.Reason
	}
	s.recordAudit(r, s.ownerID(r), c.audit, store.AuditOutcomeSuccess, "run", run.ID, details)
	w.WriteHeader(http.StatusNoContent)
}

// lateDecision is why a decision from a caller shown steps (empty when it sent none) is
// refused, nil when it is not. me is the caller's email.
func lateDecision(run store.Run, steps string, approve bool, me string) error {
	ds := run.DecisionList()
	var last *store.RunDecision
	if n := len(ds); n > 0 && ds[n-1].Kind != store.RunRetried {
		last = &ds[n-1]
	}
	if rej := run.Rejection(); approve && rej != nil {
		return alreadyDecided(*rej, me)
	}
	// A terminate that names no steps is a plain stop, which is never too late.
	if steps == "" && !approve {
		return nil
	}
	if steps != "" && run.AwaitingStep != steps {
		if run.Waiting() != "" {
			return errors.New("The steps waiting for approval have changed. Check them and decide again.")
		}
		if last != nil && last.Steps == steps {
			return alreadyDecided(*last, me)
		}
		return fmt.Errorf("This run is no longer waiting at %s.", steps)
	}
	if last != nil && !last.Unconfirmed && run.Covers(*last) {
		return alreadyDecided(*last, me)
	}
	return nil
}

func alreadyDecided(d store.RunDecision, me string) error {
	who := d.By
	if who != "" && who == me {
		who = "You"
	}
	switch {
	case d.Kind == store.RunRejected && who == "":
		return fmt.Errorf("This run was already rejected at %s.", d.Steps)
	case d.Kind == store.RunRejected:
		return fmt.Errorf("%s already rejected this run at %s.", who, d.Steps)
	case who == "":
		return fmt.Errorf("%s was already approved.", d.Steps)
	}
	return fmt.Errorf("%s already approved %s.", who, d.Steps)
}

type lateError struct{ error }

var errBadDecisionBody = errors.New(`The body is not valid JSON. Send {"steps": "..."} or nothing.`)

// maxRejectReason is in characters: room for a few sentences on a row the run list reads.
const maxRejectReason = 500

var errReasonTooLong = fmt.Errorf("The reason is too long. Keep it to %d characters or fewer.", maxRejectReason)

func writeClaimErr(w http.ResponseWriter, err error) {
	var late lateError
	switch {
	case errors.As(err, &late):
		writeError(w, http.StatusConflict, late.error)
	case errors.Is(err, errBadDecisionBody), errors.Is(err, errReasonTooLong):
		writeError(w, http.StatusBadRequest, err)
	default:
		writeSentinelErr(w, err)
	}
}

// decider is who a decision is recorded as. As in the audit trail, an impersonated action is the admin's.
func decider(r *http.Request) string {
	if imp, ok := impersonationFromContext(r.Context()); ok {
		return imp.realAdminEmail
	}
	u, _ := userFromContext(r.Context())
	return u.Email
}

// claimRunDecision refuses a late approval or rejection, and otherwise records it before the
// command is sent, so the other answer arriving meanwhile is refused. The body is optional.
func (s *Server) claimRunDecision(w http.ResponseWriter, r *http.Request, run store.Run, kind string) (store.RunDecision, error) {
	var in struct {
		Steps  string `json:"steps"`
		Reason string `json:"reason"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || (len(bytes.TrimSpace(body)) > 0 && json.Unmarshal(body, &in) != nil) {
		return store.RunDecision{}, errBadDecisionBody
	}
	var reason string
	if kind == store.RunRejected {
		reason = strings.TrimSpace(in.Reason)
		if utf8.RuneCountInString(reason) > maxRejectReason {
			return store.RunDecision{}, errReasonTooLong
		}
	}
	ds, ok := s.Runs.(store.RunDecisionStore)
	if !ok {
		return store.RunDecision{}, nil
	}
	me := decider(r)
	return ds.ClaimRunDecision(run.ID, s.ownerID(r), func(now store.Run) (store.RunDecision, error) {
		if err := lateDecision(now, in.Steps, kind == store.RunApproved, me); err != nil {
			return store.RunDecision{}, lateError{err}
		}
		return store.RunDecision{Kind: kind, By: me, At: time.Now().UTC(), Steps: now.AwaitingStep, Nodes: now.AwaitingNodes(), Reason: reason}, nil
	})
}

func (s *Server) dropRunDecision(r *http.Request, run store.Run, d store.RunDecision) {
	ds, ok := s.Runs.(store.RunDecisionStore)
	if !ok || d.Steps == "" {
		return
	}
	if err := ds.DropRunDecision(run.ID, s.ownerID(r), d); err != nil {
		log.Printf("run %s: take back that it was %s: %v", run.ID, d.Kind, err)
	}
}

// unconfirmRunDecision keeps a decision the cluster never acknowledged, without letting it block another.
func (s *Server) unconfirmRunDecision(r *http.Request, run store.Run, d store.RunDecision) {
	ds, ok := s.Runs.(store.RunDecisionStore)
	if !ok || d.Steps == "" {
		return
	}
	if err := ds.UnconfirmRunDecision(run.ID, s.ownerID(r), d); err != nil {
		log.Printf("run %s: mark that it was %s unconfirmed: %v", run.ID, d.Kind, err)
	}
}

// setRunSuspended records the suspend or its end and tells open views, as Argo reports neither.
func (s *Server) setRunSuspended(run store.Run, suspended bool) {
	rs, ok := s.Runs.(store.RunStopStore)
	if !ok {
		return
	}
	if err := rs.SetRunSuspended(run.ID, run.OwnerID, suspended); err != nil {
		log.Printf("run %s: remember that suspended is %t: %v", run.ID, suspended, err)
		return
	}
	if s.Events != nil {
		if updated, err := s.Runs.GetRun(run.ID, run.OwnerID); err == nil {
			s.Events.PublishRun(s.Runs, updated)
		}
	}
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
		s.refuseUnread(r, authz.ActionWorkflowRun, "run", r.PathValue("id"), err)
		return run, refusal{func(w http.ResponseWriter) { writeSentinelErr(w, err) }}
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "run", r.PathValue("id"), err)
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
