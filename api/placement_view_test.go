// What the run view says about a run that did not go to its first choice. Both
// causes are here, because a reader cannot act on the two the same way: a full
// cluster clears itself and a busier one is a judgement somebody may disagree
// with, and the second is only arguable if the view hands over the two numbers it
// was decided on.
package api

import (
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// view is GET /api/runs/{id}, which is what the run modal opens on.
func (h *placeHarness) view(t *testing.T, runID string) runDetail {
	t.Helper()
	var d runDetail
	getJSON(t, h.http.URL+"/api/runs/"+runID, &d)
	return d
}

// placement is the run view's explanation, and it fails rather than returning nil:
// every test below is about what that explanation says, so its absence is never
// the thing under test.
func (h *placeHarness) placement(t *testing.T, runID string) runPlacement {
	t.Helper()
	d := h.view(t, runID)
	if d.Placement == nil {
		t.Fatal("the run went somewhere other than the cluster it was asked for and the view explains nothing")
	}
	return *d.Placement
}

// TestAClusterPassedOverForBeingBusierArrivesWithBothWaits: prod could have taken
// this run (it is healthy, permitted and under the ceiling) and the run went past it,
// which is a judgement, not a refusal. "We found a quieter cluster" proves nothing;
// ninety seconds against two is something an operator can go and disagree with.
//
// Both numbers or neither, so they are asserted together. Drop either one from the
// view and the other has nothing to be compared with.
//
// Word this skip as a state, or send it without its wait, and this fails.
func TestAClusterPassedOverForBeingBusierArrivesWithBothWaits(t *testing.T) {
	h := newPlaceHarness(t, 9)
	prod := h.cluster(t, "prod", true)
	staging := h.cluster(t, "staging", true)
	h.measured(t, prod, 90*time.Second, 12)
	h.measured(t, staging, 2*time.Second, 12)
	h.available(t, prod)

	runID := h.runRanked(t, target(prod), target(staging))
	p := h.placement(t, runID)

	if p.Choice != 2 || p.Name != "staging" {
		t.Fatalf("the run ran on choice %d, %q, want the second choice staging", p.Choice, p.Name)
	}
	if len(p.Skipped) != 1 || p.Skipped[0].Name != "prod" {
		t.Fatalf("the view passes over %+v, want prod alone", p.Skipped)
	}
	if p.Skipped[0].Reason != clusterBusier {
		t.Fatalf("prod was passed over for %q, want %q: it could have taken this run", p.Skipped[0].Reason, clusterBusier)
	}
	if p.Skipped[0].PodWaitSeconds == nil {
		t.Fatal("prod was passed over for being busier and the view gives no number, so the reader is told a story they cannot check")
	}
	if got := *p.Skipped[0].PodWaitSeconds; got != 90 {
		t.Fatalf("the view says pods on prod waited %ds, want 90", got)
	}
	if p.PodWaitSeconds == nil {
		t.Fatal("the view says what prod was waiting and not what staging was waiting, which is half a comparison")
	}
	if got := *p.PodWaitSeconds; got != 2 {
		t.Fatalf("the view says pods on staging waited %ds, want 2", got)
	}
}

// TestARunThatGotWhatItAskedForExplainsNothing: the view is for a run that went
// somewhere its submitter did not choose. A first choice that took the run is the
// answer to "why here" on its own, and an explanation on every run view is one
// more thing to read past on the runs that need no explaining.
//
// Emit the placement whatever the choice was and this fails.
func TestARunThatGotWhatItAskedForExplainsNothing(t *testing.T) {
	h := newPlaceHarness(t, 9)
	prod := h.cluster(t, "prod", true)
	staging := h.cluster(t, "staging", true)

	runID := h.runRanked(t, target(prod), target(staging))
	if p := store.DecodePlacement(h.run(t, runID).Placement); p.Choice != 1 {
		t.Fatalf("the run took choice %d, so it did not get its first choice and this test proves nothing", p.Choice)
	}
	if d := h.view(t, runID); d.Placement != nil {
		t.Fatalf("a run that went to its first choice explains itself anyway: %+v", d.Placement)
	}
}
