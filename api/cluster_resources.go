package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

// The Argo kinds the Resources page lists and manages in place, with
// kindClusterWorkflowTemplate declared beside the deploy path. A ClusterWorkflowTemplate
// has no namespace; the connector applies it under whichever target the request names.
const (
	kindWorkflowTemplate = "WorkflowTemplate"
	kindCronWorkflow     = "CronWorkflow"
)

const resourceYAMLMaxBytes = 512 << 10

var (
	errResourceKind         = errors.New("Only a WorkflowTemplate, ClusterWorkflowTemplate or CronWorkflow can be managed here.")
	errResourceNotOnCluster = errors.New("That resource isn't on the cluster any more. Refresh the list.")
	errResourceNotCron      = errors.New("Only a CronWorkflow can be suspended or resumed.")
	errResourceUnanswered   = errors.New("The cluster didn't confirm the change. Check the list again in a minute.")
)

// Audit verbs for a change made to a live resource, one per thing a person can do
// to it, so the trail reads as the action and not as a generic edit.
const (
	auditActionClusterResourceUpdate  = "cluster.resource.update"
	auditActionClusterResourceDelete  = "cluster.resource.delete"
	auditActionClusterResourceSuspend = "cluster.resource.suspend"
	auditActionClusterResourceResume  = "cluster.resource.resume"
)

