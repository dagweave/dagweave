package api

import (
	"encoding/json"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

// A terminated run leaves Argo's Suspend node RUNNING. The run is over, so the
// stored node must not still claim to be live.
func TestStatusUpdateSettlesLiveNodesOfFailedRun(t *testing.T) {
	nodes := func(phase connectorv1.WorkflowPhase) []runNode {
		patch := statusUpdateToPatch(&connectorv1.StatusUpdate{
			Phase: phase,
			Nodes: []*connectorv1.NodeStatus{
				{Id: "a", Name: "approve", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING},
				{Id: "b", Name: "wait", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_PENDING},
				{Id: "c", Name: "done", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED},
			},
		})
		var out []runNode
		if err := json.Unmarshal(patch.Nodes, &out); err != nil {
			t.Fatalf("nodes: %v", err)
		}
		return out
	}
	for _, phase := range []connectorv1.WorkflowPhase{connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED, connectorv1.WorkflowPhase_WORKFLOW_PHASE_ERROR} {
		got := nodes(phase)
		if got[0].Phase != "FAILED" || got[1].Phase != "FAILED" || got[2].Phase != "SUCCEEDED" {
			t.Errorf("%v: node phases = %s %s %s, want FAILED FAILED SUCCEEDED", phase, got[0].Phase, got[1].Phase, got[2].Phase)
		}
	}
	got := nodes(connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING)
	if got[0].Phase != "RUNNING" || got[1].Phase != "PENDING" {
		t.Errorf("running run: node phases = %s %s, want RUNNING PENDING", got[0].Phase, got[1].Phase)
	}
}
