// Where a workflow's schedule is deployed, and taking it back off the cluster.
// Removal has to exist before a schedule can stop counting.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

var (
	errNotDeployed              = errors.New("This workflow isn't deployed as a schedule there.")
	errScheduleRemoveUnanswered = errors.New("The cluster didn't confirm it removed the schedule, so it's still counted. Try again in a minute.")
)

// What happened to one deployment when its schedule was removed.
const (
	scheduleRemoved     = "removed"
	scheduleQueued      = "queued"
	scheduleUnreachable = "unreachable"
)

// scheduleView is one place a workflow's CronWorkflow is deployed.
type scheduleView struct {
	ConnectorID    string   `json:"connectorId"`
	ConnectorName  string   `json:"connectorName,omitempty"`
	ArgoInstanceID string   `json:"argoInstanceId,omitempty"`
	Namespace      string   `json:"namespace"`
	Name           string   `json:"name"`
	Schedules      []string `json:"schedules"`
	RunsPerMonth   int      `json:"runsPerMonth"`
	// Null on a schedule deployed before these were recorded.
	Timezone    *string   `json:"timezone"`
	Suspended   *bool     `json:"suspended"`
	InstalledAt time.Time `json:"installedAt"`
	// Outcome is set only on a removal: removed, queued for a connector that isn't
	// connected, or unreachable because no connector reaches that cluster any more.
	Outcome string `json:"outcome,omitempty"`
}

// scheduleRemoveRequest narrows a removal to one target. Empty removes the
// workflow's schedule from everywhere it is deployed.
type scheduleRemoveRequest struct {
	ArgoInstanceID string `json:"argoInstanceId"`
	Namespace      string `json:"namespace"`
}

func (s *Server) toScheduleView(owner string, sc store.InstalledSchedule) scheduleView {
	v := scheduleView{
		ConnectorID: sc.ConnectorID, ArgoInstanceID: sc.ArgoInstanceID, Namespace: sc.Namespace,
		Name: sc.Name, Schedules: sc.Schedules, RunsPerMonth: sc.RunsPerMonth,
		Timezone: sc.Timezone, Suspended: sc.Suspended, InstalledAt: sc.InstalledAt,
	}
	if c, err := s.Connectors.GetConnector(sc.ConnectorID, owner); err == nil {
		v.ConnectorName = c.Name
	}
	return v
}

// workflowSchedules is the owner's recorded deployments of one workflow.
func (s *Server) workflowSchedules(owner, workflowID string) ([]store.InstalledSchedule, error) {
	all, err := s.Schedules.ListSchedules(owner)
	if err != nil {
		return nil, err
	}
	out := []store.InstalledSchedule{}
	for _, sc := range all {
		if sc.WorkflowID == workflowID {
			out = append(out, sc)
		}
	}
	return out, nil
}

// listWorkflowSchedules is GET /api/workflows/{id}/deploy-schedule: where this
// workflow's schedule is deployed now.
func (s *Server) listWorkflowSchedules(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	workflowID := r.PathValue("id")
	_, obj, err := store.OwnedWorkflow(s.Store, workflowID, owner)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	scheds, err := s.workflowSchedules(owner, workflowID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]scheduleView, 0, len(scheds))
	for _, sc := range scheds {
		out = append(out, s.toScheduleView(owner, sc))
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": out})
}