// clusterResourceRef names one live object on a served target.
type clusterResourceRef struct {
	ConnectorID    string `json:"connectorId"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Namespace      string `json:"namespace"`
	Kind           string `json:"kind"`
	Name           string `json:"name"`
}

type clusterResourceUpdateRequest struct {
	clusterResourceRef
	YAML string `json:"yaml"`
}

type clusterResourceSuspendRequest struct {
	clusterResourceRef
	Suspend bool `json:"suspend"`
}

// clusterResourceRow is one live object in the listing. Manifest bytes stay on the
// server; the YAML comes from the get route.
type clusterResourceRow struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	// Schedule and Suspended are set for a CronWorkflow only.
	Schedule  string `json:"schedule,omitempty"`
	Suspended bool   `json:"suspended,omitempty"`
}

type clusterResourcesResponse struct {
	Items     []clusterResourceRow `json:"items"`
	Truncated bool                 `json:"truncated"`
	// ClusterTemplatesListed is true once the connector has returned a
	// ClusterWorkflowTemplate. A connector that predates listing them returns none,
	// which the page says instead of showing an empty section as the truth.
	ClusterTemplatesListed bool `json:"clusterTemplatesListed"`
	// CanDelete is the caller's answer for this cluster, by role or a grant on it.
	CanDelete bool `json:"canDelete"`
}

func managedKind(kind string) bool {
	return kind == kindWorkflowTemplate || kind == kindClusterWorkflowTemplate || kind == kindCronWorkflow
}

// clusterResourceRows turns a listing into rows, reading the schedule and the
// suspended flag off each CronWorkflow's own manifest.
func clusterResourceRows(items []*connectorv1.ListResourcesResult_Item) []clusterResourceRow {
	rows := make([]clusterResourceRow, 0, len(items))
	for _, it := range items {
		if !managedKind(it.GetKind()) {
			continue
		}
		row := clusterResourceRow{Kind: it.GetKind(), Name: it.GetName(), Namespace: it.GetNamespace()}
		if row.Kind == kindCronWorkflow {
			var m struct {
				Spec struct {
					Schedule  string   `json:"schedule"`
					Schedules []string `json:"schedules"`
					Suspend   bool     `json:"suspend"`
				} `json:"spec"`
			}
			if yaml.Unmarshal(it.GetManifestYaml(), &m) == nil {
				row.Schedule = m.Spec.Schedule
				if row.Schedule == "" {
					row.Schedule = strings.Join(m.Spec.Schedules, ", ")
				}
				row.Suspended = m.Spec.Suspend
			}
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Kind != rows[j].Kind {
			return rows[i].Kind < rows[j].Kind
		}
		return rows[i].Name < rows[j].Name
	})
	return rows
}

// listLiveResources is POST /api/cluster/resources: what lives on one served target,
// by kind, read through the owning connector the way the import picker reads it.
func (s *Server) listLiveResources(w http.ResponseWriter, r *http.Request) {
	var req clusterListRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.authorizeClusterTarget(w, r, req.ConnectorID, req.ArgoInstanceID, req.Namespace); err != nil {
		return
	}
	list, err := s.listClusterResources(r.Context(), req.ConnectorID, req.ArgoInstanceID, req.Namespace)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	rows := clusterResourceRows(list.items)
	resp := clusterResourcesResponse{Items: rows, Truncated: list.truncated(), CanDelete: true}
	if role, gated := s.callerRole(r); gated {
		_, obj, err := store.OwnedConnector(s.Connectors, req.ConnectorID, s.ownerID(r))
		if err != nil {
			writeSentinelErr(w, err)
			return
		}
		resp.CanDelete = s.rowCan(r, canFor(role).Delete, authz.ActionConnectorDelete, obj)
	}
	for _, row := range rows {
		if row.Kind == kindClusterWorkflowTemplate {
			resp.ClusterTemplatesListed = true
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// findLiveResource re-lists the target and returns the one object the ref names.
func (s *Server) findLiveResource(r *http.Request, ref clusterResourceRef) (*connectorv1.ListResourcesResult_Item, error) {
	list, err := s.listClusterResources(r.Context(), ref.ConnectorID, ref.ArgoInstanceID, ref.Namespace)
	if err != nil {
		return nil, &clusterRefused{err}
	}
	for _, it := range list.items {
		if it.GetKind() == ref.Kind && it.GetName() == ref.Name {
			return it, nil
		}
	}
	return nil, errResourceNotOnCluster
}

// getLiveResource is POST /api/cluster/resources/get: one object's YAML.
func (s *Server) getLiveResource(w http.ResponseWriter, r *http.Request) {
	var ref clusterResourceRef
	if err := json.NewDecoder(r.Body).Decode(&ref); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !managedKind(ref.Kind) {
		writeError(w, http.StatusBadRequest, errResourceKind)
		return
	}
	if err := s.authorizeClusterTarget(w, r, ref.ConnectorID, ref.ArgoInstanceID, ref.Namespace); err != nil {
		return
	}
	it, err := s.findLiveResource(r, ref)
	if err != nil {
		writeResourceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"kind": it.GetKind(), "name": it.GetName(), "namespace": it.GetNamespace(), "yaml": string(it.GetManifestYaml())})
}

// authorizeResourceChange is authorizeClusterTarget for a write: the caller has to
// own the connector, hold act on it, and name a target it serves.
func (s *Server) authorizeResourceChange(w http.ResponseWriter, r *http.Request, ref clusterResourceRef, act authz.Action) error {
	c, obj, err := store.OwnedConnector(s.Connectors, ref.ConnectorID, s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, act, "connector", ref.ConnectorID, err)
		writeError(w, http.StatusNotFound, errors.New("cluster not found"))
		return err
	}
	if err := s.authorize(r, act, obj); err != nil {
		writeAuthzErr(w, err)
		return err
	}
	for _, si := range c.ServedInstances {
		if si.ArgoInstanceID == ref.ArgoInstanceID && si.Namespace == ref.Namespace {
			return nil
		}
	}
	writeError(w, http.StatusNotFound, errTargetNotServed)
	return errTargetNotServed
}

func writeResourceErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errResourceNotOnCluster):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, errResourceKind), errors.Is(err, errResourceNotCron):
		writeError(w, http.StatusBadRequest, err)
	case errors.Is(err, errResourceUnanswered):
		writeError(w, http.StatusGatewayTimeout, err)
	default:
		writeDispatchErr(w, err)
	}
}

// sendResourceCommand sends one apply or delete and waits for the cluster's answer.
// Unlike the schedule delete it never settles for "queued": a person editing a live
// object is told whether it changed.
func (s *Server) sendResourceCommand(r *http.Request, ref clusterResourceRef, payload func(*connectorv1.ResourceTarget) *connectorv1.Command) error {
	owner := s.ownerID(r)
	if err := s.authorizeDispatch(owner, ref.ConnectorID, ref.ArgoInstanceID, ref.Namespace, s.actorID(r), ""); err != nil {
		return err
	}
	if !s.Dispatcher.CanReachConnector(ref.ConnectorID) {
		return errConnectorOffline
	}
	cmdID, err := newCommandID()
	if err != nil {
		return err
	}
	cmd := payload(&connectorv1.ResourceTarget{Namespace: ref.Namespace, ArgoInstanceId: ref.ArgoInstanceID})
	cmd.CommandId = cmdID
	ack, _, err := s.awaitApplyAck(ref.ConnectorID, cmdID, cmd)
	switch {
	case err != nil:
		return err
	case ack == nil:
		return errResourceUnanswered
	case !ack.GetOk():
		return &clusterRefused{fmt.Errorf("The cluster refused the change: %s", ack.GetError())}
	}
	if ref.Kind == kindCronWorkflow && s.Schedules != nil {
		// The cluster has changed by now, so a record that would not save is no reason to say it hasn't.
		if err := s.followLiveCron(owner, ref, cmd.GetApplyCronWorkflow().GetManifestYaml()); err != nil {
			log.Printf("api: keep the deployed schedule %s in step with the cluster: %v", ref.Name, err)
		}
	}
	return nil
}

func applyCommand(kind string, yamlBytes []byte) func(*connectorv1.ResourceTarget) *connectorv1.Command {
	return func(t *connectorv1.ResourceTarget) *connectorv1.Command {
		if kind == kindCronWorkflow {
			return &connectorv1.Command{Payload: &connectorv1.Command_ApplyCronWorkflow{
				ApplyCronWorkflow: &connectorv1.ApplyCronWorkflow{Target: t, ManifestYaml: yamlBytes}}}
		}
		return &connectorv1.Command{Payload: &connectorv1.Command_ApplyWorkflowTemplate{
			ApplyWorkflowTemplate: &connectorv1.ApplyWorkflowTemplate{Target: t, ManifestYaml: yamlBytes}}}
	}
}

func (s *Server) auditResource(r *http.Request, action string, ref clusterResourceRef, extra map[string]string) {
	details := map[string]string{"connectorId": ref.ConnectorID, "argoInstanceId": ref.ArgoInstanceID, "namespace": ref.Namespace, "kind": ref.Kind, "name": ref.Name}
	for k, v := range extra {
		details[k] = v
	}
	s.recordAudit(r, s.ownerID(r), action, store.AuditOutcomeSuccess, "cluster_resource", ref.Kind+"/"+ref.Name, details)
}

// updateLiveResource is PUT /api/cluster/resources: replace one object with the
// edited YAML. The YAML has to still be the object it was opened as.
func (s *Server) updateLiveResource(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, resourceYAMLMaxBytes+4096)
	var req clusterResourceUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !managedKind(req.Kind) {
		writeError(w, http.StatusBadRequest, errResourceKind)
		return
	}
	var m struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Metadata   struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if len(req.YAML) > resourceYAMLMaxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, errors.New("That YAML is too large to apply here."))
		return
	}
	if err := yaml.Unmarshal([]byte(req.YAML), &m); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("That isn't valid YAML: %v", err))
		return
	}
	if m.Kind != req.Kind || m.Metadata.Name != req.Name || !strings.HasPrefix(m.APIVersion, "argoproj.io/") {
		writeError(w, http.StatusBadRequest, fmt.Errorf("The YAML has to stay the %s named %q. To make another object, import it as a workflow.", req.Kind, req.Name))
		return
	}
	if err := s.authorizeResourceChange(w, r, req.clusterResourceRef, authz.ActionConnectorWrite); err != nil {
		return
	}
	if err := s.sendResourceCommand(r, req.clusterResourceRef, applyCommand(req.Kind, []byte(req.YAML))); err != nil {
		writeResourceErr(w, err)
		return
	}
	s.auditResource(r, auditActionClusterResourceUpdate, req.clusterResourceRef, nil)
	w.WriteHeader(http.StatusNoContent)
}

// deleteLiveResource is DELETE /api/cluster/resources: remove one object from the
// cluster. Deleting is an admin's call, the bar the end-run route sets.
func (s *Server) deleteLiveResource(w http.ResponseWriter, r *http.Request) {
	var ref clusterResourceRef
	if err := json.NewDecoder(r.Body).Decode(&ref); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !managedKind(ref.Kind) {
		writeError(w, http.StatusBadRequest, errResourceKind)
		return
	}
	if err := s.authorizeResourceChange(w, r, ref, authz.ActionConnectorDelete); err != nil {
		return
	}
	manifest := fmt.Appendf(nil, "apiVersion: argoproj.io/v1alpha1\nkind: %s\nmetadata:\n  name: %q\n", ref.Kind, ref.Name)
	err := s.sendResourceCommand(r, ref, func(t *connectorv1.ResourceTarget) *connectorv1.Command {
		return &connectorv1.Command{Payload: &connectorv1.Command_DeleteResource{
			DeleteResource: &connectorv1.DeleteResource{Target: t, ManifestYaml: manifest}}}
	})
	if err != nil {
		writeResourceErr(w, err)
		return
	}
	s.auditResource(r, auditActionClusterResourceDelete, ref, nil)
	w.WriteHeader(http.StatusNoContent)
}

// suspendLiveResource is POST /api/cluster/resources/suspend: set spec.suspend on a
// CronWorkflow and apply it, which is all Argo does for suspend and resume.
func (s *Server) suspendLiveResource(w http.ResponseWriter, r *http.Request) {
	var req clusterResourceSuspendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.Kind != kindCronWorkflow {
		writeError(w, http.StatusBadRequest, errResourceNotCron)
		return
	}
	if err := s.authorizeResourceChange(w, r, req.clusterResourceRef, authz.ActionConnectorWrite); err != nil {
		return
	}
	it, err := s.findLiveResource(r, req.clusterResourceRef)
	if err != nil {
		writeResourceErr(w, err)
		return
	}
	var obj map[string]any
	if err := yaml.Unmarshal(it.GetManifestYaml(), &obj); err != nil || obj == nil {
		writeError(w, http.StatusBadGateway, errors.New("The cluster sent a CronWorkflow dagweave couldn't read."))
		return
	}
	spec, _ := obj["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
		obj["spec"] = spec
	}
	spec["suspend"] = req.Suspend
	out, err := yaml.Marshal(obj)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.sendResourceCommand(r, req.clusterResourceRef, applyCommand(kindCronWorkflow, out)); err != nil {
		writeResourceErr(w, err)
		return
	}
	action := auditActionClusterResourceResume
	if req.Suspend {
		action = auditActionClusterResourceSuspend
	}
	s.auditResource(r, action, req.clusterResourceRef, nil)
	w.WriteHeader(http.StatusNoContent)
}
