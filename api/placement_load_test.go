// Preference: which of the eligible clusters a submitter ranked takes the run.
// Everything here runs after eligibility has had its say, and the second test below
// checks that it stays that way.
package api

import (
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// measured is a cluster whose pods all waited the same time, over enough of them
// to clear podWaitSamplesFloor. Every sample is the same wait so the median is
// exactly the number the test names, with no fixture arithmetic in between.
func (h *placeHarness) measured(t *testing.T, connID string, wait time.Duration, samples int) {
	t.Helper()
	waits := make([]time.Duration, samples)
	for i := range waits {
		waits[i] = wait
	}
	h.waited(t, connID, waits...)
}

// wait is the picker's reading of one cluster, and it refuses to default. A test
// that read an unknown as a number would pass on the exact confusion the pointer
// is there to prevent.
func (h *placeHarness) wait(t *testing.T, connID string) int {
	t.Helper()
	o := byConnector(t, h)[connID]
	if o.PodWaitSeconds == nil {
		t.Fatalf("%s reports no measured pod wait, so this test is arranged wrong", connID)
	}
	return *o.PodWaitSeconds
}

// available asserts a cluster really could take the run, which makes a move off it
// elective. Without this the tests below would also pass on a fall-through, where a
// run leaves its first choice only because that choice was refused.
func (h *placeHarness) available(t *testing.T, connID string) {
	t.Helper()
	o := byConnector(t, h)[connID]
	if !o.Available || o.Reason != "" {
		t.Fatalf("%s is offered as %+v: a cluster that cannot take the run proves nothing about preference", connID, o)
	}
}

// TestARunLeavesAWorkingFirstChoiceForAMeasurablyQuieterCluster: three clusters
// stop being three things and start being one pool. Prod can take this run (it is
// healthy, permitted and under its ceiling) and the run goes to staging anyway,
// because pods on prod spent a median 90 seconds waiting for a node in the last hour
// and pods on staging spent two.
//
// The placement is checked as closely as the dispatch: both halves of the comparison
// have to survive into the record to answer "why staging".
//
// Take out the comparison in preferQuieter and this fails on the submit landing on
// prod.
func TestARunLeavesAWorkingFirstChoiceForAMeasurablyQuieterCluster(t *testing.T) {
	h := newPlaceHarness(t, 9)
	prod := h.cluster(t, "prod", true)
	staging := h.cluster(t, "staging", true)
	h.measured(t, prod, 90*time.Second, 12)
	h.measured(t, staging, 2*time.Second, 12)

	h.available(t, prod)
	if got := h.wait(t, prod); got != 90 {
		t.Fatalf("prod's median wait is %ds, want 90", got)
	}
	if got := h.wait(t, staging); got != 2 {
		t.Fatalf("staging's median wait is %ds, want 2", got)
	}

	runID := h.runRanked(t, target(prod), target(staging))

	if got := len(h.submits(prod)); got != 0 {
		t.Fatalf("prod took %d submits: it is the slow cluster and the run should have left it", got)
	}
	if got := len(h.submits(staging)); got != 1 {
		t.Fatalf("staging took %d submits, want 1", got)
	}
	run := h.run(t, runID)
	if run.ConnectorID != staging {
		t.Fatalf("run recorded connector %q, want staging %q", run.ConnectorID, staging)
	}

	p := store.DecodePlacement(run.Placement)
	if p.Choice != 2 {
		t.Fatalf("placement choice %d, want the second choice", p.Choice)
	}
	if len(p.Skipped) != 1 || p.Skipped[0].ConnectorID != prod || p.Skipped[0].Reason != clusterBusier {
		t.Fatalf("skipped %+v, want prod alone for %q", p.Skipped, clusterBusier)
	}
	if p.Skipped[0].PodWaitSeconds == nil {
		t.Fatal("prod was passed over for being busier and the record carries no number, so the claim cannot be checked")
	}
	if got := *p.Skipped[0].PodWaitSeconds; got != 90 {
		t.Fatalf("the skip says prod waited %ds, want 90", got)
	}
	if p.PodWaitSeconds == nil {
		t.Fatal("the placement records what prod waited and not what staging waited, which is half a comparison")
	}
	if got := *p.PodWaitSeconds; got != 2 {
		t.Fatalf("the placement says staging waited %ds, want 2", got)
	}
}

// TestTheQuickestClusterStillLosesToBeingAbleToRunTheWorkflow: the fast cluster is
// fast (one second against prod's ninety, over enough samples to be believed) and
// it runs Argo 4.0 against a workflow that sets a 4.1 field. A 4.0 API server takes
// that field and drops it, so the run starts and never does what it says.
// Eligibility is settled before load is read at all, so the run stays on the slow
// cluster that works.
//
// Let preferQuieter read a wait off a cluster clusterBlocked refused and this fails
// on the submit landing on old.
func TestTheQuickestClusterStillLosesToBeingAbleToRunTheWorkflow(t *testing.T) {
	h := newPlaceHarness(t, 9)
	prod := h.serving(t, "prod", store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		ArgoVersion: "v4.1.0", ArgoVersionSource: "controller-metric",
	})
	old := h.serving(t, "old", store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		ArgoVersion: "v4.0.3", ArgoVersionSource: "controller-metric",
	})
	h.measured(t, prod, 90*time.Second, 12)
	h.measured(t, old, 1*time.Second, 12)
	h.wfID = h.workflowIR(t, needsArgo41)

	// The trap is only a trap if the wrong answer is genuinely the attractive one.
	if o := byConnector(t, h)[old]; o.Available || o.Reason != clusterArgoTooOld {
		t.Fatalf("old is offered as %+v, want unavailable for %q", o, clusterArgoTooOld)
	}
	if got := h.wait(t, old); got != 1 {
		t.Fatalf("old's median wait is %ds, want 1: it has to be the quickest cluster here", got)
	}
	h.available(t, prod)
	if got := h.wait(t, prod); got != 90 {
		t.Fatalf("prod's median wait is %ds, want 90", got)
	}

	runID := h.runRanked(t, target(prod), target(old))

	if got := len(h.submits(old)); got != 0 {
		t.Fatalf("old runs Argo 4.0 and took %d submits, want 0: it was chosen for being quiet", got)
	}
	if got := len(h.submits(prod)); got != 1 {
		t.Fatalf("prod took %d submits, want 1", got)
	}
	p := store.DecodePlacement(h.run(t, runID).Placement)
	if p.Choice != 1 || len(p.Skipped) != 0 {
		t.Fatalf("placement chose %d having skipped %+v, want the first choice and nothing skipped", p.Choice, p.Skipped)
	}
}

