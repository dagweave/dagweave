package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// TestOuterHandlerRoutesConnector proves OuterHandler mounts the
// Connect endpoints and leaves the /api surface reachable. Auth is enabled so
// csrf wraps the app handler, and the connector RPC must still get through
// (bearer-auth, not the browser CSRF header), returning the stub's Unimplemented
// rather than a csrf rejection.
func TestOuterHandlerRoutesConnector(t *testing.T) {
	as := auth.NewMemoryStore()
	st := store.NewMemory()
	s := &Server{
		Store:      st,
		Connectors: st,
		Auth: &Auth{
			Sessions: auth.NewSessions(as, 0),
			Store:    as,
		},
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, NewDispatcher(), nil)))
	defer srv.Close()

	// Connect endpoint is mounted and bypasses csrf: an empty-token Enroll reaches
	// the handler and is rejected with Unauthenticated (a csrf rejection would be a
	// 403, not a Connect error code).
	client := connectorv1connect.NewEnrollmentServiceClient(http.DefaultClient, srv.URL)
	_, err := client.Enroll(context.Background(), connect.NewRequest(&connectorv1.EnrollRequest{}))
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("Enroll code = %v, want %v (err=%v)", got, connect.CodeUnauthenticated, err)
	}

	// The /api surface still works through the outer handler.
	resp, err := http.Get(srv.URL + "/api/config")
	if err != nil {
		t.Fatalf("GET /api/config: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/config status = %d, want 200", resp.StatusCode)
	}
}

// TestStatusUpdateToPatchMapsNodeResources proves a NodeStatus
// carrying pod-spec requests/limits maps onto the stored runNode's resources,
// while a node without resources (a non-pod DAG/steps node) stays nil.
func TestStatusUpdateToPatchMapsNodeResources(t *testing.T) {
	msg := &connectorv1.StatusUpdate{
		Nodes: []*connectorv1.NodeStatus{
			{
				Id:    "n1",
				Name:  "echo",
				Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
				Resources: &connectorv1.NodeResources{
					Requests: &connectorv1.ResourceQuantities{Cpu: "100m", Memory: "128Mi"},
					Limits:   &connectorv1.ResourceQuantities{Cpu: "250m", Memory: "256Mi"},
				},
			},
			{Id: "n2", Name: "dag"},
		},
	}

	u := statusUpdateToPatch(msg)

	var nodes []runNode
	if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
		t.Fatalf("unmarshal nodes: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes len = %d, want 2", len(nodes))
	}

	r := nodes[0].Resources
	if r == nil || r.Requests == nil || r.Requests.CPU != "100m" || r.Requests.Memory != "128Mi" {
		t.Fatalf("node0 requests = %+v, want cpu=100m mem=128Mi", r)
	}
	if r.Limits == nil || r.Limits.CPU != "250m" || r.Limits.Memory != "256Mi" {
		t.Fatalf("node0 limits = %+v, want cpu=250m mem=256Mi", r.Limits)
	}
	if r.Usage != nil {
		t.Fatalf("node0 usage = %+v, want nil (usage is Phase 2)", r.Usage)
	}
	if nodes[1].Resources != nil {
		t.Fatalf("node1 resources = %+v, want nil (non-pod node)", nodes[1].Resources)
	}
}

// TestStatusUpdateToPatchMapsNodeTimestamps proves a NodeStatus carrying
// Argo's per-node started_at/finished_at maps onto the stored runNode, a running
// node reports only started_at, and a node from an older connector (no timestamps
// at all) still maps cleanly with both left nil.
func TestStatusUpdateToPatchMapsNodeTimestamps(t *testing.T) {
	start := time.Unix(1700000000, 0).UTC()
	finish := time.Unix(1700000600, 0).UTC()
	msg := &connectorv1.StatusUpdate{
		Nodes: []*connectorv1.NodeStatus{
			{
				Id:         "done",
				Name:       "echo",
				Phase:      connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
				StartedAt:  timestamppb.New(start),
				FinishedAt: timestamppb.New(finish),
			},
			{
				Id:        "running",
				Name:      "sleep",
				Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
				StartedAt: timestamppb.New(start),
			},
			// Older connector: phase only, no timestamps.
			{Id: "legacy", Name: "old", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_PENDING},
		},
	}

	u := statusUpdateToPatch(msg)

	var nodes []runNode
	if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
		t.Fatalf("unmarshal nodes: %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("nodes len = %d, want 3", len(nodes))
	}

	if nodes[0].StartedAt == nil || !nodes[0].StartedAt.Equal(start) {
		t.Errorf("done.startedAt = %v, want %v", nodes[0].StartedAt, start)
	}
	if nodes[0].FinishedAt == nil || !nodes[0].FinishedAt.Equal(finish) {
		t.Errorf("done.finishedAt = %v, want %v", nodes[0].FinishedAt, finish)
	}
	if nodes[1].StartedAt == nil || !nodes[1].StartedAt.Equal(start) {
		t.Errorf("running.startedAt = %v, want %v", nodes[1].StartedAt, start)
	}
	if nodes[1].FinishedAt != nil {
		t.Errorf("running.finishedAt = %v, want nil (still running)", nodes[1].FinishedAt)
	}
	if nodes[2].StartedAt != nil || nodes[2].FinishedAt != nil {
		t.Errorf("legacy node timestamps = %v / %v, want nil/nil (backward compat)", nodes[2].StartedAt, nodes[2].FinishedAt)
	}
}

