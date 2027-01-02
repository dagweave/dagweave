package api

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// A step retried more than once has a divider before each later execution, from the starts the
// run kept as they were reported, including across a report that has dropped the node.
func TestALogOfAStepRetriedTwiceMarksEachExecution(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	run, _ := h.store.GetRun(id, store.GlobalOwner)
	base := time.Date(2026, 1, 1, 7, 0, 0, 0, time.UTC)
	var entries []lokiEntry
	for i, line := range []string{"a", "b", "c"} {
		at := base.Add(time.Duration(i) * time.Minute)
		entries = append(entries, lokiEntry{ns: strconv.FormatInt(at.UnixNano(), 10), txt: line})
		node, _ := json.Marshal([]map[string]any{{"id": "n1", "phase": "FAILED", "startedAt": at}})
		for _, nodes := range []string{string(node), "[]", string(node)} {
			if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
				CommandID: run.CommandID, Phase: "RUNNING", Nodes: json.RawMessage(nodes)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	run, _ = h.store.GetRun(id, store.GlobalOwner)
	got := strings.Join(markAttempts(run, "n1")(entries, true), "\n")
	mark := func(at string) string {
		return "--- This step was run again at 2026-01-01 " + at + " UTC. The lines above are from an earlier attempt. ---"
	}
	if want := "a\n" + mark("07:01:00") + "\nb\n" + mark("07:02:00") + "\nc"; got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}
