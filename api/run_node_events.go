package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// PodEvent is one Kubernetes event on a step's pod.
type PodEvent struct {
	Type      string    `json:"type"`
	Reason    string    `json:"reason"`
	Message   string    `json:"message"`
	Count     int32     `json:"count"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
}

// PodEventSource reads the events of one step's pod through the run's connector.
// Server.PodEvents stays nil on a build with no connector wired in.
type PodEventSource interface {
	PodEvents(ctx context.Context, run store.Run, podName string) ([]PodEvent, error)
}

var (
	errPodEventsUnsupported = errors.New("This install can't read pod events yet. Update the connector, then try again.")
	errPodEventsOff         = errors.New("This cluster's connector doesn't read pod events.")
	errEventsArchived       = errors.New("A pod's events are gone once its workflow has left the cluster.")
)

// getNodeEvents is GET /api/runs/{id}/nodes/{nodeId}/events. It is gated like the
// step's logs, since both are what the cluster said about one pod: the run is
// loaded owner-scoped, the node checked against it, and run:logs asked.
func (s *Server) getNodeEvents(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("nodeId")
	run, obj, err := store.OwnedRunForNodeLogs(s.Runs, r.PathValue("id"), s.ownerID(r), nodeID)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionRunLogs, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		writeSentinelErr(w, err)
		return
	}
	if !runReportedNode(run, nodeID) {
		writeSentinelErr(w, store.ErrNotFound)
		return
	}
	if run.Archived {
		writeError(w, http.StatusConflict, errEventsArchived)
		return
	}
	if s.PodEvents == nil {
		writeError(w, http.StatusNotImplemented, errPodEventsUnsupported)
		return
	}
	if !s.connectorReadsPodEvents(run.ConnectorID) {
		writeError(w, http.StatusConflict, errPodEventsOff)
		return
	}
	events, err := s.PodEvents.PodEvents(r.Context(), run, nodePodName(run, nodeID))
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if events == nil {
		events = []PodEvent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

// nodePodName is the pod that ran a node. Argo names a step's pod after its
// template, the node id with the template name set before the trailing hash;
// the workflow's own pod, and a node that names no template, keep the id.
func nodePodName(run store.Run, nodeID string) string {
	var nodes []runNode
	if json.Unmarshal(run.Nodes, &nodes) != nil {
		return nodeID
	}
	for _, n := range nodes {
		if n.ID != nodeID || n.TemplateName == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(nodeID, run.ArgoName+"-"); ok && !strings.Contains(rest, "-") {
			return run.ArgoName + "-" + n.TemplateName + "-" + rest
		}
	}
	return nodeID
}

// connectorReadsPodEvents is the capability check; false when the connector is unknown or reports no such toggle.
func (s *Server) connectorReadsPodEvents(connectorID string) bool {
	if s.Connectors == nil || connectorID == "" {
		//failopen:allow connectorReadsPodEvents open=false 0326-the-error-that-became-an-answer.md -- false only hides the events panel and answers 409, it grants nothing
		return false
	}
	c, err := s.Connectors.GetConnectorByID(connectorID)
	return err == nil && connectorServes(c, featurePodEvents)
}

// retryRunNode is POST /api/runs/{id}/nodes/{nodeId}/retry: argo retry with a node
// field selector naming the step. Argo still restarts any other failed step of the
// run along with it, which the run view says beside the button.
func (s *Server) retryRunNode(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("nodeId")
	s.commandRun(w, r, auditActionRunRetry, "retry the step", "retry",
		func(run store.Run) error {
			if run.Rejection() != nil {
				return errRunRejected
			}
			if run.Phase != "FAILED" && run.Phase != "ERROR" {
				return errRunNotRetryable
			}
			if n, ok := runNodeByID(run, nodeID); !ok || (n.Phase != "FAILED" && n.Phase != "ERROR") {
				return fmt.Errorf("That step hasn't failed, so there's nothing to retry.")
			}
			return nil
		},
		func(run store.Run) *connectorv1.Command {
			return &connectorv1.Command{Payload: &connectorv1.Command_RetryWorkflow{RetryWorkflow: &connectorv1.RetryWorkflow{
				Target:            &connectorv1.ResourceTarget{Namespace: run.ArgoNamespace, ArgoInstanceId: run.ArgoInstanceID},
				WorkflowName:      run.ArgoName,
				RestartSuccessful: true,
				NodeFieldSelector: "id=" + nodeID,
			}}}
		})
}

// runNodeByID finds a reported step by its exact id, so a selector is only ever built from one.
func runNodeByID(run store.Run, id string) (runNode, bool) {
	var nodes []runNode
	if err := json.Unmarshal(run.Nodes, &nodes); err != nil {
		return runNode{}, false
	}
	for _, n := range nodes {
		if n.ID == id {
			return n, true
		}
	}
	return runNode{}, false
}