// TestHeartbeatSelfUpdateDirective checks that the
// heartbeat carries a self-update directive only when a target is configured, the
// connector is behind, and it is enrolled; otherwise nothing.
func TestHeartbeatSelfUpdateDirective(t *testing.T) {
	st := store.NewMemory()
	id, _, err := st.CreateConnector("owner", "c1")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(id, []byte("pub"), "cluster", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	pid, _, err := st.CreateConnector("owner", "pending") // never enrolled
	if err != nil {
		t.Fatalf("CreateConnector pending: %v", err)
	}

	beat := func(svc *ConnectorService, cid, reported string) *connectorv1.Directives {
		t.Helper()
		ctx := contextWithConnectorID(context.Background(), cid)
		resp, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{ConnectorVersion: reported}))
		if err != nil {
			t.Fatalf("Heartbeat: %v", err)
		}
		return resp.Msg.GetDirectives()
	}

	withTarget := NewConnectorService(st, st, NewDispatcher(), nil)
	withTarget.TargetVersion = "v2"

	if d := beat(withTarget, id, "v1"); d == nil || d.GetRequestedUpdateVersion() != "v2" {
		t.Errorf("behind+enrolled: want directive v2, got %v", d)
	}
	if d := beat(withTarget, id, "v2"); d != nil {
		t.Errorf("already at target: want nil, got %v", d)
	}
	if d := beat(withTarget, pid, "v1"); d != nil {
		t.Errorf("pending connector: want nil, got %v", d)
	}

	noTarget := NewConnectorService(st, st, NewDispatcher(), nil)
	if d := beat(noTarget, id, "v1"); d != nil {
		t.Errorf("no target configured: want nil, got %v", d)
	}
}

