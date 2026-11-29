// The one thing dagweave can say about how loaded a cluster is: how many runs on it are holding a
// pod the scheduler will not place.
//
// The population and the expected answers live here, in one table, because the two stores answer
// this by different means: the memory one walks a decoded blob in Go, Postgres runs a jsonb
// containment test. The api tests all run on memory, so a table both are asked lets them disagree
// loudly. The Postgres half is in cluster_pressure_postgres_integration_test.go behind the
// pg_integration tag.
//
// The json here is hand-written because it is the shape the store promises to read, so it has to
// be independent of what api marshals today. The pin between the two is
// TestPickerCountsClustersThatCannotGetANode in api, which marshals real runNodes and counts them
// through this.
package store

import "testing"

const (
	stuckNode  = `[{"id":"n1","name":"a","phase":"Pending","message":"","wait":{"kind":"unschedulable"}}]`
	lockedNode = `[{"id":"n1","name":"a","phase":"Pending","message":"","wait":{"kind":"mutex","lock":"default/Mutex/m"}}]`
	twoStuck   = `[{"id":"n1","wait":{"kind":"unschedulable"}},{"id":"n2","wait":{"kind":"unschedulable"}}]`
	runningOK  = `[{"id":"n1","name":"a","phase":"Running"}]`
)

// pressureFixture is every run both stores are loaded with, and why each one is
// there. Anything counted is proof the query saw it; anything not counted is a
// way the query could over-report and does not.
var pressureFixture = []Run{
	{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "RUNNING", Nodes: []byte(stuckNode)},
	{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "RUNNING", Nodes: []byte(twoStuck)},
	{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "RUNNING", Nodes: []byte(lockedNode)},
	{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "RUNNING", Nodes: []byte(runningOK)},
	{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "RUNNING"},
	{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "FAILED", Nodes: []byte(stuckNode)},
	{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: PhaseQueued, Nodes: []byte(stuckNode)},
	{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-2", Phase: "RUNNING", Nodes: []byte(stuckNode)},
	{OwnerID: "team-a", ConnectorID: "staging", ArgoInstanceID: "inst-1", Phase: "RUNNING", Nodes: []byte(stuckNode)},
	// A neighbour's pod the scheduler turned away is still a node that will not take yours.
	{OwnerID: "team-b", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "RUNNING", ArgoUID: "uid-b", Adopted: true, Nodes: []byte(stuckNode)},
}

// pressureCases is what the fixture above adds up to, per cluster.
var pressureCases = []struct {
	what     string
	conn     string
	instance string
	want     int
}{
	// Two of team-a's and the neighbour's, and the one with two stuck pods counts
	// once. Not the lock wait, not the healthy run, not the run with no nodes at
	// all, not the failed one, not the queued one.
	{"prod inst-1 counts every tenant's stuck run, once each, and nothing else", "prod", "inst-1", 3},
	{"a second instance behind the same connector is counted apart", "prod", "inst-2", 1},
	{"no instance named means every instance the connector serves", "prod", "", 4},
	{"a second connector's pressure is its own", "staging", "inst-1", 1},
	{"a connector with nothing on it", "nobody", "", 0},
}

func loadPressureFixture(t *testing.T, s RunStore) {
	t.Helper()
	for i, r := range pressureFixture {
		if _, err := s.CreateRun(r); err != nil {
			t.Fatalf("CreateRun %d (%s/%s %s): %v", i, r.ConnectorID, r.ArgoInstanceID, r.Phase, err)
		}
	}
}

func checkPressure(t *testing.T, s RunStore) {
	t.Helper()
	for _, c := range pressureCases {
		got, err := s.CountUnschedulableRunsOnCluster(c.conn, c.instance)
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got != c.want {
			t.Errorf("%s: %s/%s reports %d stuck runs, want %d", c.what, c.conn, c.instance, got, c.want)
		}
	}
}

func TestMemoryCountsUnschedulableRunsOnCluster(t *testing.T) {
	m := NewMemory()
	loadPressureFixture(t, m)
	checkPressure(t, m)
}

// The signal has to clear on its own, or the first stuck run makes a cluster look stuck for ever.
func TestPressureClearsWhenThePodIsScheduled(t *testing.T) {
	m := NewMemory()
	if _, err := m.CreateRun(Run{
		OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1",
		CommandID: "cmd-1", Phase: "RUNNING", Nodes: []byte(stuckNode),
	}); err != nil {
		t.Fatal(err)
	}
	if n, _ := m.CountUnschedulableRunsOnCluster("prod", "inst-1"); n != 1 {
		t.Fatalf("a stuck run reports %d, want 1", n)
	}
	if _, err := m.UpdateRunStatus(RunStatusUpdate{
		OwnerID: "team-a", ConnectorID: "prod", CommandID: "cmd-1",
		Phase: "RUNNING", Nodes: []byte(runningOK),
	}); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if n, _ := m.CountUnschedulableRunsOnCluster("prod", "inst-1"); n != 0 {
		t.Fatalf("the pod was scheduled and the cluster still reports %d stuck runs", n)
	}
}

// A blob we cannot read is not evidence of pressure, and it must not be evidence
// of calm either: it has to be an error nobody swallows or a zero, never a panic
// in the middle of the picker.
func TestUnreadableNodesAreNotPressure(t *testing.T) {
	for _, blob := range []string{"", "null", "{}", "not json", `[{"wait":null}]`, `[{"wait":{"kind":""}}]`} {
		m := NewMemory()
		if _, err := m.CreateRun(Run{OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "RUNNING", Nodes: []byte(blob)}); err != nil {
			t.Fatal(err)
		}
		n, err := m.CountUnschedulableRunsOnCluster("prod", "inst-1")
		if err != nil || n != 0 {
			t.Errorf("nodes %q reports %d err=%v, want 0", blob, n, err)
		}
	}
}

// Sanity on the fixture itself: a table where every case wants the same number
// cannot tell a working query from a constant.
func TestPressureFixtureDistinguishesItsCases(t *testing.T) {
	seen := map[int]bool{}
	for _, c := range pressureCases {
		seen[c.want] = true
	}
	if len(seen) < 3 {
		t.Fatalf("the table expects %d distinct answers, which too many wrong queries also produce", len(seen))
	}
}
