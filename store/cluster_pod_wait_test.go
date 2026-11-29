// The second load signal: how long pods waited for a node.
//
// One table, both stores, for the reason cluster_pressure_test.go gives: memory walks a decoded
// blob in Go and Postgres runs percentile_disc over a lateral join, and the api tests all run on
// memory. The json is hand-written because it is the shape the store promises to read, and the api
// half pins it to the shape api really marshals.
package store

import (
	"testing"
	"time"
)

// waitFixtureBase is the clock every run and node below is written against.
var waitFixtureBase = time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)

// node is one node's timings as the connector reports them. An empty container
// start writes no key at all, which is what an older connector sends.
func node(started, container string) string {
	if container == "" {
		return `{"id":"n","startedAt":"` + started + `"}`
	}
	return `{"id":"n","startedAt":"` + started + `","containerStartedAt":"` + container + `"}`
}

const (
	t0 = "2026-08-07T12:00:00Z"
	// Waits of 2s, 10s and 60s off the same node start.
	t2  = "2026-08-07T12:00:02Z"
	t10 = "2026-08-07T12:00:10Z"
	t60 = "2026-08-07T12:01:00Z"
	// Before the node started, which is skew and not a negative wait.
	tSkew = "2026-08-07T11:59:00Z"
)

// waitFixture is every run both stores are loaded with. "quick" and "slow" are the pair the signal
// tells apart, and both are healthy: neither holds an unschedulable pod, so the pressure count
// reports zero for each and cannot separate them.
var waitFixture = []Run{
	// quick: waits of 2, 2 and 10 seconds. Median 2.
	{OwnerID: "team-a", ConnectorID: "quick", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, t2) + `,` + node(t0, t2) + `,` + node(t0, t10) + `]`)},
	// slow: waits of 60 and 60 seconds, and nothing wrong with it. Median 60.
	{OwnerID: "team-a", ConnectorID: "slow", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, t60) + `,` + node(t0, t60) + `]`)},
	// A finished run still counts, which the unschedulable count would drop.
	{OwnerID: "team-a", ConnectorID: "done", ArgoInstanceID: "inst-1", Phase: "SUCCEEDED",
		CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, t10) + `]`)},
	// A neighbour's wait is evidence about the cluster, so this is not owner-scoped.
	{OwnerID: "team-b", ConnectorID: "shared", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		ArgoUID: "uid-b", Adopted: true, CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, t10) + `]`)},
	{OwnerID: "team-a", ConnectorID: "shared", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, t2) + `]`)},
	// A second instance behind one connector is its own cluster.
	{OwnerID: "team-a", ConnectorID: "quick", ArgoInstanceID: "inst-2", Phase: "RUNNING",
		CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, t60) + `]`)},
	// An old connector: node starts, no container start, so nothing is measurable.
	{OwnerID: "team-a", ConnectorID: "oldconn", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, "") + `,` + node(t0, "") + `]`)},
	// Skew: a container that started before its node did measures nothing.
	{OwnerID: "team-a", ConnectorID: "skewed", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, tSkew) + `]`)},
	// One unreadable timestamp beside one good one drops only its own node.
	{OwnerID: "team-a", ConnectorID: "partial", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		CreatedAt: waitFixtureBase,
		Nodes:     []byte(`[{"id":"bad","startedAt":"not a date","containerStartedAt":"` + t10 + `"},` + node(t0, t60) + `]`)},
	// Older than the window every case below asks with.
	{OwnerID: "team-a", ConnectorID: "stale", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		CreatedAt: waitFixtureBase.Add(-48 * time.Hour), Nodes: []byte(`[` + node(t0, t2) + `]`)},
}