// TestAClusterNobodyMeasuredIsNotReadAsAQuietOne: any reading in which "I could not
// measure this" comes out as a small number makes the cluster nobody can see the
// most attractive place to put work.
//
// Prod is measurably slow and the quiet cluster is eligible, healthy and empty, so
// there is somewhere for the run to land wrongly. Quiet has a run on it in the
// window carrying a node start, and only the container start is missing, so a
// reader that fell back to the node clock would report a zero here and be believed.
//
// Read an unmeasured cluster as a zero wait and this fails on the submit landing
// on quiet.
func TestAClusterNobodyMeasuredIsNotReadAsAQuietOne(t *testing.T) {
	h := newPlaceHarness(t, 9)
	prod := h.cluster(t, "prod", true)
	quiet := h.cluster(t, "quiet", true)
	h.measured(t, prod, 90*time.Second, 12)
	h.waited(t, quiet)

	h.available(t, quiet)
	if o := byConnector(t, h)[quiet]; o.PodWaitSeconds != nil {
		t.Fatalf("quiet reports a %d second wait, so it is measured and this test proves nothing", *o.PodWaitSeconds)
	}
	if got := h.wait(t, prod); got != 90 {
		t.Fatalf("prod's median wait is %ds, want 90", got)
	}

	runID := h.runRanked(t, target(prod), target(quiet))

	if got := len(h.submits(quiet)); got != 0 {
		t.Fatalf("quiet took %d submits, want 0: nobody measured it, which is not the same as it being fast", got)
	}
	if got := len(h.submits(prod)); got != 1 {
		t.Fatalf("prod took %d submits, want 1", got)
	}
	p := store.DecodePlacement(h.run(t, runID).Placement)
	if p.Choice != 1 || len(p.Skipped) != 0 {
		t.Fatalf("placement chose %d having skipped %+v, want the first choice and nothing skipped", p.Choice, p.Skipped)
	}
}