// removeSchedule is DELETE /api/workflows/{id}/deploy-schedule: delete the
// CronWorkflow from each cluster it was deployed to and stop counting it. It needs
// the permission deploying needs and no feature gate, so a team that has
// lost a feature can still take a schedule back.
func (s *Server) removeSchedule(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	workflowID := r.PathValue("id")
	_, obj, err := store.OwnedWorkflow(s.Store, workflowID, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowRun, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req scheduleRemoveRequest
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
			return
		}
	}
	scheds, err := s.workflowSchedules(owner, workflowID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var targets []store.InstalledSchedule
	for _, sc := range scheds {
		if (req.Namespace == "" || sc.Namespace == req.Namespace) &&
			(req.ArgoInstanceID == "" || sc.ArgoInstanceID == req.ArgoInstanceID) {
			targets = append(targets, sc)
		}
	}
	if len(targets) == 0 {
		writeError(w, http.StatusNotFound, errNotDeployed)
		return
	}
	out := make([]scheduleView, 0, len(targets))
	for _, sc := range targets {
		v := s.toScheduleView(owner, sc)
		v.Outcome, err = s.undeploySchedule(owner, s.actorID(r), sc)
		if err != nil {
			writeDispatchErr(w, err)
			return
		}
		s.recordAudit(r, owner, auditActionWorkflowRun, store.AuditOutcomeSuccess, "workflow", workflowID,
			map[string]string{"connectorId": sc.ConnectorID, "namespace": sc.Namespace, "action": "remove-schedule", "outcome": v.Outcome})
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": out})
}

// followLiveCron makes the record of a deployed schedule say what a change to the live
// CronWorkflow left on the cluster: the applied manifest, or nothing when it was deleted.
// One dagweave never deployed has no record and gets none.
func (s *Server) followLiveCron(owner string, ref clusterResourceRef, applied []byte) error {
	all, err := s.Schedules.ListSchedules(owner)
	if err != nil {
		return err
	}
	for _, sc := range all {
		// A record with no Argo instance was deployed through the connector alone.
		here := sc.ArgoInstanceID == ref.ArgoInstanceID || (sc.ArgoInstanceID == "" && sc.ConnectorID == ref.ConnectorID)
		if !here || sc.Namespace != ref.Namespace || sc.Name != ref.Name {
			continue
		}
		if applied == nil {
			if err := s.Schedules.DeleteSchedule(owner, sc.ArgoInstanceID, sc.Namespace, sc.Name); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			continue
		}
		var live struct {
			Spec struct {
				Schedule  string   `json:"schedule"`
				Schedules []string `json:"schedules"`
				Timezone  string   `json:"timezone"`
				Suspend   bool     `json:"suspend"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(applied, &live); err != nil {
			return err
		}
		// A person's own YAML can still use the singular field older Argo versions read.
		sc.Schedules = append([]string{}, live.Spec.Schedules...)
		if live.Spec.Schedule != "" {
			sc.Schedules = []string{live.Spec.Schedule}
		}
		sc.Timezone, sc.Suspended = &live.Spec.Timezone, &live.Spec.Suspend
		if n, err := projectedRunsPerMonth(sc.Schedules, time.Now()); err == nil {
			sc.RunsPerMonth = n
		}
		if err := s.Schedules.RecordSchedule(sc); err != nil {
			return err
		}
	}
	return nil
}

// undeploySchedule sends one CronWorkflow delete and forgets the record once the
// delete is confirmed or queued. A refusal or a silence keeps the record, because
// the schedule is still on the cluster and still starting runs.
func (s *Server) undeploySchedule(owner, actorID string, sc store.InstalledSchedule) (string, error) {
	forget := func(outcome string) (string, error) {
		if err := s.Schedules.DeleteSchedule(owner, sc.ArgoInstanceID, sc.Namespace, sc.Name); err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
		return outcome, nil
	}
	// Nothing will ever deliver a delete, so keeping the record only goes on charging for it.
	if _, err := s.Connectors.GetConnector(sc.ConnectorID, owner); errors.Is(err, store.ErrNotFound) {
		return forget(scheduleUnreachable)
	} else if err != nil {
		return "", err
	}
	if err := s.authorizeDispatch(owner, sc.ConnectorID, sc.ArgoInstanceID, sc.Namespace, actorID, ""); err != nil {
		return "", err
	}
	cmdID, err := newCommandID()
	if err != nil {
		return "", err
	}
	ack, asked, err := s.awaitApplyAck(sc.ConnectorID, cmdID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_DeleteResource{
			DeleteResource: &connectorv1.DeleteResource{
				Target:       &connectorv1.ResourceTarget{Namespace: sc.Namespace, ArgoInstanceId: sc.ArgoInstanceID},
				ManifestYaml: cronDeleteManifest(sc.Name),
			},
		},
	})
	switch {
	case err != nil:
		return "", err
	case ack != nil && !ack.GetOk():
		return "", &clusterRefused{fmt.Errorf("The cluster refused to remove the schedule: %s", ack.GetError())}
	case asked && ack == nil:
		return "", errScheduleRemoveUnanswered
	case !asked:
		return forget(scheduleQueued)
	}
	return forget(scheduleRemoved)
}

// cronDeleteManifest names the object DeleteResource removes; the connector needs no more.
func cronDeleteManifest(name string) []byte {
	return fmt.Appendf(nil, "apiVersion: argoproj.io/v1alpha1\nkind: CronWorkflow\nmetadata:\n  name: %q\n", name)
}