// TestHeartbeatRecordsClusterVersions proves the versions the connector detected
// survive the heartbeat onto the connector record, which is what the connection
// page reads. A connector that reports nothing leaves them empty, and empty has
// to stay empty: reading it as an old cluster would gate controls against a
// user whose cluster can honour them perfectly well.
func TestHeartbeatRecordsClusterVersions(t *testing.T) {
	st := store.NewMemory()
	id, _, err := st.CreateConnector("owner", "c1")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(id, []byte("pub"), "cluster", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	ctx := contextWithConnectorID(context.Background(), id)

	if _, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v1",
		ServedInstances: []*connectorv1.ServedInstance{{
			ArgoInstanceId:    "argo-a",
			Namespace:         "argo",
			Healthy:           true,
			ArgoVersion:       "v4.0.7",
			KubernetesVersion: "v1.31.2",
			ArgoVersionSource: "controller-metric",
			DraApiState:       connectorv1.DraApiState_DRA_API_STATE_SERVED,
			DraApiVersion:     "v1",
		}},
	})); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	c, err := st.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if len(c.ServedInstances) != 1 {
		t.Fatalf("servedInstances = %+v", c.ServedInstances)
	}
	if c.ServedInstances[0].ArgoVersion != "v4.0.7" {
		t.Errorf("argoVersion = %q, want v4.0.7", c.ServedInstances[0].ArgoVersion)
	}
	if c.ServedInstances[0].KubernetesVersion != "v1.31.2" {
		t.Errorf("kubernetesVersion = %q, want v1.31.2", c.ServedInstances[0].KubernetesVersion)
	}
	if c.ServedInstances[0].ArgoVersionSource != "controller-metric" {
		t.Errorf("argoVersionSource = %q, want controller-metric", c.ServedInstances[0].ArgoVersionSource)
	}
	// The pair the claims verdict reads: the state decides, the version qualifies it.
	if c.ServedInstances[0].DRAAPIState != store.DRAServed || c.ServedInstances[0].DRAAPIVersion != "v1" {
		t.Errorf("dra = %q/%q, want served/v1", c.ServedInstances[0].DRAAPIState, c.ServedInstances[0].DRAAPIVersion)
	}

	// A pre-metric verdict dates the install and carries no number of its own.
	if _, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v1",
		ServedInstances: []*connectorv1.ServedInstance{{
			ArgoInstanceId: "argo-a", Namespace: "argo", Healthy: true,
			ArgoVersionSource: "pre-metric",
		}},
	})); err != nil {
		t.Fatalf("Heartbeat (pre-metric): %v", err)
	}
	c, err = st.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if c.ServedInstances[0].ArgoVersion != "" || c.ServedInstances[0].ArgoVersionSource != "pre-metric" {
		t.Errorf("pre-metric should carry a source and no version, got %+v", c.ServedInstances[0])
	}

	// An older connector reports no versions, on an instance nothing was read on.
	if _, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v1",
		ServedInstances: []*connectorv1.ServedInstance{{
			ArgoInstanceId: "argo-b", Namespace: "data-platform", Healthy: true,
		}},
	})); err != nil {
		t.Fatalf("Heartbeat (old connector): %v", err)
	}
	c, err = st.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if c.ServedInstances[0].ArgoVersion != "" || c.ServedInstances[0].KubernetesVersion != "" ||
		c.ServedInstances[0].ArgoVersionSource != "" {
		t.Errorf("silent connector should leave versions empty, got %+v", c.ServedInstances[0])
	}
	// Read as "absent" this would refuse every device claim behind an older connector.
	if c.ServedInstances[0].DRAAPIState != "" {
		t.Errorf("silent connector reported DRA state %q, want no verdict", c.ServedInstances[0].DRAAPIState)
	}
}

// TestHeartbeatKeepsArgoVersionAcrossASilentScan covers a beat that read no
// version arriving after one that read 4.1. The connector scrapes the controller's
// metrics port live on every beat, so a port it cannot reach, with no argoexec pod
// left to read either, reports nothing at all. Store that over the number and the
// editor tells a user on 4.1 that their cluster reported no Argo version, and
// argoBelow41 loses the number it would have judged the cluster by. Anything the
// connector did read still replaces what is on record.
func TestHeartbeatKeepsArgoVersionAcrossASilentScan(t *testing.T) {
	st := store.NewMemory()
	id, _, err := st.CreateConnector("owner", "c1")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(id, []byte("pub"), "cluster", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	ctx := contextWithConnectorID(context.Background(), id)

	beat := func(served ...*connectorv1.ServedInstance) []store.ServedInstance {
		t.Helper()
		if _, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{
			ConnectorVersion: "v1",
			ServedInstances:  served,
		})); err != nil {
			t.Fatalf("Heartbeat: %v", err)
		}
		c, err := st.GetConnectorByID(id)
		if err != nil {
			t.Fatalf("GetConnectorByID: %v", err)
		}
		if len(c.ServedInstances) != len(served) {
			t.Fatalf("servedInstances = %+v", c.ServedInstances)
		}
		return c.ServedInstances
	}
	instance := func(namespace, version, source string) *connectorv1.ServedInstance {
		return &connectorv1.ServedInstance{
			ArgoInstanceId:    "argo-a",
			Namespace:         namespace,
			Healthy:           true,
			ArgoVersion:       version,
			ArgoVersionSource: source,
		}
	}

	if got := beat(instance("argo", "v4.1.0", "controller-metric")); got[0].ArgoVersion != "v4.1.0" {
		t.Fatalf("the beat that reached the controller: argoVersion = %q, want v4.1.0", got[0].ArgoVersion)
	}

	silent := beat(instance("argo", "", ""), instance("risk", "", ""))
	if silent[0].ArgoVersion != "v4.1.0" || silent[0].ArgoVersionSource != "controller-metric" {
		t.Errorf("a beat that read nothing erased the version: %q/%q, want v4.1.0/controller-metric",
			silent[0].ArgoVersion, silent[0].ArgoVersionSource)
	}
	// A namespace nothing was ever read on borrows nothing from the one beside it.
	if silent[1].ArgoVersion != "" || silent[1].ArgoVersionSource != "" {
		t.Errorf("unread namespace = %q/%q, want no verdict", silent[1].ArgoVersion, silent[1].ArgoVersionSource)
	}

	// An upgrade was read, so it replaces the number.
	if got := beat(instance("argo", "v4.2.0", "controller-metric")); got[0].ArgoVersion != "v4.2.0" {
		t.Errorf("after an upgrade: argoVersion = %q, want v4.2.0", got[0].ArgoVersion)
	}
	// The bound a controller with no version metric carries was read too.
	got := beat(instance("argo", "", store.ArgoVersionPreMetric))
	if got[0].ArgoVersion != "" || got[0].ArgoVersionSource != store.ArgoVersionPreMetric {
		t.Errorf("pre-metric beat = %q/%q, want no number and the bound", got[0].ArgoVersion, got[0].ArgoVersionSource)
	}
}

