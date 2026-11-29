// How long a pod waits for a node on this cluster: a load signal that still works
// when nothing is broken. A count of runs holding a pod the scheduler refused reads
// zero on an idle cluster and on a comfortable one alike. Nothing new goes on the
// wire for this wait. Argo starts a node's clock at node creation and the connector
// reports the container's own start beside it, so the gap is on every status
// update. web/src/runTimeline.ts draws it per node; this adds it up per cluster.
package store

import (
	"encoding/json"
	"sort"
	"time"
)

// ClusterPodWait is what a cluster's recent queue looked like. Samples is part of
// the answer and not a diagnostic: zero of them means nobody measured a wait here,
// which is the one thing a ranker must not read as a fast cluster. Known says so
// out loud, because Typical is zero in both cases and reading it alone cannot tell
// them apart.
type ClusterPodWait struct {
	// Typical is the median of the waits that were measured. Median rather than
	// mean because one pod that sat behind a scale-up for ten minutes should not
	// re-rank a cluster that placed ninety others instantly.
	Typical time.Duration
	// Samples is how many node waits Typical came off. It is reported rather than
	// turned into a confidence rule here, because the count at which a sample is
	// worth trusting belongs to whoever is ranking, as with the unschedulable
	// threshold.
	Samples int
}

// Known reports whether anything was measured at all. A cluster nobody has run
// anything on lately, and a cluster whose connector is too old to report a
// container start, both land here.
func (w ClusterPodWait) Known() bool { return w.Samples > 0 }

// timedNodes is the sliver of the nodes blob this file reads, on the same terms as
// waitingNodes in run.go: api/runs.go owns runNode and store must not import it,
// so the two agree through the json tags alone and a test in api pins them.
//
// The timestamps are read as strings and parsed one at a time. Decoding them
// straight into time.Time fails the whole blob on one bad character, and Postgres
// cannot do that: its query skips the offending node and keeps the rest. Matching
// the looser side keeps the two stores agreeing about every other node.
type timedNodes []struct {
	StartedAt          string `json:"startedAt"`
	ContainerStartedAt string `json:"containerStartedAt"`
}

// podWaits is every measurable wait in one run's nodes.
//
// The rules are web/src/runTimeline.ts readQueue read the other way up, against
// the same blob, because two answers about the same gap that disagree are worse
// than one. A node missing either timestamp measured nothing. A container that
// started before its node did is skew, and clamping it would invent a wait nobody
// observed, so it is dropped rather than floored. A wait of exactly zero is kept:
// that is a measurement, and it is the good one.
//
// Unparseable JSON yields nothing, which is hasUnschedulableNode's rule too. A
// blob we cannot read is not evidence of a slow cluster or of a fast one.
func podWaits(nodes json.RawMessage) []time.Duration {
	var ns timedNodes
	if err := json.Unmarshal(nodes, &ns); err != nil {
		return nil
	}
	var out []time.Duration
	for _, n := range ns {
		start, err := time.Parse(time.RFC3339, n.StartedAt)
		if err != nil {
			continue
		}
		container, err := time.Parse(time.RFC3339, n.ContainerStartedAt)
		if err != nil {
			continue
		}
		if d := container.Sub(start); d >= 0 {
			out = append(out, d)
		}
	}
	return out
}

// medianWait is Postgres percentile_disc(0.5) spelt in Go, and the index has to
// match it exactly or the two stores answer one fixture two ways.
// percentile_disc returns the first value whose cumulative share reaches half,
// which over n sorted values is 1-based ceil(n/2), so 0-based (n+1)/2-1. It also
// returns a value really in the set, where an interpolating median would invent
// one, and that keeps the number something an operator can go and find.
func medianWait(waits []time.Duration) time.Duration {
	if len(waits) == 0 {
		return 0
	}
	sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
	return waits[(len(waits)+1)/2-1]
}

// ClusterPodWait takes no phase filter, unlike
// CountUnschedulableRunsOnCluster. A finished run's wait is still evidence about
// this cluster, and excluding terminal runs the way the count does would leave an
// idle cluster unknown for the same reason the count already leaves it zero.
func (m *Memory) ClusterPodWait(connectorID, argoInstanceID string, since time.Time) (ClusterPodWait, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var waits []time.Duration
	for _, r := range m.runs {
		if r.ConnectorID != connectorID {
			continue
		}
		if argoInstanceID != "" && r.ArgoInstanceID != argoInstanceID {
			continue
		}
		if r.CreatedAt.Before(since) {
			continue
		}
		waits = append(waits, podWaits(r.Nodes)...)
	}
	return ClusterPodWait{Typical: medianWait(waits), Samples: len(waits)}, nil
}
