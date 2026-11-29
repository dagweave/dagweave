package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"
	"sigs.k8s.io/yaml"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/store"
)

// --- Dispatcher unit tests ---

func TestDispatcherEnqueueThenStream(t *testing.T) {
	d := NewDispatcher()
	sub := d.Subscribe("c1")

	cmd := &connectorv1.Command{CommandId: "cmd-1"}
	d.Enqueue("c1", cmd)

	// A connected subscriber is signalled so its stream wakes and drains.
	select {
	case <-sub.notify:
	case <-time.After(time.Second):
		t.Fatal("Enqueue did not signal a connected subscriber")
	}
	got := d.drain("c1")
	if len(got) != 1 || got[0].GetCommandId() != "cmd-1" {
		t.Fatalf("drain = %+v, want [cmd-1]", got)
	}
	// Draining twice yields nothing.
	if again := d.drain("c1"); again != nil {
		t.Fatalf("second drain = %+v, want nil", again)
	}
}

func TestDispatcherBufferBeforeConnect(t *testing.T) {
	d := NewDispatcher()
	// Enqueue with no stream connected: the command must be buffered.
	d.Enqueue("c1", &connectorv1.Command{CommandId: "buffered"})

	// A stream connecting later drains the pre-buffered command.
	d.Subscribe("c1")
	got := d.drain("c1")
	if len(got) != 1 || got[0].GetCommandId() != "buffered" {
		t.Fatalf("drain after late connect = %+v, want [buffered]", got)
	}
}

func TestDispatcherReconnectSupersedes(t *testing.T) {
	d := NewDispatcher()
	sub1 := d.Subscribe("c1")
	sub2 := d.Subscribe("c1")

	// The first stream is signalled done so it exits.
	select {
	case <-sub1.done:
	case <-time.After(time.Second):
		t.Fatal("old subscriber was not superseded")
	}
	// The superseded stream's Unsubscribe must not clobber the newer one.
	d.Unsubscribe("c1", sub1)
	d.Enqueue("c1", &connectorv1.Command{CommandId: "cmd"})
	select {
	case <-sub2.notify:
	case <-time.After(time.Second):
		t.Fatal("new subscriber lost its registration after old one unsubscribed")
	}
}

// --- Full run dispatch + channel RPC integration ---

// enrolledOwnedConnector creates and enrolls a connector owned by owner, returning
// its id and the private key bound to it. Auth-off REST uses owner "" so a run can
// resolve the connector via GetConnector(id, "").
func enrolledOwnedConnector(t *testing.T, st *store.Memory, owner string) (string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	id, _, err := st.CreateConnector(owner, "c")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(id, pub, "cluster-1", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	return id, priv
}

func TestRunDispatchReportAndHeartbeat(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	// Auth is off, so the REST owner is GlobalOwner (""). Own the connector and the
	// workflow by "" so the run handler resolves both.
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}

	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, dispatcher, nil)))
	defer srv.Close()

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)

	// 1. Dispatch a run over REST. The command is buffered until the Commands stream
	//    connects (buffer-before-connect, end to end).
	var runResp struct {
		RunID string `json:"runId"`
	}
	body := []byte(`{"connectorId":"` + connID + `","namespace":"argo","argoInstanceId":"inst-1"}`)
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", body, http.StatusOK, &runResp)
	if runResp.RunID == "" {
		t.Fatal("run dispatch returned empty runId")
	}

	// 2. The Commands stream receives the buffered SubmitWorkflow, and its manifest
	//    is a runnable Workflow (not a WorkflowTemplate, which would never execute).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmdReq := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: connID})
	cmdReq.Header().Set("Authorization", bearerFor(t, priv, connID))
	cmdStream, err := client.Commands(ctx, cmdReq)
	if err != nil {
		t.Fatalf("open Commands stream: %v", err)
	}
	if !cmdStream.Receive() {
		t.Fatalf("Commands stream closed without a command: %v", cmdStream.Err())
	}
	cmd := cmdStream.Msg()
	sw := cmd.GetSubmitWorkflow()
	if sw == nil {
		t.Fatalf("command payload = %T, want SubmitWorkflow", cmd.GetPayload())
	}
	if cmd.GetCommandId() == "" {
		t.Fatal("dispatched command has no command_id")
	}
	if got := sw.GetTarget(); got.GetNamespace() != "argo" || got.GetArgoInstanceId() != "inst-1" {
		t.Fatalf("target = %+v, want namespace=argo instance=inst-1", got)
	}
	manifest := string(sw.GetManifestYaml())
	if !strings.Contains(manifest, "kind: Workflow\n") {
		t.Fatalf("manifest is not a bare Workflow:\n%s", manifest)
	}
	if strings.Contains(manifest, "kind: WorkflowTemplate") {
		t.Fatalf("manifest compiled as WorkflowTemplate (will not run):\n%s", manifest)
	}
	_ = cmdStream.Close()

	// 3. Report status: RUNNING (binds argo identity) then SUCCEEDED with
	//    nodes/artifacts/logs. The stream must correlate by command_id.
	started := time.Now().Add(-time.Minute)
	finished := time.Now()
	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId: cmd.GetCommandId(),
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
		Message:   "in progress",
		WorkflowRef: &connectorv1.WorkflowRef{
			Namespace:      "argo",
			Name:           "hello-world-abc",
			Uid:            "uid-123",
			ArgoInstanceId: "inst-1",
		},
		StartedAt: timestamppb.New(started),
	}); err != nil {
		t.Fatalf("Send RUNNING: %v", err)
	}
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId:  cmd.GetCommandId(),
		Phase:      connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
		Progress:   "3/3",
		FinishedAt: timestamppb.New(finished),
		Nodes: []*connectorv1.NodeStatus{
			{Id: "n1", Name: "checkout", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED, Message: "ok"},
		},
		Artifacts: []*connectorv1.ArtifactRef{
			{Name: "out", S3Bucket: "bkt", S3Key: "k/out.txt", PresignedUrl: "https://s3/out"},
		},
		Logs: []*connectorv1.LogRef{
			{NodeId: "n1", Location: "s3://logs/n1"},
		},
	}); err != nil {
		t.Fatalf("Send SUCCEEDED: %v", err)
	}
	ack, err := rs.CloseAndReceive()
	if err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
	if ack.Msg.GetAccepted() != 2 {
		t.Fatalf("accepted = %d, want 2", ack.Msg.GetAccepted())
	}

	// 4. Run detail reflects the reported status and mapped collections.
	var detail runDetail
	getJSON(t, srv.URL+"/api/runs/"+runResp.RunID, &detail)
	if detail.Phase != "SUCCEEDED" {
		t.Fatalf("phase = %q, want SUCCEEDED", detail.Phase)
	}
	if detail.Progress != "3/3" {
		t.Fatalf("progress = %q, want 3/3", detail.Progress)
	}
	if len(detail.Nodes) != 1 || detail.Nodes[0].Phase != "SUCCEEDED" || detail.Nodes[0].Name != "checkout" {
		t.Fatalf("nodes = %+v", detail.Nodes)
	}
	if len(detail.Artifacts) != 1 || detail.Artifacts[0].Bucket != "bkt" || detail.Artifacts[0].Key != "k/out.txt" || detail.Artifacts[0].URL != "https://s3/out" {
		t.Fatalf("artifacts = %+v", detail.Artifacts)
	}
	if len(detail.Logs) != 1 || detail.Logs[0].NodeID != "n1" || detail.Logs[0].Location != "s3://logs/n1" {
		t.Fatalf("logs = %+v", detail.Logs)
	}
	if detail.StartedAt == nil || detail.FinishedAt == nil {
		t.Fatalf("timestamps not bound: started=%v finished=%v", detail.StartedAt, detail.FinishedAt)
	}

	// The list view carries the resolved workflow name, and the ad-hoc POST /run
	// path recorded source "manual" at dispatch.
	var list []runSummary
	getJSON(t, srv.URL+"/api/runs", &list)
	if len(list) != 1 || list[0].ID != runResp.RunID || list[0].WorkflowName != "hello-world" {
		t.Fatalf("run list = %+v", list)
	}
	if list[0].Source != "manual" {
		t.Fatalf("source = %q, want manual", list[0].Source)
	}

	// The per-workflow history endpoint returns the same run under its workflow.
	var wfRuns []runSummary
	getJSON(t, srv.URL+"/api/workflows/"+wfID+"/runs", &wfRuns)
	if len(wfRuns) != 1 || wfRuns[0].ID != runResp.RunID {
		t.Fatalf("per-workflow runs = %+v", wfRuns)
	}

	// 5. Heartbeat marks the connector online and refreshes its topology.
	hbReq := connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorId:      connID,
		ConnectorVersion: "v2",
		ServedInstances: []*connectorv1.ServedInstance{
			{
				ArgoInstanceId: "inst-1", Namespace: "argo", Healthy: true,
				TraceUrlTemplate:         "https://tempo.test/{nodeId}",
				WorkflowTraceUrlTemplate: "https://tempo.test/{name}",
				TracingState:             connectorv1.TracingState_TRACING_STATE_ENABLED,
			},
		},
	})
	hbReq.Header().Set("Authorization", bearerFor(t, priv, connID))
	hbResp, err := client.Heartbeat(ctx, hbReq)
	if err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if hbResp.Msg.GetServerTime() == nil {
		t.Fatal("heartbeat response missing server_time")
	}
	c, err := st.GetConnectorByID(connID)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if c.Status != store.ConnectorStatusOnline {
		t.Fatalf("status = %q, want online", c.Status)
	}
	if c.ConnectorVersion != "v2" {
		t.Fatalf("version = %q, want v2", c.ConnectorVersion)
	}
	if len(c.ServedInstances) != 1 || !c.ServedInstances[0].Healthy {
		t.Fatalf("served instances = %+v", c.ServedInstances)
	}
	if c.ServedInstances[0].TraceURLTemplate != "https://tempo.test/{nodeId}" {
		t.Fatalf("trace template = %q, want it carried off the heartbeat", c.ServedInstances[0].TraceURLTemplate)
	}
	if c.ServedInstances[0].WorkflowTraceURLTemplate != "https://tempo.test/{name}" {
		t.Fatalf("workflow trace template = %q, want it carried off the heartbeat", c.ServedInstances[0].WorkflowTraceURLTemplate)
	}
	if c.ServedInstances[0].TracingState != store.TracingEnabled {
		t.Fatalf("tracing state = %q, want the heartbeat's verdict stored", c.ServedInstances[0].TracingState)
	}
}