// TestHeartbeatRecordsFeatureToggles covers the toggles the connector enforces
// reaching the connector record, which is what puts "logs off" on the card before
// a run hits the refusal. The silent connector is the half that matters: a build
// too old to report toggles has to leave them absent, because absent is what the
// UI reads as nothing said. Filling in false here badges every older cluster.
func TestHeartbeatRecordsFeatureToggles(t *testing.T) {
	st := store.NewMemory()
	id, _, err := st.CreateConnector("owner", "c1")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(id, []byte("pub"), "cluster", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	ctx := contextWithConnectorID(context.Background(), id)

	if _, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v1",
		ServedInstances: []*connectorv1.ServedInstance{{
			ArgoInstanceId: "argo-a", Namespace: "argo", Healthy: true,
			Features: []*connectorv1.FeatureState{
				{Name: "submit", Enabled: true},
				{Name: "logs", Enabled: false},
			},
		}},
	})); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	c, err := st.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if len(c.ServedInstances) != 1 {
		t.Fatalf("servedInstances = %+v", c.ServedInstances)
	}
	want := []store.FeatureState{{Name: "submit", Enabled: true}, {Name: "logs", Enabled: false}}
	if !reflect.DeepEqual(c.ServedInstances[0].Features, want) {
		t.Errorf("features = %+v, want %+v", c.ServedInstances[0].Features, want)
	}

	// An older connector reports none, and none has to stay none.
	if _, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v1",
		ServedInstances: []*connectorv1.ServedInstance{{
			ArgoInstanceId: "argo-a", Namespace: "argo", Healthy: true,
		}},
	})); err != nil {
		t.Fatalf("Heartbeat (old connector): %v", err)
	}
	c, err = st.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if len(c.ServedInstances[0].Features) != 0 {
		t.Errorf("silent connector reported features %+v, want none", c.ServedInstances[0].Features)
	}
	// And nothing about them reaches the browser, so there is nothing to badge.
	view, err := json.Marshal(toConnectorView(c))
	if err != nil {
		t.Fatalf("marshal connector view: %v", err)
	}
	if strings.Contains(string(view), `"features"`) {
		t.Errorf("connector view carries a features key for a silent connector: %s", view)
	}
}

// TestNodeWaitToJSONNamesHolderNeverQueuePosition covers the mapping of Argo's
// lock wait onto the run view. Argo's synchronization status carries the lock
// and its current holder and no ordering at all, so the stored shape has a
// holder and no rank; a kind this build cannot name is dropped rather than
// shown as a wait with no reason.
func TestNodeWaitToJSONNamesHolderNeverQueuePosition(t *testing.T) {
	got := nodeWaitToJSON(&connectorv1.NodeWait{
		Kind:   connectorv1.NodeWaitKind_NODE_WAIT_KIND_MUTEX,
		Lock:   "deploy-lock",
		Holder: "release-prod",
	})
	if got == nil {
		t.Fatal("mutex wait dropped")
	}
	if got.Kind != "mutex" || got.Lock != "deploy-lock" || got.Holder != "release-prod" {
		t.Errorf("wait = %+v", got)
	}

	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// The run view is fed straight off this JSON, so a rank appearing here is
	// the failure mode to guard: Argo publishes none and we must invent none.
	for _, banned := range []string{"ahead", "position", "queue", "rank"} {
		if strings.Contains(string(raw), banned) {
			t.Errorf("wait json %s claims %q, which Argo does not report", raw, banned)
		}
	}

	if got := nodeWaitToJSON(&connectorv1.NodeWait{
		Kind: connectorv1.NodeWaitKind_NODE_WAIT_KIND_UNSCHEDULABLE,
	}); got == nil || got.Kind != "unschedulable" || got.Lock != "" {
		t.Errorf("unschedulable = %+v", got)
	}
	if got := nodeWaitToJSON(&connectorv1.NodeWait{Kind: connectorv1.NodeWaitKind_NODE_WAIT_KIND_UNSPECIFIED}); got != nil {
		t.Errorf("unspecified kind should drop, got %+v", got)
	}
	if got := nodeWaitToJSON(nil); got != nil {
		t.Errorf("nil wait = %+v", got)
	}
}