// TestAMedianOffTooFewWaitsCannotMoveARun pins podWaitSamplesFloor. Staging looks
// four seconds quick, but the number came off nine pods, where one scale-up either
// way would have said something else entirely. That is not enough to override an
// order somebody chose.
//
// Rank on Known() instead of the sample floor and this fails on the submit landing
// on staging.
func TestAMedianOffTooFewWaitsCannotMoveARun(t *testing.T) {
	h := newPlaceHarness(t, 9)
	prod := h.cluster(t, "prod", true)
	staging := h.cluster(t, "staging", true)
	h.measured(t, prod, 90*time.Second, 12)
	h.measured(t, staging, 4*time.Second, podWaitSamplesFloor-1)

	h.available(t, staging)
	if got := h.wait(t, staging); got != 4 {
		t.Fatalf("staging's median wait is %ds, want 4: it has to look like the better cluster", got)
	}
	if got := byConnector(t, h)[staging].PodWaitSamples; got != podWaitSamplesFloor-1 {
		t.Fatalf("staging's median came off %d waits, want one short of the floor", got)
	}

	runID := h.runRanked(t, target(prod), target(staging))

	if got := len(h.submits(staging)); got != 0 {
		t.Fatalf("staging took %d submits, want 0: its median is nine pods' luck", got)
	}
	if got := len(h.submits(prod)); got != 1 {
		t.Fatalf("prod took %d submits, want 1", got)
	}
	if p := store.DecodePlacement(h.run(t, runID).Placement); p.Choice != 1 {
		t.Fatalf("placement chose %d, want the first choice", p.Choice)
	}
}

// TestBeingALittleQuickerDoesNotOverrideTheOrderSomebodyChose pins podWaitMargin.
// Staging is quicker and both numbers are well sampled, but the gap is under a node
// scale-up, which this signal cannot tell from congestion. A ranking is somebody's
// own decision, and a difference this size is not worth overriding it.
//
// Compare the two waits directly, without the margin, and this fails on the submit
// landing on staging.
func TestBeingALittleQuickerDoesNotOverrideTheOrderSomebodyChose(t *testing.T) {
	h := newPlaceHarness(t, 9)
	prod := h.cluster(t, "prod", true)
	staging := h.cluster(t, "staging", true)
	h.measured(t, prod, 40*time.Second, 12)
	h.measured(t, staging, 2*time.Second, 12)

	h.available(t, staging)
	prodWait, stagingWait := h.wait(t, prod), h.wait(t, staging)
	if prodWait <= stagingWait {
		t.Fatalf("prod waits %ds and staging %ds, so staging is not the quicker cluster and this proves nothing", prodWait, stagingWait)
	}
	if gap := time.Duration(prodWait-stagingWait) * time.Second; gap >= podWaitMargin {
		t.Fatalf("the gap is %s, which clears the %s margin: this test is arranged wrong", gap, podWaitMargin)
	}

	runID := h.runRanked(t, target(prod), target(staging))

	if got := len(h.submits(staging)); got != 0 {
		t.Fatalf("staging took %d submits, want 0: it is quicker by less than a scale-up", got)
	}
	if got := len(h.submits(prod)); got != 1 {
		t.Fatalf("prod took %d submits, want 1", got)
	}
	if p := store.DecodePlacement(h.run(t, runID).Placement); p.Choice != 1 {
		t.Fatalf("placement chose %d, want the first choice", p.Choice)
	}
}