// TestRunDispatchRejectsUnenrolled proves a run cannot be dispatched to a
// connector that has not completed enrollment.
func TestRunDispatchRejectsUnenrolled(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	// Pending (never enrolled) connector.
	connID, _, err := st.CreateConnector(store.GlobalOwner, "pending")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	ir, _ := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)

	body := []byte(`{"connectorId":"` + connID + `","namespace":"argo"}`)
	resp, err := http.Post(srv.URL+"/api/workflows/"+wfID+"/run", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("run to unenrolled connector status = %d, want 400", resp.StatusCode)
	}
}

// referencedTemplateNames pulls the WorkflowTemplate names a compiled manifest
// references (workflowTemplateRef / templateRef), skipping cluster-scoped refs and
// collapsing duplicates.
func TestReferencedTemplateNames(t *testing.T) {
	manifest := []byte(`
kind: Workflow
spec:
  workflowTemplateRef:
    name: backing-v1
  templates:
    - name: main
      dag:
        tasks:
          - name: a
            templateRef:
              name: child-v2
              template: child-v2
          - name: b
            templateRef:
              name: child-v2
              template: child-v2
          - name: c
            templateRef:
              name: cluster-thing
              clusterScope: true
`)
	got := referencedTemplateNames(manifest)
	want := []string{"backing-v1", "child-v2"}
	if len(got) != len(want) {
		t.Fatalf("referencedTemplateNames = %v, want %v", got, want)
	}
	seen := map[string]bool{}
	for _, n := range got {
		seen[n] = true
	}
	for _, n := range want {
		if !seen[n] {
			t.Fatalf("referencedTemplateNames = %v, missing %q", got, n)
		}
	}
	if seen["cluster-thing"] {
		t.Fatalf("cluster-scoped ref must be excluded, got %v", got)
	}
}

// A run whose workflow references a backing WorkflowTemplate applies that WFT to
// the target cluster (ApplyWorkflowTemplate, ordered before SubmitWorkflow) on the
// first dispatch and does not re-apply it on the second: the installed_templates
// record makes the deploy path idempotent.
func TestDispatchAppliesBackingTemplateOnce(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

	// Register a backing WorkflowTemplate in the registry as backing-v1.
	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing-v1\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n        command: [echo, hi]\n")
	name, _, err := st.ResolveOrMint(store.GlobalOwner, "backing", "hash1", body, nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	if name != "backing-v1" {
		t.Fatalf("registered name = %q, want backing-v1", name)
	}

	// A workflow that runs the backing WFT via settings.workflowTemplateRef.
	ir := []byte(`{"workflowId":"wf","name":"wf","kind":"Workflow","settings":{"workflowTemplateRef":{"name":"backing-v1"}},"nodes":[],"edges":[]}`)
	wfID, err := st.Create(ir, "wf", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	// First dispatch: apply the backing WFT, then submit, in that order.
	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun (first): %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 2 {
		t.Fatalf("first dispatch enqueued %d commands, want 2 (apply + submit)", len(cmds))
	}
	apply := cmds[0].GetApplyWorkflowTemplate()
	if apply == nil {
		t.Fatalf("first command = %T, want ApplyWorkflowTemplate", cmds[0].GetPayload())
	}
	if tgt := apply.GetTarget(); tgt.GetNamespace() != "argo" || tgt.GetArgoInstanceId() != "inst-1" {
		t.Fatalf("apply target = %+v, want namespace=argo instance=inst-1", tgt)
	}
	if !strings.Contains(string(apply.GetManifestYaml()), "kind: WorkflowTemplate") {
		t.Fatalf("apply manifest is not a WorkflowTemplate:\n%s", apply.GetManifestYaml())
	}
	if cmds[1].GetSubmitWorkflow() == nil {
		t.Fatalf("second command = %T, want SubmitWorkflow", cmds[1].GetPayload())
	}

	// Second dispatch of the same workflow to the same cluster: the WFT is already
	// recorded installed, so only the SubmitWorkflow is enqueued.
	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun (second): %v", err)
	}
	cmds = dispatcher.drain(connID)
	if len(cmds) != 1 {
		t.Fatalf("second dispatch enqueued %d commands, want 1 (submit only)", len(cmds))
	}
	if cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("second dispatch command = %T, want SubmitWorkflow", cmds[0].GetPayload())
	}

	// A different cluster target is a distinct install: the WFT is applied there too.
	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-2", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun (other cluster): %v", err)
	}
	cmds = dispatcher.drain(connID)
	if len(cmds) != 2 || cmds[0].GetApplyWorkflowTemplate() == nil {
		t.Fatalf("dispatch to a new cluster must re-apply; got %d commands", len(cmds))
	}
}