// TestStatusUpdateToPatchCarriesNodeWait proves the reason survives the whole
// wire-to-stored-JSON hop, which is what the run view reads.
func TestStatusUpdateToPatchCarriesNodeWait(t *testing.T) {
	u := statusUpdateToPatch(&connectorv1.StatusUpdate{
		Nodes: []*connectorv1.NodeStatus{{
			Id:    "n1",
			Name:  "deploy",
			Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_PENDING,
			Wait: &connectorv1.NodeWait{
				Kind:   connectorv1.NodeWaitKind_NODE_WAIT_KIND_SEMAPHORE,
				Lock:   "build-locks/gpu",
				Holder: "train-model",
			},
		}},
	})
	var nodes []runNode
	if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
		t.Fatalf("unmarshal nodes: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Wait == nil {
		t.Fatalf("nodes = %+v", nodes)
	}
	if nodes[0].Wait.Kind != "semaphore" || nodes[0].Wait.Holder != "train-model" {
		t.Errorf("wait = %+v", nodes[0].Wait)
	}
}

// TestStatusUpdateToPatchCarriesContainerStart proves the container's own start
// survives the wire-to-stored-JSON hop, and that it stays a separate field from
// the node's start. Argo starts the node clock at node creation, so collapsing
// the two would erase exactly the queue time the timeline splits on.
func TestStatusUpdateToPatchCarriesContainerStart(t *testing.T) {
	nodeStart := time.Date(2026, 7, 31, 10, 0, 0, 0, time.UTC)
	containerStart := nodeStart.Add(31 * time.Minute)
	finish := containerStart.Add(106 * time.Second)

	u := statusUpdateToPatch(&connectorv1.StatusUpdate{
		Nodes: []*connectorv1.NodeStatus{{
			Id:                 "n1",
			Name:               "train",
			Phase:              connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
			StartedAt:          timestamppb.New(nodeStart),
			ContainerStartedAt: timestamppb.New(containerStart),
			FinishedAt:         timestamppb.New(finish),
		}},
	})
	var nodes []runNode
	if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
		t.Fatalf("unmarshal nodes: %v", err)
	}
	if len(nodes) != 1 || nodes[0].ContainerStartedAt == nil || nodes[0].StartedAt == nil {
		t.Fatalf("nodes = %+v", nodes)
	}
	if !nodes[0].ContainerStartedAt.Equal(containerStart) {
		t.Errorf("containerStartedAt = %v, want %v", nodes[0].ContainerStartedAt, containerStart)
	}
	// 33 minutes of wall clock, 106 seconds of work.
	if got := nodes[0].ContainerStartedAt.Sub(*nodes[0].StartedAt); got != 31*time.Minute {
		t.Errorf("queue time = %v, want 31m", got)
	}
	if got := nodes[0].FinishedAt.Sub(*nodes[0].ContainerStartedAt); got != 106*time.Second {
		t.Errorf("work time = %v, want 1m46s", got)
	}
}

