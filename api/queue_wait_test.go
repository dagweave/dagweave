package api

import (
	"testing"
)

// detail reads GET /api/runs/{id} twice: once decoded, once raw. The raw copy is
// what proves the queue wait and a node's lock wait are still two objects.
func (h *queueHarness) detail(t *testing.T, runID string) (runDetail, map[string]any) {
	t.Helper()
	var d runDetail
	getJSON(t, h.http.URL+"/api/runs/"+runID, &d)
	var raw map[string]any
	getJSON(t, h.http.URL+"/api/runs/"+runID, &raw)
	return d, raw
}

// TestRunThatNeverQueuedHasNoQueueWait pins the marker the history is read off.
// ClaimQueuedRun is the only thing that stamps dispatched_at, so a run that went
// straight to a cluster has none and must not be told it waited for one.
func TestRunThatNeverQueuedHasNoQueueWait(t *testing.T) {
	h := newQueueHarness(t, 2)
	straight := h.run(t)
	if got := h.phase(t, straight); got != "PENDING" {
		t.Fatalf("run phase = %q, want PENDING: it was under the cap", got)
	}

	d, raw := h.detail(t, straight)
	if d.QueueWait != nil {
		t.Fatalf("a run that never waited reports a queue wait: %+v", d.QueueWait)
	}
	if _, ok := raw["queueWait"]; ok {
		t.Fatalf("queueWait is in the body of a run that went straight out: %v", raw)
	}
}