// The deploy path resolves a referenced team-visible WFT owned by another team the
// caller belongs to: when the caller's team ids are threaded,
// ensureTemplatesInstalled falls back from the owner-exact GetTemplate miss to a
// team-visible lookup and applies the teammate's body. A caller outside the owning
// team, and the system/event paths, which pass nil (as does callerTeamIDs when
// TEAMS_ENABLED is off), stay owner-exact and apply nothing.
func TestDeployAppliesTeamVisibleTemplate(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

	// team-B mints a backing WFT and publishes it team-visible. teamA does not own it.
	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: shared-v1\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n        command: [echo, hi]\n")
	name, _, err := st.ResolveOrMint("teamB", "shared", "hashB", body, nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	if err := st.SetVisibility("teamB", name, store.VisibilityTeam); err != nil {
		t.Fatalf("SetVisibility: %v", err)
	}

	// A run manifest (dispatched by an owner active on teamA) that references teamB's
	// minted WFT by name via a templateRef.
	manifest := []byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: wf\nspec:\n  entrypoint: e\n  templates:\n    - name: e\n      steps:\n        - - name: s\n            templateRef:\n              name: " + name + "\n              template: main\n")

	connID, _ := enrolledOwnedConnector(t, st, "teamA")

	// Caller (owner teamA) IS a member of teamB: the fallback applies teamB's body.
	if err := s.ensureTemplatesInstalled("teamA", connID, "inst-member", "argo", manifest, []string{"teamB"}); err != nil {
		t.Fatalf("ensureTemplatesInstalled (member): %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetApplyWorkflowTemplate() == nil {
		t.Fatalf("member deploy = %d commands, want 1 ApplyWorkflowTemplate: %+v", len(cmds), cmds)
	}
	if got := cmds[0].GetApplyWorkflowTemplate().GetManifestYaml(); !bytes.Equal(got, body) {
		t.Fatalf("applied body is not teamB's WFT:\n got %s\nwant %s", got, body)
	}
	// The install is recorded under teamA's own cluster target (owner-scoped key), so
	// a second dispatch is idempotent.
	if err := s.ensureTemplatesInstalled("teamA", connID, "inst-member", "argo", manifest, []string{"teamB"}); err != nil {
		t.Fatalf("ensureTemplatesInstalled (member, repeat): %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("repeat member deploy enqueued %d commands, want 0 (idempotent)", len(cmds))
	}

	// Caller not in teamB: owner-exact miss, no team-visible row, nothing applied.
	if err := s.ensureTemplatesInstalled("teamA", connID, "inst-nonmember", "argo", manifest, []string{"teamC"}); err != nil {
		t.Fatalf("ensureTemplatesInstalled (non-member): %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("non-member deploy enqueued %d commands, want 0", len(cmds))
	}

	// System/event path (nil team ids, also the teams-off case): owner-exact only.
	if err := s.ensureTemplatesInstalled("teamA", connID, "inst-system", "argo", manifest, nil); err != nil {
		t.Fatalf("ensureTemplatesInstalled (system): %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("system deploy enqueued %d commands, want 0", len(cmds))
	}
}

// playApplyConnector stands in for a live connector on the apply/delete ack path:
// it polls the dispatcher for an enqueued apply/delete command and answers it with
// ack, correlated by the command_id dagweave minted. It answers one command, then
// stops.
func playApplyConnector(d *Dispatcher, connectorID string, ack *connectorv1.ApplyResourceResult) {
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, cmd := range d.drain(connectorID) {
				if cmd.GetApplyWorkflowTemplate() != nil || cmd.GetApplyCronWorkflow() != nil || cmd.GetDeleteResource() != nil {
					d.ResolveApply(connectorID, cmd.GetCommandId(), ack)
					return
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
}

const backingWFTYAML = "apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing-v1\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n        command: [echo, hi]\n"

// deployRefManifest is a run manifest that references backing WFT name via templateRef.
func deployRefManifest(name string) []byte {
	return []byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: wf\nspec:\n  entrypoint: e\n  templates:\n    - name: e\n      steps:\n        - - name: s\n            templateRef:\n              name: " + name + "\n              template: main\n")
}

// With a live command stream, ensureTemplatesInstalled waits for the connector's
// apply ack and surfaces a real apply failure as the deploy error, without
// recording the install so a later dispatch retries.
func TestDeploySurfacesApplyFailure(t *testing.T) {
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d, Templates: st}

	name, _, err := st.ResolveOrMint(store.GlobalOwner, "backing", "hash1", []byte(backingWFTYAML), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	// A live stream means the deploy waits for the ack; the connector fails it.
	d.Subscribe(connID)
	playApplyConnector(d, connID, &connectorv1.ApplyResourceResult{Ok: false, Error: "admission webhook denied the request"})

	err = s.ensureTemplatesInstalled(store.GlobalOwner, connID, "argo-inst", "argo-ns", deployRefManifest(name), nil)
	if err == nil {
		t.Fatal("ensureTemplatesInstalled succeeded despite a failed apply ack")
	}
	if !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "admission webhook denied") {
		t.Fatalf("error does not name the template + reason: %v", err)
	}
	if installed, err := st.ListInstalledTemplates(store.GlobalOwner); err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	} else if len(installed) != 0 {
		t.Fatalf("failed apply must not be recorded; got %d install rows", len(installed))
	}
}

// A successful apply ack lets ensureTemplatesInstalled record the install as before.
func TestDeployRecordsInstallOnApplyAck(t *testing.T) {
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: d, Templates: st}

	name, _, err := st.ResolveOrMint(store.GlobalOwner, "backing", "hash1", []byte(backingWFTYAML), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	d.Subscribe(connID)
	playApplyConnector(d, connID, &connectorv1.ApplyResourceResult{Ok: true, Kind: "WorkflowTemplate", Name: name, Action: "created"})

	if err := s.ensureTemplatesInstalled(store.GlobalOwner, connID, "argo-inst", "argo-ns", deployRefManifest(name), nil); err != nil {
		t.Fatalf("ensureTemplatesInstalled: %v", err)
	}
	if installed, err := st.ListInstalledTemplates(store.GlobalOwner); err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	} else if len(installed) != 1 {
		t.Fatalf("want 1 install recorded on ok ack, got %d", len(installed))
	}
}

// Deploying a saved CronWorkflow document that references a backing WorkflowTemplate
// applies that WFT to the cluster (ApplyWorkflowTemplate) before the CronWorkflow
// itself (ApplyCronWorkflow), so a reference node resolves at admission.
func TestDeployCronAppliesBackingTemplateThenCron(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

	// Register a backing WorkflowTemplate in the registry as backing-v1.
	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing-v1\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n        command: [echo, hi]\n")
	name, _, err := st.ResolveOrMint(store.GlobalOwner, "backing", "hash1", body, nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	if name != "backing-v1" {
		t.Fatalf("registered name = %q, want backing-v1", name)
	}

	// A CronWorkflow document that references the backing WFT via workflowTemplateRef.
	ir := []byte(`{"workflowId":"cronwf","name":"cronwf","kind":"CronWorkflow","cron":{"schedule":"0 * * * *"},"settings":{"workflowTemplateRef":{"name":"backing-v1"}},"nodes":[],"edges":[]}`)
	wfID, err := st.Create(ir, "cronwf", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	if err := s.dispatchCronDeploy(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", nil); err != nil {
		t.Fatalf("dispatchCronDeploy: %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 2 {
		t.Fatalf("deploy enqueued %d commands, want 2 (apply WFT + apply cron)", len(cmds))
	}
	apply := cmds[0].GetApplyWorkflowTemplate()
	if apply == nil {
		t.Fatalf("first command = %T, want ApplyWorkflowTemplate (backing WFT)", cmds[0].GetPayload())
	}
	if !strings.Contains(string(apply.GetManifestYaml()), "kind: WorkflowTemplate") {
		t.Fatalf("first apply is not a WorkflowTemplate:\n%s", apply.GetManifestYaml())
	}
	cron := cmds[1].GetApplyCronWorkflow()
	if cron == nil {
		t.Fatalf("second command = %T, want ApplyCronWorkflow", cmds[1].GetPayload())
	}
	if tgt := cron.GetTarget(); tgt.GetNamespace() != "argo" || tgt.GetArgoInstanceId() != "inst-1" {
		t.Fatalf("cron target = %+v, want namespace=argo instance=inst-1", tgt)
	}
	if !strings.Contains(string(cron.GetManifestYaml()), "kind: CronWorkflow") {
		t.Fatalf("cron apply is not a CronWorkflow:\n%s", cron.GetManifestYaml())
	}
}

// The two dagweave.io pod labels are dagweave's to write, and the run path
// overwrites them on every dispatch. The cron path compiles settings.podMetadata
// verbatim into spec.workflowSpec.podMetadata.labels, so labels an author typed onto
// the canvas would reach the pods Argo's cron controller creates:
// dagweave.io/owner-id picks the Loki org the connector's Vector sink writes to
// (tenant_id: '{{ owner }}'), and dagweave.io/workflow-id picks the stream the lines
// join. Neither may come from the manifest. The author's other labels survive.
func TestDeployedCronCannotCarryAuthorSetDagweaveLabels(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

	ir := []byte(`{"workflowId":"cronwf","name":"cronwf","kind":"CronWorkflow","cron":{"schedule":"0 * * * *"},` +
		`"settings":{"podMetadata":{"labels":{` +
		`"dagweave.io/owner-id":"team-victim",` +
		`"dagweave.io/workflow-id":"wf-victim",` +
		`"team":"blue"}}},"nodes":[],"edges":[]}`)
	wfID, err := st.Create(ir, "cronwf", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	if err := s.dispatchCronDeploy(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", nil); err != nil {
		t.Fatalf("dispatchCronDeploy: %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 {
		t.Fatalf("deploy enqueued %d commands, want 1 (apply cron)", len(cmds))
	}
	cron := cmds[0].GetApplyCronWorkflow()
	if cron == nil {
		t.Fatalf("command = %T, want ApplyCronWorkflow", cmds[0].GetPayload())
	}
	got := string(cron.GetManifestYaml())
	t.Logf("dispatched CronWorkflow:\n%s", got)

	for _, forged := range []string{"team-victim", "wf-victim"} {
		if strings.Contains(got, forged) {
			t.Errorf("the author's %q reached the dispatched schedule; a hand-set label chooses "+
				"the Loki tenant and the log stream:\n%s", forged, got)
		}
	}
	if !strings.Contains(got, "team: blue") {
		t.Errorf("the author's own pod labels must survive:\n%s", got)
	}
}

// Stripping the schedule alone leaves the labels one object away. A CronWorkflow
// whose whole spec is a workflowTemplateRef carries no podMetadata of its own, so
// stripCronPodIdentity finds nothing and the author could put the two labels on the
// WorkflowTemplate that dagweave applies for them. Argo takes the referenced
// template's spec as the base spec, so that copy is what the pods wear. The
// author's other labels survive.
func TestDeployedTemplateCannotCarryAuthorSetDagweaveLabels(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing\n" +
		"spec:\n  entrypoint: main\n  podMetadata:\n    labels:\n" +
		"      dagweave.io/owner-id: team-victim\n      dagweave.io/workflow-id: wf-victim\n      team: blue\n" +
		"  templates:\n    - name: main\n      container:\n        image: alpine:3\n        command: [echo, hi]\n")
	name, _, err := st.ResolveOrMint(store.GlobalOwner, "backing", "hashA", body, nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}

	ir := []byte(`{"workflowId":"cronwf","name":"cronwf","kind":"CronWorkflow","cron":{"schedule":"0 * * * *"},` +
		`"settings":{"workflowTemplateRef":{"name":"` + name + `"}},"nodes":[],"edges":[]}`)
	wfID, err := st.Create(ir, "cronwf", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	if err := s.dispatchCronDeploy(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", nil); err != nil {
		t.Fatalf("dispatchCronDeploy: %v", err)
	}

	var applied string
	for _, cmd := range dispatcher.drain(connID) {
		if wft := cmd.GetApplyWorkflowTemplate(); wft != nil {
			applied = string(wft.GetManifestYaml())
		}
	}
	if applied == "" {
		t.Fatalf("deploy enqueued no ApplyWorkflowTemplate for the referenced backing template")
	}
	for _, forged := range []string{"team-victim", "wf-victim"} {
		if strings.Contains(applied, forged) {
			t.Errorf("the author's %q reached the applied WorkflowTemplate, which Argo uses as the "+
				"base spec for every pod the schedule runs:\n%s", forged, applied)
		}
	}
	if !strings.Contains(applied, "team: blue") {
		t.Errorf("the author's own pod labels must survive:\n%s", applied)
	}
}

// Deploying a workflow that does not compile to a CronWorkflow (e.g. a plain
// WorkflowTemplate document) is rejected with a 400: the deploy-schedule path only
// applies CronWorkflow documents.
func TestDeployScheduleRejectsNonCron(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	// hello-world.ir.json has no kind, so it compiles to a WorkflowTemplate.
	ir, _ := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)

	reqBody := []byte(`{"connectorId":"` + connID + `","namespace":"argo"}`)
	resp, err := http.Post(srv.URL+"/api/workflows/"+wfID+"/deploy-schedule", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("deploy of non-cron doc status = %d, want 400", resp.StatusCode)
	}
}

// Deploying against an unenrolled connector is rejected (400) and enqueues nothing.
func TestDeployScheduleRejectsUnenrolled(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	connID, _, err := st.CreateConnector(store.GlobalOwner, "pending")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	ir := []byte(`{"workflowId":"cronwf","name":"cronwf","kind":"CronWorkflow","cron":{"schedule":"0 * * * *"},"nodes":[],"edges":[]}`)
	wfID, _ := st.Create(ir, "cronwf", "", store.GlobalOwner)

	if err := s.dispatchCronDeploy(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", nil); !errors.Is(err, errConnectorNotEnrolled) {
		t.Fatalf("dispatchCronDeploy to unenrolled = %v, want errConnectorNotEnrolled", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("unenrolled deploy enqueued %d commands, want 0", len(cmds))
	}
}

// servingConnector creates an enrolled connector owned by owner that serves the
// given (argoInstance, namespace) target, so gcInstalledTemplates can resolve a
// connector to route a DeleteResource to. Returns its id.
func servingConnector(t *testing.T, st *store.Memory, owner, argoInstanceID, namespace string) string {
	t.Helper()
	id, priv := enrolledOwnedConnector(t, st, owner)
	_ = priv
	if err := st.TouchHeartbeat(id, "v1", []store.ServedInstance{
		{ArgoInstanceID: argoInstanceID, Namespace: namespace, Healthy: true},
	}, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	return id
}

// installedBackingTemplate mints a backing WorkflowTemplate in the registry and
// records it installed on the (argoInstance, namespace) target for owner, returning
// its minted name and content hash. Mirrors what the deploy path leaves behind.
func installedBackingTemplate(t *testing.T, st *store.Memory, owner, argoInstanceID, namespace string) (name, hash string) {
	t.Helper()
	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n")
	hash = "hash1"
	name, _, err := st.ResolveOrMint(owner, "backing", hash, body, nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	if err := st.RecordTemplateInstall(owner, argoInstanceID, namespace, name, hash, false); err != nil {
		t.Fatalf("RecordTemplateInstall: %v", err)
	}
	return name, hash
}

// GC deletes an installed WFT no workflow references anymore: a DeleteResource is
// enqueued to the serving connector and the install record is removed.
func TestGCDeletesOrphanedInstalledTemplate(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	owner := "owner-x"

	name, hash := installedBackingTemplate(t, st, owner, "inst-1", "argo")
	connID := servingConnector(t, st, owner, "inst-1", "argo")

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}

	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 {
		t.Fatalf("GC enqueued %d commands, want 1 (delete)", len(cmds))
	}
	del := cmds[0].GetDeleteResource()
	if del == nil {
		t.Fatalf("command = %T, want DeleteResource", cmds[0].GetPayload())
	}
	if tgt := del.GetTarget(); tgt.GetNamespace() != "argo" || tgt.GetArgoInstanceId() != "inst-1" {
		t.Fatalf("delete target = %+v, want namespace=argo instance=inst-1", tgt)
	}
	if !strings.Contains(string(del.GetManifestYaml()), "kind: WorkflowTemplate") {
		t.Fatalf("delete manifest is not a WorkflowTemplate:\n%s", del.GetManifestYaml())
	}

	// The install record is gone, so a later sweep does nothing.
	left, err := st.ListInstalledTemplates(owner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	if len(left) != 0 {
		t.Fatalf("install record not removed: %+v", left)
	}
	_ = name
	_ = hash
}

// GC reclaims an unreferenced cross-team installed WFT: the backing body is owned by
// teamB (team-visible), installed on teamA's target. Owner-exact GetTemplate misses,
// so the team-visible fallback resolves the body and the template is deleted
// instead of leaking. With nil team ids (teams off / system path) the record is left
// in place.
func TestGCReclaimsTeamVisibleInstalledTemplate(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

	// teamB mints a backing WFT and publishes it team-visible. teamA does not own it.
	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: shared-v1\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n")
	name, _, err := st.ResolveOrMint("teamB", "shared", "hashB", body, nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	if err := st.SetVisibility("teamB", name, store.VisibilityTeam); err != nil {
		t.Fatalf("SetVisibility: %v", err)
	}

	// The install is recorded under teamA's own cluster target, mirroring what the
	// deploy path leaves behind when teamA deploys a run referencing teamB's WFT.
	if err := st.RecordTemplateInstall("teamA", "inst-1", "argo", name, "hashB", false); err != nil {
		t.Fatalf("RecordTemplateInstall: %v", err)
	}
	connID := servingConnector(t, st, "teamA", "inst-1", "argo")

	// Teams off / system path (nil team ids): owner-exact GetTemplate misses, so the
	// record is left in place.
	if err := s.gcInstalledTemplates("teamA", nil); err != nil {
		t.Fatalf("gcInstalledTemplates (nil teams): %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("GC with nil teams enqueued %d commands, want 0 (leaked, not reclaimed)", len(cmds))
	}
	if left, _ := st.ListInstalledTemplates("teamA"); len(left) != 1 {
		t.Fatalf("nil-teams GC must leave the record, have %+v", left)
	}

	// Caller is a member of teamB: the team-visible fallback resolves the body, so the
	// install is reclaimed: one DeleteResource enqueued and the record removed.
	if err := s.gcInstalledTemplates("teamA", []string{"teamB"}); err != nil {
		t.Fatalf("gcInstalledTemplates (teamB): %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 {
		t.Fatalf("GC enqueued %d commands, want 1 (delete)", len(cmds))
	}
	del := cmds[0].GetDeleteResource()
	if del == nil {
		t.Fatalf("command = %T, want DeleteResource", cmds[0].GetPayload())
	}
	if got := del.GetManifestYaml(); !bytes.Equal(got, body) {
		t.Fatalf("delete manifest is not teamB's WFT body:\n got %s\nwant %s", got, body)
	}
	if left, _ := st.ListInstalledTemplates("teamA"); len(left) != 0 {
		t.Fatalf("cross-team install not removed: %+v", left)
	}
}

// GC does not delete an installed WFT still referenced by one of the owner's
// workflows (the UsedBy reverse index is the ref-count source).
func TestGCKeepsReferencedTemplate(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	owner := "owner-x"

	name, _ := installedBackingTemplate(t, st, owner, "inst-1", "argo")
	connID := servingConnector(t, st, owner, "inst-1", "argo")

	// A workflow still references it, so UsedBy is non-empty.
	if err := st.RecordRefs("wf-1", owner, []string{name}); err != nil {
		t.Fatalf("RecordRefs: %v", err)
	}

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("GC enqueued %d commands, want 0 (still referenced)", len(cmds))
	}
	left, _ := st.ListInstalledTemplates(owner)
	if len(left) != 1 {
		t.Fatalf("referenced install must be kept, have %+v", left)
	}
}

// GC skips an installed WFT on a target that has a non-terminal run, even when no
// workflow references the name: a submitted Workflow still needs its backing WFT.
func TestGCSkipsActiveRunTemplate(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	owner := "owner-x"

	installedBackingTemplate(t, st, owner, "inst-1", "argo")
	connID := servingConnector(t, st, owner, "inst-1", "argo")

	// A PENDING run on the same target: nothing references the name via UsedBy, but
	// the in-flight run still needs it, so GC must spare it.
	if _, err := st.CreateRun(store.Run{
		OwnerID:        owner,
		ConnectorID:    connID,
		WorkflowID:     "wf-1",
		ArgoInstanceID: "inst-1",
		ArgoNamespace:  "argo",
		Phase:          "PENDING",
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("GC enqueued %d commands, want 0 (active run on target)", len(cmds))
	}
	left, _ := st.ListInstalledTemplates(owner)
	if len(left) != 1 {
		t.Fatalf("install under an active run must be kept, have %+v", left)
	}
}

// GC is a no-op when no registry is configured (Templates == nil), like the deploy
// path.
func TestGCNoOpWithoutRegistry(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	if err := s.gcInstalledTemplates("owner-x", nil); err != nil {
		t.Fatalf("gcInstalledTemplates with no registry: %v", err)
	}
}

// installedCatalogTemplate mints a backing WFT whose base is a real embedded
// catalog item id (so base-vN is catalog-backed), marks it vetted as the resolve
// seam does (catalog_resolve.go SetVetted), and records it installed on the target.
// Returns the minted name (e.g. "slack-post-message-v1").
func installedCatalogTemplate(t *testing.T, st *store.Memory, owner, argoInstanceID, namespace string) string {
	t.Helper()
	const catalogItemID = "slack-post-message" // a real id in catalog/bundle.json
	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: slack-post-message\nspec:\n  entrypoint: post\n  templates:\n    - name: post\n      container:\n        image: curlimages/curl:8\n")
	hash := "catalog-hash-1"
	name, _, err := st.ResolveOrMint(owner, catalogItemID, hash, body, nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	if err := st.SetVetted(owner, name, true); err != nil {
		t.Fatalf("SetVetted: %v", err)
	}
	if err := st.RecordTemplateInstall(owner, argoInstanceID, namespace, name, hash, false); err != nil {
		t.Fatalf("RecordTemplateInstall: %v", err)
	}
	return name
}

// (a) An unreferenced vetted template that is catalog-backed (base name matches an
// embedded catalog item id) is GC'd. The resolve seam vets every catalog base-vN, so
// a blanket vetted-skip would strand old catalog versions forever. The UsedBy and
// active-run guards protect the current version, not the vetted flag.
func TestGCDeletesUnreferencedCatalogBackedVettedTemplate(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	owner := "owner-x"

	name := installedCatalogTemplate(t, st, owner, "inst-1", "argo")
	connID := servingConnector(t, st, owner, "inst-1", "argo")

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}

	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetDeleteResource() == nil {
		t.Fatalf("GC enqueued %d commands, want 1 DeleteResource (orphaned catalog version)", len(cmds))
	}
	left, _ := st.ListInstalledTemplates(owner)
	if len(left) != 0 {
		t.Fatalf("orphaned catalog-backed install must be removed, have %+v", left)
	}
	_ = name
}

// (b) An unreferenced vetted template that is not catalog-backed (base name matches
// no catalog item id) is a user-promoted building block and is kept.
func TestGCKeepsUnreferencedUserVettedTemplate(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	owner := "owner-x"

	name, _ := installedBackingTemplate(t, st, owner, "inst-1", "argo") // base "backing", not in catalog
	if err := st.SetVetted(owner, name, true); err != nil {             // user-promoted (452.4)
		t.Fatalf("SetVetted: %v", err)
	}
	connID := servingConnector(t, st, owner, "inst-1", "argo")

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("GC enqueued %d commands, want 0 (user-vetted, not catalog-backed)", len(cmds))
	}
	left, _ := st.ListInstalledTemplates(owner)
	if len(left) != 1 {
		t.Fatalf("user-vetted non-catalog install must be kept, have %+v", left)
	}
}

// (c) A catalog-backed vetted template still referenced by a workflow (UsedBy
// non-empty) is kept: the ref-count guard holds without the vetted skip.
func TestGCKeepsReferencedCatalogBackedTemplate(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	owner := "owner-x"

	name := installedCatalogTemplate(t, st, owner, "inst-1", "argo")
	connID := servingConnector(t, st, owner, "inst-1", "argo")
	if err := st.RecordRefs("wf-1", owner, []string{name}); err != nil {
		t.Fatalf("RecordRefs: %v", err)
	}

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("GC enqueued %d commands, want 0 (catalog version still referenced)", len(cmds))
	}
	left, _ := st.ListInstalledTemplates(owner)
	if len(left) != 1 {
		t.Fatalf("referenced catalog-backed install must be kept, have %+v", left)
	}
}

// (d) A catalog-backed vetted template on a target with a non-terminal run is kept:
// the active-run guard protects it without the vetted skip.
func TestGCKeepsCatalogBackedTemplateWithActiveRun(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	owner := "owner-x"

	installedCatalogTemplate(t, st, owner, "inst-1", "argo")
	connID := servingConnector(t, st, owner, "inst-1", "argo")
	if _, err := st.CreateRun(store.Run{
		OwnerID:        owner,
		ConnectorID:    connID,
		WorkflowID:     "wf-1",
		ArgoInstanceID: "inst-1",
		ArgoNamespace:  "argo",
		Phase:          "RUNNING",
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("GC enqueued %d commands, want 0 (active run on target)", len(cmds))
	}
	left, _ := st.ListInstalledTemplates(owner)
	if len(left) != 1 {
		t.Fatalf("catalog-backed install under an active run must be kept, have %+v", left)
	}
}

// A run manifest is named for the run, so the workflow's own name does not decide
// what the Argo Workflow is called and two runs cannot collide.
func TestNameRunManifest(t *testing.T) {
	in := []byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: my-flow\nspec:\n  entrypoint: main\n")
	out, err := nameRunManifest(in, "abc123")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "name: my-flow-abc123") {
		t.Fatalf("expected name: my-flow-abc123, got:\n%s", s)
	}
	if strings.Contains(s, "generateName") {
		t.Fatalf("a generateName leaves the create unable to collide, got:\n%s", s)
	}
	// The rest of the manifest is preserved.
	if !strings.Contains(s, "entrypoint: main") {
		t.Fatalf("spec must be preserved, got:\n%s", s)
	}
}

// injectRunPodLabels stamps the workflow + owner ids onto spec.podMetadata.labels
// so the Vector -> Loki pipeline can label log streams to match LokiLogSource.
func TestInjectRunPodLabels(t *testing.T) {
	in := []byte("kind: Workflow\nspec:\n  entrypoint: main\n")
	out, err := injectRunPodLabels(in, "wf123", "owner456")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "dagweave.io/workflow-id: wf123") {
		t.Fatalf("workflow-id label missing:\n%s", s)
	}
	if !strings.Contains(s, "dagweave.io/owner-id: owner456") {
		t.Fatalf("owner-id label missing:\n%s", s)
	}
	if !strings.Contains(s, "podMetadata") {
		t.Fatalf("podMetadata missing:\n%s", s)
	}
}

// Existing podMetadata labels are preserved alongside the injected ids.
func TestInjectRunPodLabelsPreserves(t *testing.T) {
	in := []byte("kind: Workflow\nspec:\n  entrypoint: main\n  podMetadata:\n    labels:\n      team: blue\n")
	out, err := injectRunPodLabels(in, "wf1", "own1")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "team: blue") || !strings.Contains(s, "dagweave.io/workflow-id: wf1") {
		t.Fatalf("existing label not preserved alongside injected ids:\n%s", s)
	}
}

// An imported Workflow that used generateName compiles to generateName and no
// name. It is left alone, the one dispatch shape that cannot collide however it is
// redelivered.
func TestNameRunManifestReplacesAnImportedGenerateName(t *testing.T) {
	in := []byte("kind: Workflow\nmetadata:\n  generateName: already-\nspec:\n  entrypoint: main\n")
	out, err := nameRunManifest(in, "abc123")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "generateName") {
		t.Fatalf("the imported generateName survived, so this run's create still cannot collide:\n%s", s)
	}
	if !strings.Contains(s, "name: already-abc123") {
		t.Fatalf("expected name: already-abc123, got:\n%s", s)
	}
}

// Argo copies a Workflow's name into a label on every pod it creates, and a label
// value stops at 63 characters. A name past that does not lose the label, it stops
// the run, so the prefix gives way and the run id stays.
func TestNameRunManifestFitsInALabel(t *testing.T) {
	runID := strings.Repeat("a", 32)
	long := strings.Repeat("workflow-", 12)
	in := []byte("kind: Workflow\nmetadata:\n  name: " + long + "\n")
	out, err := nameRunManifest(in, runID)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("parse: %v\n%s", err, out)
	}
	if len(doc.Metadata.Name) > 63 {
		t.Fatalf("the Workflow name is %d characters, so every pod it creates is refused: %q", len(doc.Metadata.Name), doc.Metadata.Name)
	}
	if !strings.HasSuffix(doc.Metadata.Name, "-"+runID) {
		t.Fatalf("the run id was cut instead of the prefix, which is what makes two runs one Workflow: %q", doc.Metadata.Name)
	}
}

// --- Runtime parameter merge ---

// mergeRunParameters with no params returns the manifest byte-for-byte unchanged,
// so a param-free dispatch is unaffected.
func TestMergeRunParametersEmptyIsByteIdentical(t *testing.T) {
	in := []byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: wf\nspec:\n  entrypoint: main\n")
	for _, params := range []map[string]string{nil, {}} {
		out, err := mergeRunParameters(in, params)
		if err != nil {
			t.Fatalf("mergeRunParameters(%v): %v", params, err)
		}
		if !bytes.Equal(out, in) {
			t.Fatalf("empty params changed manifest:\n got %q\nwant %q", out, in)
		}
	}
}

// mergeRunParameters appends new params to a manifest that has no arguments yet,
// creating spec.arguments.parameters.
func TestMergeRunParametersAppendsNew(t *testing.T) {
	in := []byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: wf\nspec:\n  entrypoint: main\n")
	out, err := mergeRunParameters(in, map[string]string{"branch": "feature", "env": "prod"})
	if err != nil {
		t.Fatalf("mergeRunParameters: %v", err)
	}
	got := paramMapFromManifest(t, out)
	if got["branch"] != "feature" || got["env"] != "prod" {
		t.Fatalf("appended params = %+v, want branch=feature env=prod", got)
	}
}

// mergeRunParameters overrides an existing parameter by name and appends new ones,
// leaving untouched defaults in place, like Argo's submit-over-default merge.
func TestMergeRunParametersOverridesExistingAndAppends(t *testing.T) {
	in := []byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: wf\nspec:\n  entrypoint: main\n  arguments:\n    parameters:\n      - name: branch\n        value: main\n      - name: keep\n        value: default\n")
	out, err := mergeRunParameters(in, map[string]string{"branch": "feature", "extra": "x"})
	if err != nil {
		t.Fatalf("mergeRunParameters: %v", err)
	}
	got := paramMapFromManifest(t, out)
	if got["branch"] != "feature" {
		t.Fatalf("branch = %q, want overridden to feature", got["branch"])
	}
	if got["keep"] != "default" {
		t.Fatalf("keep = %q, want untouched default", got["keep"])
	}
	if got["extra"] != "x" {
		t.Fatalf("extra = %q, want appended x", got["extra"])
	}
	if len(got) != 3 {
		t.Fatalf("param count = %d, want 3 (branch overridden, keep, extra): %+v", len(got), got)
	}
}

// paramMapFromManifest decodes spec.arguments.parameters of a compiled Workflow
// manifest into a name->value map for assertions.
func paramMapFromManifest(t *testing.T, manifest []byte) map[string]string {
	t.Helper()
	var doc struct {
		Spec struct {
			Arguments struct {
				Parameters []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"parameters"`
			} `json:"arguments"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatalf("unmarshal manifest: %v\n%s", err, manifest)
	}
	m := make(map[string]string, len(doc.Spec.Arguments.Parameters))
	for _, p := range doc.Spec.Arguments.Parameters {
		m[p.Name] = p.Value
	}
	return m
}

// TestDispatchRunRecordsTheSubmittedManifest: what the run row keeps has to be the
// bytes that went on the wire, not a re-render of the workflow, which is edited in
// place and would compare a past run against a definition it never ran.
func TestDispatchRunRecordsTheSubmittedManifest(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	runID, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "",
		nil, map[string]string{"env": "prod"}, nil, false, nil)
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("dispatch = %d commands, want 1 SubmitWorkflow", len(cmds))
	}
	sent := string(cmds[0].GetSubmitWorkflow().GetManifestYaml())

	run, err := st.GetRun(runID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Manifest != sent {
		t.Fatalf("stored manifest differs from what was submitted:\nstored:\n%s\nsent:\n%s", run.Manifest, sent)
	}
	if !strings.Contains(run.Manifest, "prod") {
		t.Fatalf("stored manifest lost the runtime parameter: %s", run.Manifest)
	}
}

// TestDispatchRunStampsTheIRHash: two runs of the same workflow carry the same
// definition hash, and a run dispatched after the workflow was edited carries a
// different one. That is the only way the diff can name the definition once
// workflows.ir has been overwritten.
func TestDispatchRunStampsTheIRHash(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}

	irJSON, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(irJSON, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	dispatch := func() store.Run {
		t.Helper()
		runID, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil)
		if err != nil {
			t.Fatalf("dispatchRun: %v", err)
		}
		run, err := st.GetRun(runID, store.GlobalOwner)
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		return run
	}

	first := dispatch()
	want, err := compiler.IRContentHash(irJSON)
	if err != nil {
		t.Fatalf("IRContentHash: %v", err)
	}
	if first.IRHash != want {
		t.Fatalf("stamped hash = %q, want the hash of the stored IR %q", first.IRHash, want)
	}

	second := dispatch()
	if second.IRHash != first.IRHash {
		t.Fatalf("two runs of an untouched workflow hashed %q and %q", first.IRHash, second.IRHash)
	}
	if _, ok := changeFor(diffRuns(first, second), "definition", "workflow definition"); ok {
		t.Fatal("the diff called an untouched workflow edited")
	}

	edited := []byte(strings.Replace(string(irJSON), "updated by workflow", "rewritten by hand", 1))
	if bytes.Equal(edited, irJSON) {
		t.Fatal("the test data no longer contains the script the edit rewrites")
	}
	if err := st.Update(wfID, store.GlobalOwner, edited, "hello-world", ""); err != nil {
		t.Fatalf("Update workflow: %v", err)
	}

	third := dispatch()
	if third.IRHash == second.IRHash {
		t.Fatalf("editing the workflow left the hash at %q", third.IRHash)
	}
	c, ok := changeFor(diffRuns(second, third), "definition", "workflow definition")
	if !ok {
		t.Fatal("the diff did not report the edit the two hashes record")
	}
	if c.From != second.IRHash[:12] || c.To != third.IRHash[:12] {
		t.Fatalf("definition change = %+v, want the two short hashes", c)
	}
}

// dispatchRun threads runtime params through to the submitted Workflow manifest's
// spec.arguments.parameters; a param-free dispatch of the same workflow submits a
// manifest with no injected parameters.
func TestDispatchRunMergesParams(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	// With params: they land in the submitted Workflow's spec.arguments.parameters.
	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, map[string]string{"branch": "feature", "env": "prod"}, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun (with params): %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("with-params dispatch = %d commands, want 1 SubmitWorkflow", len(cmds))
	}
	got := paramMapFromManifest(t, cmds[0].GetSubmitWorkflow().GetManifestYaml())
	if got["branch"] != "feature" || got["env"] != "prod" {
		t.Fatalf("submitted params = %+v, want branch=feature env=prod", got)
	}

	// Without params: the submitted manifest carries no injected parameters.
	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun (no params): %v", err)
	}
	cmds = dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("no-params dispatch = %d commands, want 1 SubmitWorkflow", len(cmds))
	}
	if got := paramMapFromManifest(t, cmds[0].GetSubmitWorkflow().GetManifestYaml()); len(got) != 0 {
		t.Fatalf("no-params dispatch injected parameters: %+v", got)
	}
}

// A test run (the builder's sample-data panel) is a normal run carrying the
// caller's sample params: POST /run with {"test":true,"params":{…}} records the
// run's source as "test" (not "manual") and still merges the params into the
// submitted Workflow's spec.arguments.parameters, so the run is labelled a test
// everywhere while executing like a manual run.
func TestRunWorkflowTestMarkerRecordsSourceAndMergesParams(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	var runResp struct {
		RunID string `json:"runId"`
	}
	body := []byte(`{"connectorId":"` + connID + `","namespace":"argo","test":true,"params":{"region":"eu-west"}}`)
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", body, http.StatusOK, &runResp)
	if runResp.RunID == "" {
		t.Fatal("test run returned empty runId")
	}

	// The submitted Workflow carries the sample param at spec.arguments.parameters.
	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("test dispatch = %d commands, want 1 SubmitWorkflow", len(cmds))
	}
	if got := paramMapFromManifest(t, cmds[0].GetSubmitWorkflow().GetManifestYaml()); got["region"] != "eu-west" {
		t.Fatalf("submitted params = %+v, want region=eu-west", got)
	}

	// The run is a first-class test: Run.Test is set (the marker the code checks) and
	// source "test" labels it for display.
	stored, err := st.GetRun(runResp.RunID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if !stored.Test {
		t.Fatalf("stored run Test = false, want true (first-class test marker)")
	}
	if stored.Source != store.RunSourceTest {
		t.Fatalf("stored run source = %q, want test", stored.Source)
	}

	// Test runs are hidden from the real Executions history by default, and surface
	// only with ?includeTest=true.
	var hidden []runSummary
	getJSON(t, srv.URL+"/api/runs", &hidden)
	if len(hidden) != 0 {
		t.Fatalf("default run list leaked the test run: %+v", hidden)
	}
	var shown []runSummary
	getJSON(t, srv.URL+"/api/runs?includeTest=true", &shown)
	if len(shown) != 1 || shown[0].ID != runResp.RunID || shown[0].Source != "test" {
		t.Fatalf("includeTest run list = %+v, want the one test run", shown)
	}
}

// TestRerunRedispatchesWithOriginalParams guards the rerun path: POST
// /api/runs/{id}/rerun re-dispatches the same workflow with the original run's
// connector/namespace and runtime parameters, returning a fresh run id, so an author
// who fixed a failure can retry without re-entering anything.
func TestRerunRedispatchesWithOriginalParams(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	// Original run: a manual run carrying a runtime param.
	var first struct {
		RunID string `json:"runId"`
	}
	body := []byte(`{"connectorId":"` + connID + `","namespace":"argo","argoInstanceId":"inst-1","params":{"branch":"feature"}}`)
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", body, http.StatusOK, &first)
	if first.RunID == "" {
		t.Fatal("original run returned empty runId")
	}
	// Drain the original dispatch so the buffer holds only the rerun's command next.
	if cmds := dispatcher.drain(connID); len(cmds) != 1 {
		t.Fatalf("original dispatch = %d commands, want 1", len(cmds))
	}

	// Re-run it: a fresh run id, and the same param lands in the submitted manifest.
	var second struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/runs/"+first.RunID+"/rerun", nil, http.StatusOK, &second)
	if second.RunID == "" || second.RunID == first.RunID {
		t.Fatalf("rerun runId = %q (original %q), want a fresh id", second.RunID, first.RunID)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("rerun dispatch = %d commands, want 1 SubmitWorkflow", len(cmds))
	}
	if got := paramMapFromManifest(t, cmds[0].GetSubmitWorkflow().GetManifestYaml()); got["branch"] != "feature" {
		t.Fatalf("rerun submitted params = %+v, want branch=feature", got)
	}

	// The rerun is a fresh manual run against the same connector.
	newRun, err := st.GetRun(second.RunID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun rerun: %v", err)
	}
	if newRun.WorkflowID != wfID || newRun.ConnectorID != connID || newRun.ArgoNamespace != "argo" {
		t.Fatalf("rerun run = %+v, want workflow=%s connector=%s ns=argo", newRun, wfID, connID)
	}
	if newRun.Source != "manual" {
		t.Fatalf("rerun source = %q, want manual", newRun.Source)
	}
}

// TestRerunTestRunStaysTest confirms a rerun of a test run stays a test (so it
// remains quota-exempt / metrics-excluded), not a manual run.
func TestRerunTestRunStaysTest(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	var first struct {
		RunID string `json:"runId"`
	}
	body := []byte(`{"connectorId":"` + connID + `","namespace":"argo","test":true}`)
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", body, http.StatusOK, &first)
	dispatcher.drain(connID)

	var second struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/runs/"+first.RunID+"/rerun", nil, http.StatusOK, &second)
	newRun, err := st.GetRun(second.RunID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun rerun: %v", err)
	}
	if newRun.Source != store.RunSourceTest {
		t.Fatalf("rerun-of-test source = %q, want %q", newRun.Source, store.RunSourceTest)
	}
	if !newRun.Test {
		t.Fatalf("rerun-of-test Test = false, want true (stays quota-exempt / metrics-excluded)")
	}
}

// TestRerunMissingWorkflowErrorsCleanly confirms a rerun of a run whose workflow no
// longer exists returns a clean 404 and does not crash or hang.
func TestRerunMissingWorkflowErrorsCleanly(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	// A run row whose workflow was since deleted (never existed in the store).
	runID, err := st.CreateRun(store.Run{
		OwnerID:       store.GlobalOwner,
		ConnectorID:   connID,
		WorkflowID:    "gone",
		ArgoNamespace: "argo",
		Phase:         "FAILED",
		Source:        "manual",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	postStatus(t, srv.URL+"/api/runs/"+runID+"/rerun", nil, http.StatusNotFound)
}

// TestListRunsHandlerPaging guards the run list paging: GET /api/runs honors ?limit
// and ?offset, applies the default page size when no limit is given, and caps a
// huge limit so the endpoint cannot full-scan the owner's runs.
func TestListRunsHandlerPaging(t *testing.T) {
	st := store.NewMemory()
	base := time.Now()
	for i := 0; i < 205; i++ {
		st.CreateRun(store.Run{OwnerID: "", WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: base.Add(-time.Duration(i) * time.Second)})
	}
	srv := httptest.NewServer((&Server{Store: st, Runs: st, Dispatcher: NewDispatcher()}).Handler())
	defer srv.Close()

	get := func(qs string) []runSummary {
		t.Helper()
		resp, err := http.Get(srv.URL + "/api/runs" + qs)
		if err != nil {
			t.Fatalf("GET %s: %v", qs, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d", qs, resp.StatusCode)
		}
		var out []runSummary
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", qs, err)
		}
		return out
	}

	if n := len(get("?limit=10")); n != 10 {
		t.Fatalf("?limit=10: got %d rows, want 10", n)
	}
	if n := len(get("")); n != 50 {
		t.Fatalf("no limit: got %d rows, want default 50", n)
	}
	if n := len(get("?limit=1000")); n != 200 {
		t.Fatalf("?limit=1000: got %d rows, want cap 200", n)
	}

	// offset windows do not overlap, newest first.
	p1 := get("?limit=5&offset=0")
	p2 := get("?limit=5&offset=5")
	if len(p1) != 5 || len(p2) != 5 {
		t.Fatalf("offset pages: p1=%d p2=%d, want 5 and 5", len(p1), len(p2))
	}
	if p1[4].ID == p2[0].ID {
		t.Fatalf("offset pages overlap at the boundary")
	}
	if !p1[0].CreatedAt.After(p1[4].CreatedAt) {
		t.Fatalf("not newest-first within a page: %+v", p1)
	}
}

// TestListWorkflowRunsHandlerPageCap is the same ceiling on the drill-down list,
// which had its own clamp without the ceiling. The store table in
// store/run_page_test.go holds the clamp; this holds the query string reaching it,
// and the crash: an uncapped limit near MaxInt overflows offset+limit and drops the
// connection mid-response.
func TestListWorkflowRunsHandlerPageCap(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "nightly-warehouse-load", "", "")
	base := time.Now()
	for i := 0; i < 205; i++ {
		st.CreateRun(store.Run{OwnerID: "", WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: base.Add(-time.Duration(i) * time.Second)})
	}
	srv := httptest.NewServer((&Server{Store: st, Runs: st, Dispatcher: NewDispatcher()}).Handler())
	defer srv.Close()

	get := func(t *testing.T, qs string) []runSummary {
		t.Helper()
		resp, err := http.Get(srv.URL + "/api/workflows/" + wf + "/runs" + qs)
		if err != nil {
			t.Fatalf("GET %s: %v; a request that never comes back is the handler dying, not a page size", qs, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d, want 200", qs, resp.StatusCode)
		}
		var out []runSummary
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", qs, err)
		}
		return out
	}

	for _, tc := range []struct {
		name string
		qs   string
		want int
		why  string
	}{
		{"the page the browser asks for arrives whole", "?limit=25", 25,
			"ExecutionsModal pages this list 25 at a time, so a clamp that caps the ceiling by capping everything is the other way to break it"},
		{"a limit off the query string is capped", "?limit=1000", 200,
			"the number is the caller's and nothing between here and the SELECT bounds it but the store clamp"},
		{"the largest int there is, is capped too", "?limit=9223372036854775807&offset=1", 200,
			"uncapped this wraps offset+limit past zero, and the reply is a dropped connection rather than a large page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(get(t, tc.qs)); got != tc.want {
				t.Fatalf("GET /api/workflows/{id}/runs%s returned %d rows, want %d; %s", tc.qs, got, tc.want, tc.why)
			}
		})
	}
}

// TestRunDetailNodeTraceTemplate checks the run view hands the browser a trace
// deep-link for the connection that served the run, with the workflow's own
// identity filled in and only {nodeId} left. A run on an instance whose
// ArgoConnection names no trace backend gets nothing.
func TestRunDetailNodeTraceTemplate(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	connID, _, err := st.CreateConnector(store.GlobalOwner, "prod")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	const tmpl = "https://jaeger.test/search?service=argo&tags=%7B%22namespace%22%3A%22{namespace}%22%2C%22name%22%3A%22{name}%22%2C%22node_id%22%3A%22{nodeId}%22%7D"
	err = st.TouchHeartbeat(connID, "v1", []store.ServedInstance{
		{ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true, TraceURLTemplate: tmpl},
		{ArgoInstanceID: "inst-2", Namespace: "argo-b", Healthy: true},
	}, nil, store.ConnectorStatusOnline)
	if err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}

	newRun := func(instance, namespace string) string {
		t.Helper()
		id, err := st.CreateRun(store.Run{
			OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: "wf-1",
			ArgoInstanceID: instance, ArgoNamespace: namespace, ArgoName: "hello-world-abc12",
			Phase: "SUCCEEDED",
		})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		return id
	}

	var traced runDetail
	getJSON(t, srv.URL+"/api/runs/"+newRun("inst-1", "argo"), &traced)
	want := "https://jaeger.test/search?service=argo&tags=%7B%22namespace%22%3A%22argo%22%2C%22name%22%3A%22hello-world-abc12%22%2C%22node_id%22%3A%22{nodeId}%22%7D"
	if traced.NodeTraceURLTemplate != want {
		t.Errorf("nodeTraceUrlTemplate =\n%q\nwant\n%q", traced.NodeTraceURLTemplate, want)
	}

	var untraced runDetail
	getJSON(t, srv.URL+"/api/runs/"+newRun("inst-2", "argo-b"), &untraced)
	if untraced.NodeTraceURLTemplate != "" {
		t.Errorf("instance with no trace backend got %q, want empty", untraced.NodeTraceURLTemplate)
	}
}

// TestRunDetailWholeRunTrace checks the run view offers a link to the run's own
// span as well as to each step's, resolved in full because Argo's workflow span
// carries no node id for the browser to fill in.
func TestRunDetailWholeRunTrace(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	connID, _, err := st.CreateConnector(store.GlobalOwner, "prod")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	const tmpl = "https://tempo.test/explore?q=%7Bnamespace%3D%22{namespace}%22%2Cname%3D%22{name}%22%7D"
	err = st.TouchHeartbeat(connID, "v1", []store.ServedInstance{{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		WorkflowTraceURLTemplate: tmpl, TracingState: store.TracingEnabled,
	}}, nil, store.ConnectorStatusOnline)
	if err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	runID, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: "wf-1",
		ArgoInstanceID: "inst-1", ArgoNamespace: "argo", ArgoName: "hello-world-abc12",
		Phase: "SUCCEEDED",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	var detail runDetail
	getJSON(t, srv.URL+"/api/runs/"+runID, &detail)
	want := "https://tempo.test/explore?q=%7Bnamespace%3D%22argo%22%2Cname%3D%22hello-world-abc12%22%7D"
	if detail.RunTraceURL != want {
		t.Errorf("runTraceUrl =\n%q\nwant\n%q", detail.RunTraceURL, want)
	}
	if strings.Contains(detail.RunTraceURL, "{") {
		t.Errorf("runTraceUrl %q still holds a placeholder; it is meant to be a finished URL", detail.RunTraceURL)
	}
	if detail.TracingState != store.TracingEnabled {
		t.Errorf("tracingState = %q, want it carried through from the heartbeat", detail.TracingState)
	}
}

// TestRunDetailWithheldWhenArgoIsNotTracing: a connection the connector caught not
// tracing serves no links at all, however the operator configured its templates.
// They would send someone to a backend holding nothing for this run.
func TestRunDetailWithheldWhenArgoIsNotTracing(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	connID, _, err := st.CreateConnector(store.GlobalOwner, "prod")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	err = st.TouchHeartbeat(connID, "v1", []store.ServedInstance{
		{
			ArgoInstanceID: "inst-off", Namespace: "argo", Healthy: true,
			TraceURLTemplate:         "https://jaeger.test/search?tags={nodeId}",
			WorkflowTraceURLTemplate: "https://jaeger.test/search?tags={name}",
			TracingState:             store.TracingDisabled,
		},
		{
			ArgoInstanceID: "inst-quiet", Namespace: "argo-b", Healthy: true,
			TraceURLTemplate: "https://jaeger.test/search?tags={nodeId}",
		},
	}, nil, store.ConnectorStatusOnline)
	if err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	newRun := func(instance, namespace string) string {
		t.Helper()
		id, err := st.CreateRun(store.Run{
			OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: "wf-1",
			ArgoInstanceID: instance, ArgoNamespace: namespace, ArgoName: "hello-world-abc12",
			Phase: "SUCCEEDED",
		})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		return id
	}

	var off runDetail
	getJSON(t, srv.URL+"/api/runs/"+newRun("inst-off", "argo"), &off)
	if off.NodeTraceURLTemplate != "" || off.RunTraceURL != "" {
		t.Errorf("tracing is off but got node=%q run=%q, want neither", off.NodeTraceURLTemplate, off.RunTraceURL)
	}
	if off.TracingState != store.TracingDisabled {
		t.Errorf("tracingState = %q, want disabled so the viewer can say why", off.TracingState)
	}

	// No verdict is not a verdict of off: an older connector reports nothing here.
	var quiet runDetail
	getJSON(t, srv.URL+"/api/runs/"+newRun("inst-quiet", "argo-b"), &quiet)
	if quiet.NodeTraceURLTemplate == "" {
		t.Error("instance with no tracing verdict lost its link, want it kept")
	}
	if quiet.TracingState != "" {
		t.Errorf("tracingState = %q, want empty", quiet.TracingState)
	}
}