// TestStatusUpdateToPatchCarriesPodTimes covers the other two pod timestamps and
// hasPod, whose false has to survive as false rather than drop out as absent.
func TestStatusUpdateToPatchCarriesPodTimes(t *testing.T) {
	created := time.Date(2026, 9, 24, 9, 16, 51, 0, time.UTC)
	scheduled := created.Add(time.Second)
	no, yes := false, true
	u := statusUpdateToPatch(&connectorv1.StatusUpdate{
		Nodes: []*connectorv1.NodeStatus{
			{Id: "pod", PodCreatedAt: timestamppb.New(created), PodScheduledAt: timestamppb.New(scheduled), HasPod: &yes},
			{Id: "group", HasPod: &no},
			{Id: "old"},
		},
	})
	var nodes []runNode
	if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
		t.Fatalf("unmarshal nodes: %v", err)
	}
	if nodes[0].PodCreatedAt == nil || !nodes[0].PodCreatedAt.Equal(created) {
		t.Errorf("podCreatedAt = %v, want %v", nodes[0].PodCreatedAt, created)
	}
	if nodes[0].PodScheduledAt == nil || !nodes[0].PodScheduledAt.Equal(scheduled) {
		t.Errorf("podScheduledAt = %v, want %v", nodes[0].PodScheduledAt, scheduled)
	}
	if nodes[0].HasPod == nil || !*nodes[0].HasPod {
		t.Errorf("pod node hasPod = %v, want true", nodes[0].HasPod)
	}
	if nodes[1].HasPod == nil || *nodes[1].HasPod {
		t.Errorf("group hasPod = %v, want false", nodes[1].HasPod)
	}
	if nodes[2].HasPod != nil || nodes[2].PodCreatedAt != nil {
		t.Errorf("old connector node = %+v, want nothing it did not say", nodes[2])
	}
}

// TestStatusUpdateToPatchOmitsUnreportedContainerStart covers the degrade. Most
// clusters report no container start, and the stored node must then carry no
// key at all rather than a zero time the timeline would read as "no queue".
func TestStatusUpdateToPatchOmitsUnreportedContainerStart(t *testing.T) {
	u := statusUpdateToPatch(&connectorv1.StatusUpdate{
		Nodes: []*connectorv1.NodeStatus{{
			Id:        "n1",
			Name:      "train",
			StartedAt: timestamppb.New(time.Date(2026, 7, 31, 10, 0, 0, 0, time.UTC)),
		}},
	})
	if strings.Contains(string(u.Nodes), "containerStartedAt") {
		t.Errorf("nodes json %s carries a container start nobody reported", u.Nodes)
	}
	var nodes []runNode
	if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
		t.Fatalf("unmarshal nodes: %v", err)
	}
	if len(nodes) != 1 || nodes[0].ContainerStartedAt != nil {
		t.Errorf("nodes = %+v", nodes)
	}
}

// TestStatusUpdateToPatchCarriesSegments proves Argo's own timings survive the
// wire-to-stored-JSON hop as milliseconds, which is the unit the run timeline
// already works in. The feature answers "the step took four minutes and the work
// took thirty seconds: where did the rest go".
func TestStatusUpdateToPatchCarriesSegments(t *testing.T) {
	u := statusUpdateToPatch(&connectorv1.StatusUpdate{
		Nodes: []*connectorv1.NodeStatus{{
			Id:    "n1",
			Name:  "train",
			Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
			Segments: &connectorv1.NodeSegments{
				PodCreation:  durationpb.New(250 * time.Millisecond),
				ArtifactSave: durationpb.New(3*time.Minute + 12*time.Second),
			},
		}},
	})
	var nodes []runNode
	if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
		t.Fatalf("unmarshal nodes: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Segments == nil {
		t.Fatalf("nodes = %+v, want one node carrying segments", nodes)
	}
	seg := nodes[0].Segments
	if seg.PodCreationMs == nil || *seg.PodCreationMs != 250 {
		t.Errorf("podCreationMs = %v, want 250", seg.PodCreationMs)
	}
	if seg.ArtifactSaveMs == nil || *seg.ArtifactSaveMs != 192_000 {
		t.Errorf("artifactSaveMs = %v, want 192000", seg.ArtifactSaveMs)
	}
	// Never measured, so never stored: a zero would draw a segment on the bar.
	if seg.ArtifactLoadMs != nil || seg.LogSaveMs != nil {
		t.Errorf("stored a segment nobody measured: %+v", seg)
	}
	if strings.Contains(string(u.Nodes), "artifactLoadMs") {
		t.Errorf("nodes json %s carries an unmeasured segment key", u.Nodes)
	}
}

