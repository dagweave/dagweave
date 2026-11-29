package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// placeHarness is a server with several clusters in front of it, each one a real
// enrolled connector serving one instance, so a ranking can be honoured or
// refused for the reasons a real one would be.
type placeHarness struct {
	srv        *Server
	http       *httptest.Server
	store      *store.Memory
	queue      *RunQueue
	dispatcher *Dispatcher
	wfID       string
}

func newPlaceHarness(t *testing.T, cap int) *placeHarness {
	t.Helper()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{
		Store:      st,
		Connectors: st,
		Runs:       st,
		Dispatcher: dispatcher,
	}
	h := &placeHarness{srv: s, store: st, dispatcher: dispatcher}
	h.queue = s.NewRunQueue(time.Hour)
	s.Queue = h.queue

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	h.wfID = wfID
	h.http = httptest.NewServer(s.Handler())
	t.Cleanup(h.http.Close)
	return h
}

// cluster enrols a connector serving one instance and returns its id.
func (h *placeHarness) cluster(t *testing.T, name string, healthy bool) string {
	t.Helper()
	id, _, err := h.store.CreateConnector(store.GlobalOwner, name)
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := h.store.BindEnrollment(id, []byte("k-"+name), "cluster-"+name, "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	h.serve(t, id, healthy)
	return id
}

// serve is the connector's heartbeat, and the only way an instance's health moves.
func (h *placeHarness) serve(t *testing.T, connID string, healthy bool) {
	t.Helper()
	if err := h.store.TouchHeartbeat(connID, "v1", []store.ServedInstance{
		{ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: healthy},
	}, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
}

// target is the ranking's spelling of one of these clusters.
func target(connID string) store.RunTarget {
	return store.RunTarget{ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "argo"}
}

// occupy puts n runs on a cluster that dagweave never dispatched, which is what
// an `argo submit` or a CronWorkflow child looks like to us. They load the
// cluster without spending any of the team's own concurrent-run cap, so this is how a
// first choice gets full while the team still has a slot free.
func (h *placeHarness) occupy(t *testing.T, connID string, n int) {
	t.Helper()
	h.occupyAs(t, connID, store.GlobalOwner, n)
}

// occupyAs is occupy for a team other than the one the harness submits as.
func (h *placeHarness) occupyAs(t *testing.T, connID, ownerID string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := h.store.CreateRun(store.Run{
			OwnerID: ownerID, ConnectorID: connID, ArgoInstanceID: "inst-1",
			ArgoNamespace: "argo", ArgoUID: fmt.Sprintf("uid-%s-%s-%d", connID, ownerID, i),
			Phase: "RUNNING", Adopted: true, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}
}

// runRanked fires a run over REST with the given ranking and returns its id.
func (h *placeHarness) runRanked(t *testing.T, ranked ...store.RunTarget) string {
	t.Helper()
	body, err := json.Marshal(runWorkflowRequest{Clusters: ranked})
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		RunID string `json:"runId"`
	}
	postJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/run", body, http.StatusOK, &resp)
	return resp.RunID
}

// submits is the SubmitWorkflow commands waiting on one connector's queue.
func (h *placeHarness) submits(connID string) []*connectorv1.Command {
	out := []*connectorv1.Command{}
	for _, cmd := range h.dispatcher.drain(connID) {
		if cmd.GetSubmitWorkflow() != nil {
			out = append(out, cmd)
		}
	}
	return out
}

func (h *placeHarness) run(t *testing.T, runID string) store.Run {
	t.Helper()
	r, err := h.store.GetRun(runID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun %s: %v", runID, err)
	}
	return r
}

// TestAnotherTeamsRunsDoNotFillYourCluster: the ceiling is the submitting team's
// concurrent-run cap, so what it is read against has to be that team's runs. A
// neighbour busy on the same cluster is somebody else's work against somebody else's
// cap, and must not push this run down the ranking.
//
// It is built like the fall-through test above, with one change: the runs already
// on prod belong to another team. Drop the owner filter from the cluster count and
// this fails, because prod counts the neighbour's two runs, calls itself full and
// hands the run to staging.
func TestAnotherTeamsRunsDoNotFillYourCluster(t *testing.T) {
	h := newPlaceHarness(t, 2)
	prod := h.cluster(t, "prod", true)
	staging := h.cluster(t, "staging", true)
	h.occupyAs(t, prod, "team-b", 2)

	runID := h.runRanked(t, target(prod), target(staging))

	if got := len(h.submits(prod)); got != 1 {
		t.Fatalf("prod took %d submits, want 1: another team's runs made it full", got)
	}
	if got := len(h.submits(staging)); got != 0 {
		t.Fatalf("staging took %d submits, want 0", got)
	}
	run := h.run(t, runID)
	if run.ConnectorID != prod {
		t.Fatalf("run recorded connector %q, want prod %q", run.ConnectorID, prod)
	}
	p := store.DecodePlacement(run.Placement)
	if p.Choice != 1 || len(p.Skipped) != 0 {
		t.Fatalf("placement chose %d having skipped %+v, want the first choice and nothing skipped", p.Choice, p.Skipped)
	}
}

// finishAdopted ends every adopted run on a cluster, freeing what it was carrying.
func (h *placeHarness) finishAdopted(t *testing.T, connID string) {
	t.Helper()
	runs, err := h.store.ListRuns(store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if !r.Adopted || r.ConnectorID != connID {
			continue
		}
		if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{
			OwnerID: r.OwnerID, ConnectorID: r.ConnectorID, ArgoUID: r.ArgoUID, Phase: "SUCCEEDED",
		}); err != nil {
			t.Fatalf("finish adopted run: %v", err)
		}
	}
}

// TestPickerOffersAnIneligibleClusterWithItsReason: a cluster that cannot take
// the run is shown, greyed with its reason, not dropped from the list. A missing
// row looks like a cluster nobody ever connected, and "the connector cannot reach
// it" is something the reader can go and fix.
//
// Filter the unavailable ones out of clusterOptions and this fails.
func TestPickerOffersAnIneligibleClusterWithItsReason(t *testing.T) {
	h := newPlaceHarness(t, 2)
	prod := h.cluster(t, "prod", true)
	broken := h.cluster(t, "broken", false)

	var view runClustersView
	getJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/clusters", &view)

	byID := map[string]runClusterOption{}
	for _, o := range view.Clusters {
		byID[o.ConnectorID] = o
	}
	if len(byID) != 2 {
		t.Fatalf("picker offers %d clusters, want both: %+v", len(byID), view.Clusters)
	}
	if o := byID[broken]; o.Available || o.Reason != clusterUnhealthy {
		t.Fatalf("broken cluster offered as %+v, want unavailable with a reason", o)
	}
	if o := byID[prod]; !o.Available || o.Reason != "" {
		t.Fatalf("prod offered as %+v, want available", o)
	}
	// An unavailable cluster is not silently first in a ranking nobody chose.
	if byID[broken].Rank != 0 {
		t.Fatalf("broken cluster is ranked %d by default, want unranked", byID[broken].Rank)
	}
	if byID[prod].Rank != 1 {
		t.Fatalf("prod defaults to rank %d, want first", byID[prod].Rank)
	}
}

// stick puts n runs on a cluster whose pods the scheduler has refused, written
// the way ReportStatus writes them: real runNodes, marshalled by the same code
// that stores a live status update. The store's own tests hand-write the json they
// promise to read, so this is the only test that fails if api renames a tag out
// from under the count.
func (h *placeHarness) stick(t *testing.T, connID string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		nodes, err := json.Marshal([]runNode{
			{ID: "n1", Name: "start", Phase: "Pending", Wait: &runNodeWait{Kind: store.NodeWaitUnschedulable}},
			{ID: "n2", Name: "next", Phase: "Pending"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.CreateRun(store.Run{
			OwnerID: store.GlobalOwner, ConnectorID: connID, ArgoInstanceID: "inst-1",
			ArgoNamespace: "argo", ArgoUID: fmt.Sprintf("stuck-%s-%d", connID, i),
			Phase: "RUNNING", Adopted: true, CreatedAt: time.Now(), Nodes: nodes,
		}); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}
}

// waited puts one finished run on a cluster whose nodes each queued for the given
// time, written the way ReportStatus writes them: real runNodes through the same
// marshalling a live status update uses. It plays the part stick plays for the
// wait kind. The store's own tests hand-write the json they promise to read, so
// this is the only thing that fails if api renames startedAt or containerStartedAt
// out from under the aggregate.
//
// No waits at all writes nodes with a start and no container start, which is what
// a connector too old to report one sends.
func (h *placeHarness) waited(t *testing.T, connID string, waits ...time.Duration) {
	t.Helper()
	start := time.Now().Add(-10 * time.Minute)
	nodes := []runNode{}
	if len(waits) == 0 {
		nodes = append(nodes, runNode{ID: "n0", Name: "old", Phase: "Succeeded", StartedAt: &start})
	}
	for i, w := range waits {
		container := start.Add(w)
		nodes = append(nodes, runNode{
			ID: fmt.Sprintf("n%d", i), Name: "step", Phase: "Succeeded",
			StartedAt: &start, ContainerStartedAt: &container,
		})
	}
	raw, err := json.Marshal(nodes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: connID, ArgoInstanceID: "inst-1",
		ArgoNamespace: "argo", ArgoUID: fmt.Sprintf("waited-%s-%d", connID, len(waits)),
		Phase: "SUCCEEDED", Adopted: true, CreatedAt: time.Now(), Nodes: raw,
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
}

// byConnector indexes a picker payload for the assertions below.
func byConnector(t *testing.T, h *placeHarness) map[string]runClusterOption {
	t.Helper()
	var view runClustersView
	getJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/clusters", &view)
	out := map[string]runClusterOption{}
	for _, o := range view.Clusters {
		out[o.ConnectorID] = o
	}
	return out
}

// TestPickerRanksTwoClustersThatBothWork: both clusters here are healthy: neither
// holds a pod the scheduler refused, so the unschedulable count is 0 on each and
// cannot choose between them. The pod wait can.
//
// The healthy half is arranged, not assumed. A test that only checked the two waits
// differ would also pass if the fixture had made one cluster stuck, and then it
// would be proving the old signal.
func TestPickerRanksTwoClustersThatBothWork(t *testing.T) {
	h := newPlaceHarness(t, 9)
	quick := h.cluster(t, "quick", true)
	slow := h.cluster(t, "slow", true)
	h.waited(t, quick, 2*time.Second, 2*time.Second, 4*time.Second)
	h.waited(t, slow, 90*time.Second, 90*time.Second)

	byID := byConnector(t, h)
	for _, id := range []string{quick, slow} {
		if got := stuckCount(t, byID[id]); got != 0 {
			t.Fatalf("%s reports %d stuck runs: both clusters must be healthy, or the OLD signal is what separates them", id, got)
		}
		if !byID[id].Available {
			t.Fatalf("%s is unavailable: load is reported, never a refusal", id)
		}
	}

	q, s := byID[quick].PodWaitSeconds, byID[slow].PodWaitSeconds
	if q == nil || s == nil {
		t.Fatalf("pod wait is unknown on quick=%v slow=%v, want a number on both", q, s)
	}
	if *q != 2 || *s != 90 {
		t.Fatalf("quick waits %ds and slow %ds, want 2 and 90", *q, *s)
	}
	if byID[quick].PodWaitSamples != 3 || byID[slow].PodWaitSamples != 2 {
		t.Fatalf("samples quick=%d slow=%d, want 3 and 2", byID[quick].PodWaitSamples, byID[slow].PodWaitSamples)
	}
}

// TestPickerReportsAnUnmeasurableClusterAsUnknownNotIdle: a connector too old to
// report a container start leaves its cluster unmeasured, and the picker has to
// say so instead of sending back the zero that would make it the most attractive
// cluster on the list.
//
// The old cluster has runs on it, in the window, carrying node starts, so every
// input except the container start is present. A reader that fell back to the node
// clock, or read the missing key as an instant start, would report 0 here and be
// believed. A measured cluster sits beside it so that "everything came back null"
// cannot pass either.
func TestPickerReportsAnUnmeasurableClusterAsUnknownNotIdle(t *testing.T) {
	h := newPlaceHarness(t, 9)
	oldConn := h.cluster(t, "oldconn", true)
	measured := h.cluster(t, "measured", true)
	h.waited(t, oldConn)
	h.waited(t, measured, 30*time.Second)

	byID := byConnector(t, h)
	if got := byID[oldConn].PodWaitSeconds; got != nil {
		t.Fatalf("a cluster nobody could measure reports a %d second wait, which reads as the fastest cluster here", *got)
	}
	if got := byID[oldConn].PodWaitSamples; got != 0 {
		t.Fatalf("an unmeasurable cluster claims %d samples", got)
	}
	if got := byID[measured].PodWaitSeconds; got == nil {
		t.Fatal("the measured cluster is unknown too, so this test proves nothing")
	} else if *got != 30 {
		t.Fatalf("the measured cluster reports %ds, want 30", *got)
	}
	if !byID[oldConn].Available || byID[oldConn].Reason != "" {
		t.Fatalf("the unmeasurable cluster was refused, and unknown is not a refusal: %+v", byID[oldConn])
	}
}

// TestPickerSaysUnknownRatherThanZeroOnTheWire pins the JSON itself, because the
// Go pointer is only half of it. Encoding a nil as an absent key would leave no way
// to tell a quiet cluster from one nobody measured, so both keys have to be present
// and null.
func TestPickerSaysUnknownRatherThanZeroOnTheWire(t *testing.T) {
	h := newPlaceHarness(t, 9)
	conn := h.cluster(t, "oldconn", true)
	h.waited(t, conn)

	resp, err := http.Get(h.http.URL + "/api/workflows/" + h.wfID + "/clusters")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var raw struct {
		Clusters []map[string]json.RawMessage `json:"clusters"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatalf("decode the picker payload: %v", err)
	}
	if len(raw.Clusters) != 1 {
		t.Fatalf("picker returned %d clusters, want 1", len(raw.Clusters))
	}
	keys := []string{}
	for k := range raw.Clusters[0] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range []string{"podWaitSeconds", "unschedulable"} {
		got, ok := raw.Clusters[0][key]
		if !ok {
			t.Fatalf("%s is absent, and an absent key reads as a quiet cluster. The row carried %v", key, keys)
		}
		if key == "podWaitSeconds" && string(got) != "null" {
			t.Fatalf("podWaitSeconds is %s on a cluster nobody measured, want null", got)
		}
	}
}

// stuckCount reads the picker's unschedulable count and refuses to default when
// it came back unknown. nil means nobody could measure, and a test that read that
// as a number would pass on the exact confusion the pointer exists to prevent.
func stuckCount(t *testing.T, o runClusterOption) int {
	t.Helper()
	if o.Unschedulable == nil {
		t.Fatalf("%s reports an unknown unschedulable count, want a number", o.ConnectorID)
	}
	return *o.Unschedulable
}

// TestPickerCountsClustersThatCannotGetANode: the picker says how many runs on
// each cluster are holding a pod the scheduler will not place, which is the only
// thing dagweave can say about how busy a cluster is.
//
// It can fail three ways. Staging is stuck and prod is not, so a count that ignores
// the wait reports 2 for prod instead of 0. Prod carries the same number of runs as
// staging, so a count that is really "runs on this cluster" reports 2 for both. And
// staging stays available, so a signal that became a refusal reason fails here.
func TestPickerCountsClustersThatCannotGetANode(t *testing.T) {
	h := newPlaceHarness(t, 9)
	prod := h.cluster(t, "prod", true)
	staging := h.cluster(t, "staging", true)
	h.occupy(t, prod, 2)
	h.stick(t, staging, 2)

	var view runClustersView
	getJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/clusters", &view)

	byID := map[string]runClusterOption{}
	for _, o := range view.Clusters {
		byID[o.ConnectorID] = o
	}
	if got := stuckCount(t, byID[staging]); got != 2 {
		t.Fatalf("staging reports %d runs that cannot get a node, want 2", got)
	}
	if got := stuckCount(t, byID[prod]); got != 0 {
		t.Fatalf("prod is merely busy and reports %d runs that cannot get a node, want 0", got)
	}
	if o := byID[staging]; !o.Available || o.Reason != "" {
		t.Fatalf("staging offered as %+v: pressure is reported, never a refusal", o)
	}
}

// TestPickerDefaultsToTheRankingTheTeamUsedLast: nobody wants to rank three
// clusters every time they press Run, so the picker opens on the last ranking
// this team ran with.
func TestPickerDefaultsToTheRankingTheTeamUsedLast(t *testing.T) {
	h := newPlaceHarness(t, 2)
	prod := h.cluster(t, "prod", true)
	staging := h.cluster(t, "staging", true)

	h.runRanked(t, target(staging), target(prod))

	var view runClustersView
	getJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/clusters", &view)
	if len(view.Clusters) != 2 {
		t.Fatalf("picker offers %+v", view.Clusters)
	}
	if view.Clusters[0].ConnectorID != staging || view.Clusters[0].Rank != 1 {
		t.Fatalf("first choice is %+v, want staging ranked 1", view.Clusters[0])
	}
	if view.Clusters[1].ConnectorID != prod || view.Clusters[1].Rank != 2 {
		t.Fatalf("second choice is %+v, want prod ranked 2", view.Clusters[1])
	}
}