// waitCases is what the fixture adds up to per cluster, asked with a cutoff an
// hour before the fixture's clock.
var waitCases = []struct {
	what        string
	conn        string
	instance    string
	wantTypical time.Duration
	wantSamples int
}{
	{"a quick cluster's median is its middle wait", "quick", "inst-1", 2 * time.Second, 3},
	{"a slow cluster reports a different number from the quick one", "slow", "inst-1", 60 * time.Second, 2},
	{"a finished run's wait still counts", "done", "inst-1", 10 * time.Second, 1},
	{"every tenant's wait counts, and the median of two is the lower", "shared", "inst-1", 2 * time.Second, 2},
	{"a second instance behind one connector is counted apart", "quick", "inst-2", 60 * time.Second, 1},
	{"no instance named pools both instances: 2,2,10,60 medians at 2", "quick", "", 2 * time.Second, 4},
	{"a connector too old to report a container start measures NOTHING", "oldconn", "inst-1", 0, 0},
	{"a container that started before its node is skew, not a zero wait", "skewed", "inst-1", 0, 0},
	{"one unreadable timestamp drops its own node and no other", "partial", "inst-1", 60 * time.Second, 1},
	{"a run older than the window is not in the window", "stale", "inst-1", 0, 0},
	{"a connector with nothing on it", "nobody", "", 0, 0},
}

func loadWaitFixture(t *testing.T, s RunStore) {
	t.Helper()
	for i, r := range waitFixture {
		if _, err := s.CreateRun(r); err != nil {
			t.Fatalf("CreateRun %d (%s/%s): %v", i, r.ConnectorID, r.ArgoInstanceID, err)
		}
	}
}

func checkWaits(t *testing.T, s RunStore) {
	t.Helper()
	since := waitFixtureBase.Add(-time.Hour)
	for _, c := range waitCases {
		got, err := s.ClusterPodWait(c.conn, c.instance, since)
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got.Typical != c.wantTypical || got.Samples != c.wantSamples {
			t.Errorf("%s: %s/%s reports median %v over %d samples, want %v over %d",
				c.what, c.conn, c.instance, got.Typical, got.Samples, c.wantTypical, c.wantSamples)
		}
		if got.Known() != (c.wantSamples > 0) {
			t.Errorf("%s: %s/%s reports Known()=%v on %d samples", c.what, c.conn, c.instance, got.Known(), got.Samples)
		}
	}
}

func TestMemoryReportsClusterPodWait(t *testing.T) {
	m := NewMemory()
	loadWaitFixture(t, m)
	checkWaits(t, m)
}

// The signal separates two clusters the pressure count cannot, so this asserts the count really is
// blind to the difference the wait sees. Without that half the pair proves only that two numbers
// differ, not that the new one was needed.
func TestPodWaitSeparatesClustersTheStuckCountCannot(t *testing.T) {
	m := NewMemory()
	loadWaitFixture(t, m)

	for _, conn := range []string{"quick", "slow"} {
		n, err := m.CountUnschedulableRunsOnCluster(conn, "inst-1")
		if err != nil || n != 0 {
			t.Fatalf("%s reports %d stuck runs err=%v: both clusters must be HEALTHY here, or the wait is not what is doing the work", conn, n, err)
		}
	}

	since := waitFixtureBase.Add(-time.Hour)
	quick, _ := m.ClusterPodWait("quick", "inst-1", since)
	slow, _ := m.ClusterPodWait("slow", "inst-1", since)
	if slow.Typical <= quick.Typical {
		t.Fatalf("the busy cluster waits %v and the idle one %v: the signal cannot rank them", slow.Typical, quick.Typical)
	}
}

