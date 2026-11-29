package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

func TestOutputsFromStatusMapsWorkflowAndNodeOutputs(t *testing.T) {
	msg := &connectorv1.StatusUpdate{
		Nodes: []*connectorv1.NodeStatus{{Id: "n1", Name: "deploy"}},
		OutputParameters: []*connectorv1.OutputParameter{
			{Name: "env-url", Value: "https://pr-123.example.com"},
			{Name: "db-password", Value: "hunter2"},
			{Name: "long", Value: strings.Repeat("x", maxOutputValueBytes+10)},
		},
		NodeOutputs: []*connectorv1.NodeOutputs{
			{NodeId: "n1", Parameters: []*connectorv1.OutputParameter{{Name: "count", Value: "3"}}},
		},
	}
	o := decodeRunOutputs(outputsFromStatus(msg))
	if o == nil || len(o.Parameters) != 3 {
		t.Fatalf("outputs = %+v", o)
	}
	if o.Parameters[0].Value != "https://pr-123.example.com" {
		t.Errorf("env-url = %+v", o.Parameters[0])
	}
	// The app redacts it too, in case a connector ever sends one.
	if !o.Parameters[1].Redacted || o.Parameters[1].Value != "" {
		t.Errorf("db-password = %+v, want redacted with no value", o.Parameters[1])
	}
	if !o.Parameters[2].Truncated || len(o.Parameters[2].Value) != maxOutputValueBytes {
		t.Errorf("long = truncated %v, %d bytes", o.Parameters[2].Truncated, len(o.Parameters[2].Value))
	}
	if len(o.Nodes) != 1 || o.Nodes[0].NodeName != "deploy" || o.Nodes[0].Parameters[0].Value != "3" {
		t.Errorf("node outputs = %+v", o.Nodes)
	}
}

// Older connectors send no outputs, and the run keeps what it already had.
func TestAReportWithoutOutputsLeavesThemAlone(t *testing.T) {
	if raw := outputsFromStatus(&connectorv1.StatusUpdate{Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING}); raw != nil {
		t.Fatalf("a report with no outputs produced %s", raw)
	}

	st := store.NewMemory()
	s, d, connID, wfID := dispatchServer(t, st)
	runID, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil)
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	cmds := d.drain(connID)
	report := func(msg *connectorv1.StatusUpdate) {
		t.Helper()
		msg.CommandId = cmds[0].GetCommandId()
		u := statusUpdateToPatch(msg)
		u.OwnerID, u.ConnectorID = store.GlobalOwner, connID
		if _, err := st.UpdateRunStatus(u); err != nil {
			t.Fatalf("UpdateRunStatus: %v", err)
		}
	}
	report(&connectorv1.StatusUpdate{
		Phase:            connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
		OutputParameters: []*connectorv1.OutputParameter{{Name: "env-url", Value: "https://pr-9.example.com"}},
	})
	report(&connectorv1.StatusUpdate{Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED})

	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	var detail runDetail
	getJSON(t, srv.URL+"/api/runs/"+runID, &detail)
	if detail.Outputs == nil || len(detail.Outputs.Parameters) != 1 || detail.Outputs.Parameters[0].Value != "https://pr-9.example.com" {
		t.Fatalf("run detail outputs = %+v", detail.Outputs)
	}
}

// MCP takes annotations as a string map and refuses anything else.
func TestMCPRunToolTakesAnnotationsAsAStringMap(t *testing.T) {
	tool, ok := mcpToolByName("dagweave_run_workflow")
	if !ok {
		t.Fatal("no run tool")
	}
	props := tool.inputSchema()["properties"].(map[string]any)
	if ann, ok := props["annotations"].(map[string]any); !ok || ann["type"] != "object" {
		t.Fatalf("annotations schema = %v", props["annotations"])
	}
	args := map[string]any{"workflowId": "w1", "connectorId": "c1", "namespace": "argo", mcpIdempotencyArg: "k1",
		"annotations": map[string]any{"example.com/env": "pr-1"}}
	call, err := tool.resolve(args)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := call.body["annotations"].(map[string]any)["example.com/env"]; got != "pr-1" {
		t.Fatalf("body annotations = %v", call.body["annotations"])
	}
	args["annotations"] = map[string]any{"example.com/n": 3}
	if _, err := tool.resolve(args); err == nil {
		t.Fatal("a non-string annotation value was accepted")
	}
}

// Try it offers a past run's parameters, but never one that looks like a secret.
func TestRunParamsViewDropsSecrets(t *testing.T) {
	got := runParamsView([]byte(`{"env":"prod","apiToken":"abc","url":"https://u:p@example.com"}`))
	if len(got) != 1 || got["env"] != "prod" {
		t.Errorf("params = %v, want only env", got)
	}
	if runParamsView(nil) != nil || runParamsView([]byte(`{"password":"x"}`)) != nil {
		t.Error("an empty view should be nil")
	}
}