// TestStatusUpdateToPatchOmitsUnreportedSegments is the degrade, and it is the
// normal case: the receiver is off in a stock install, so the stored node must
// carry no segments key rather than an object full of zeroes.
func TestStatusUpdateToPatchOmitsUnreportedSegments(t *testing.T) {
	for name, node := range map[string]*connectorv1.NodeStatus{
		"no segments at all": {Id: "n1", Name: "train"},
		"an empty message":   {Id: "n1", Name: "train", Segments: &connectorv1.NodeSegments{}},
	} {
		t.Run(name, func(t *testing.T) {
			u := statusUpdateToPatch(&connectorv1.StatusUpdate{Nodes: []*connectorv1.NodeStatus{node}})
			if strings.Contains(string(u.Nodes), "segments") {
				t.Errorf("nodes json %s invented a breakdown", u.Nodes)
			}
			var nodes []runNode
			if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
				t.Fatalf("unmarshal nodes: %v", err)
			}
			if len(nodes) != 1 || nodes[0].Segments != nil {
				t.Errorf("nodes = %+v, want a node with no segments", nodes)
			}
		})
	}
}

// TestStatusUpdateToPatchCarriesExitCode covers the two codes that would collapse
// into one if the field were a bare int32: a container that returned 0 and a DAG
// node that returned nothing. Stored apart, they read apart.
func TestStatusUpdateToPatchCarriesExitCode(t *testing.T) {
	for name, tc := range map[string]struct {
		sent *int32
		want *int32
	}{
		"the OOM kill":            {sent: proto.Int32(137), want: proto.Int32(137)},
		"a clean run":             {sent: proto.Int32(0), want: proto.Int32(0)},
		"a group that ran no pod": {sent: nil, want: nil},
	} {
		t.Run(name, func(t *testing.T) {
			u := statusUpdateToPatch(&connectorv1.StatusUpdate{
				Nodes: []*connectorv1.NodeStatus{{Id: "n1", Name: "train", ExitCode: tc.sent}},
			})
			var nodes []runNode
			if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
				t.Fatalf("unmarshal nodes: %v", err)
			}
			if len(nodes) != 1 {
				t.Fatalf("nodes = %+v, want one", nodes)
			}
			got := nodes[0].ExitCode
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("exitCode = %v, want %v", got, tc.want)
			}
			// omitempty on a pointer keeps the key off a node nobody gave a code for.
			if strings.Contains(string(u.Nodes), "exitCode") != (tc.want != nil) {
				t.Errorf("nodes json %s disagrees with the stored value", u.Nodes)
			}
		})
	}
}

// The run's shape rides through to the stored nodes, and a connector that sends
// none of it leaves no keys, which is what the UI reads as "no graph".
func TestStatusUpdateToPatchCarriesTheRunShape(t *testing.T) {
	u := statusUpdateToPatch(&connectorv1.StatusUpdate{Nodes: []*connectorv1.NodeStatus{
		{Id: "root", Name: "run-1", NodeType: "DAG", Children: []string{"a"}},
		{Id: "a", Name: "notify", ParentId: "root", NodeType: "DAG",
			TemplateRef: &connectorv1.NodeTemplateRef{Name: "notify", Template: "main"}},
		{Id: "old", Name: "legacy"},
	}})
	var nodes []runNode
	if err := json.Unmarshal(u.Nodes, &nodes); err != nil {
		t.Fatal(err)
	}
	if got := nodes[0].Children; len(got) != 1 || got[0] != "a" {
		t.Errorf("children = %v", got)
	}
	if nodes[1].ParentID != "root" || nodes[1].TemplateRef == nil || nodes[1].TemplateRef.Name != "notify" {
		t.Errorf("nested node = %+v", nodes[1])
	}
	if strings.Contains(string(u.Nodes), `"id":"old","name":"legacy","phase":"","message":"","children"`) ||
		strings.Count(string(u.Nodes), "parentId") != 1 {
		t.Errorf("a node with no shape still carries shape keys: %s", u.Nodes)
	}
}

// TestSegmentMillisKeepsAMeasuredZero draws the line the whole feature rests on:
// absent means nobody measured, zero means measured and under a millisecond.
func TestSegmentMillisKeepsAMeasuredZero(t *testing.T) {
	got := nodeSegmentsToJSON(&connectorv1.NodeSegments{PodCreation: durationpb.New(400 * time.Microsecond)})
	if got == nil || got.PodCreationMs == nil {
		t.Fatalf("segments = %+v, want a measured sub-millisecond value", got)
	}
	if *got.PodCreationMs != 0 {
		t.Errorf("podCreationMs = %d, want 0", *got.PodCreationMs)
	}
	if nodeSegmentsToJSON(nil) != nil {
		t.Error("a nil message produced a breakdown")
	}
}