// An unmeasurable cluster must not read as a fast one. Typical is zero for "no
// wait" and for "no idea", and only Samples tells them apart.
//
// The old connector's runs are on this cluster, in the window, carrying node starts: everything is
// present except the container start. A reader that fell back to the node clock, or treated a
// missing container start as an instant one, would report a fast cluster here instead of nothing.
func TestUnmeasurableClusterIsUnknownRatherThanFast(t *testing.T) {
	m := NewMemory()
	loadWaitFixture(t, m)
	since := waitFixtureBase.Add(-time.Hour)

	old, err := m.ClusterPodWait("oldconn", "inst-1", since)
	if err != nil {
		t.Fatal(err)
	}
	if old.Known() {
		t.Fatalf("a connector reporting no container start came back Known() over %d samples", old.Samples)
	}
	quick, _ := m.ClusterPodWait("quick", "inst-1", since)
	if !quick.Known() {
		t.Fatal("the comparison cluster measured nothing either, so this proves nothing")
	}
	slow, _ := m.ClusterPodWait("slow", "inst-1", since)
	if old.Typical >= slow.Typical {
		t.Fatalf("unknown reports %v against a genuinely slow %v", old.Typical, slow.Typical)
	}
	if old.Known() {
		t.Fatal("unknown sorts ahead of a slow cluster AND claims to know it")
	}
}

// A zero wait is a measurement and an absent one is not. runTimeline.ts draws the same distinction
// client-side.
func TestAZeroWaitIsMeasuredAndAnAbsentOneIsNot(t *testing.T) {
	m := NewMemory()
	if _, err := m.CreateRun(Run{
		OwnerID: "team-a", ConnectorID: "instant", ArgoInstanceID: "inst-1", Phase: "RUNNING",
		CreatedAt: waitFixtureBase, Nodes: []byte(`[` + node(t0, t0) + `]`),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := m.ClusterPodWait("instant", "inst-1", waitFixtureBase.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.Typical != 0 || got.Samples != 1 || !got.Known() {
		t.Fatalf("a pod that waited no time reports %v over %d samples Known=%v, want 0 over 1 known", got.Typical, got.Samples, got.Known())
	}
}

// A blob we cannot read is not evidence of a slow cluster or a fast one, and it
// must not panic in the middle of the picker either.
func TestUnreadableNodesMeasureNoWait(t *testing.T) {
	for _, blob := range []string{"", "null", "{}", "not json", `[{"startedAt":null}]`, `[{"startedAt":"","containerStartedAt":""}]`} {
		m := NewMemory()
		if _, err := m.CreateRun(Run{
			OwnerID: "team-a", ConnectorID: "prod", ArgoInstanceID: "inst-1", Phase: "RUNNING",
			CreatedAt: waitFixtureBase, Nodes: []byte(blob),
		}); err != nil {
			t.Fatal(err)
		}
		got, err := m.ClusterPodWait("prod", "inst-1", waitFixtureBase.Add(-time.Hour))
		if err != nil || got.Known() {
			t.Errorf("nodes %q reports %v over %d samples err=%v, want unknown", blob, got.Typical, got.Samples, err)
		}
	}
}

// Sanity on the fixture: a table where every case wants the same pair cannot tell
// a working query from a constant.
func TestWaitFixtureDistinguishesItsCases(t *testing.T) {
	seen := map[time.Duration]bool{}
	samples := map[int]bool{}
	for _, c := range waitCases {
		seen[c.wantTypical] = true
		samples[c.wantSamples] = true
	}
	if len(seen) < 4 || len(samples) < 4 {
		t.Fatalf("the table expects %d distinct medians over %d distinct sample counts, which too many wrong queries also produce", len(seen), len(samples))
	}
}

// medianWait has to be percentile_disc(0.5) exactly, or the two stores answer one
// fixture two ways and only the pg_integration build finds out.
func TestMedianMatchesPercentileDisc(t *testing.T) {
	for _, c := range []struct {
		in   []time.Duration
		want time.Duration
	}{
		{nil, 0},
		{[]time.Duration{5}, 5},
		{[]time.Duration{5, 9}, 5},
		{[]time.Duration{5, 9, 11}, 9},
		{[]time.Duration{5, 9, 11, 20}, 9},
		{[]time.Duration{5, 9, 11, 20, 40}, 11},
		// Unsorted input must not change the answer.
		{[]time.Duration{20, 5, 11, 9}, 9},
	} {
		if got := medianWait(c.in); got != c.want {
			t.Errorf("medianWait(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}
