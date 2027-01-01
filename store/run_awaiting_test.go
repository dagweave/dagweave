package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestAwaitingFromNodes(t *testing.T) {
	cases := []struct {
		name, phase, nodes, want string
	}{
		{"no suspend", "RUNNING", `[{"id":"a","name":"build","phase":"RUNNING","type":"Pod"}]`, ""},
		{"suspend running", "RUNNING", `[{"id":"a","name":"build","phase":"SUCCEEDED","type":"Pod"},{"id":"b","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`, "approve-prod"},
		{"suspend succeeded", "RUNNING", `[{"id":"b","name":"approve-prod","phase":"SUCCEEDED","type":"Suspend"}]`, ""},
		{"two waiting", "RUNNING", `[{"id":"b","name":"approve-eu","phase":"RUNNING","type":"Suspend"},{"id":"c","name":"approve-us","phase":"RUNNING","type":"Suspend"}]`, "approve-eu, approve-us"},
		{"terminal run with a stale running node", "FAILED", `[{"id":"b","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`, ""},
		{"nameless suspend reads as its id", "PENDING", `[{"id":"b","phase":"RUNNING","type":"Suspend"}]`, "b"},
		{"timed suspend", "RUNNING", `[{"id":"b","name":"cool-off","phase":"RUNNING","type":"Suspend","suspendDuration":"30m"}]`, ""},
		{"timed and untimed suspend", "RUNNING", `[{"id":"b","name":"cool-off","phase":"RUNNING","type":"Suspend","suspendDuration":"{{inputs.parameters.wait}}"},{"id":"c","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`, "approve-prod"},
		{"no nodes", "RUNNING", ``, ""},
	}
	for _, c := range cases {
		if got := awaitingFromNodes(c.phase, json.RawMessage(c.nodes)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestMemoryRunAwaitingStepFollowsNodes(t *testing.T) {
	runAwaitingStepFollowsNodes(t, NewMemory())
}

// runAwaitingStepFollowsNodes drives a run through a Suspend step and reads it back through the
// phase=approval filter, the way the Needs approval tab does. It runs on Memory and on Postgres.
func runAwaitingStepFollowsNodes(t *testing.T, s RunStore) {
	t.Helper()
	for _, id := range []string{"cmd-wait", "cmd-plain"} {
		if _, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: id, Phase: "PENDING"}); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}
	patch := func(cmd, phase, nodes string) Run {
		t.Helper()
		u := RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: cmd, Phase: phase}
		if nodes != "" {
			u.Nodes = json.RawMessage(nodes)
		}
		r, err := s.UpdateRunStatus(u)
		if err != nil {
			t.Fatalf("UpdateRunStatus: %v", err)
		}
		return r
	}
	list := func(phase string) []Run {
		t.Helper()
		rs, err := s.ListRunsByWorkflow("alice", "wf-1", phase, false, time.Time{}, 50, 0, nil)
		if err != nil {
			t.Fatalf("ListRunsByWorkflow %q: %v", phase, err)
		}
		return rs
	}
	const waiting = `[{"id":"b","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`
	patch("cmd-plain", "RUNNING", `[{"id":"p","name":"build","phase":"RUNNING","type":"Pod"}]`)
	if r := patch("cmd-wait", "RUNNING", waiting); r.AwaitingStep != "approve-prod" {
		t.Fatalf("awaiting = %q, want approve-prod", r.AwaitingStep)
	}
	if got := list("approval"); len(got) != 1 || got[0].AwaitingStep != "approve-prod" {
		t.Fatalf("phase=approval listed %d runs, want only the waiting one", len(got))
	}
	if got := list("RUNNING"); len(got) != 1 {
		t.Fatalf("phase=RUNNING listed %d runs, want one: a run that needs approval is not listed as running", len(got))
	}
	health, err := s.WorkflowsHealth("alice", time.Now().Add(-time.Hour), time.Now().Add(-30*time.Minute))
	if err != nil || len(health) != 1 || health[0].NeedsApproval != 1 || health[0].Running != 1 {
		t.Fatalf("health = %+v, %v; want one running run and one needing approval", health, err)
	}
	// A report with no nodes keeps the stored nodes, so the step still waits.
	if r := patch("cmd-wait", "RUNNING", ""); r.AwaitingStep != "approve-prod" {
		t.Fatalf("awaiting = %q after a report without nodes, want it kept", r.AwaitingStep)
	}
	// Approved: the node finishes.
	if r := patch("cmd-wait", "RUNNING", `[{"id":"b","name":"approve-prod","phase":"SUCCEEDED","type":"Suspend"}]`); r.AwaitingStep != "" {
		t.Fatalf("awaiting = %q after approval, want empty", r.AwaitingStep)
	}
	if got := list("approval"); len(got) != 0 {
		t.Fatalf("phase=approval listed %d runs after approval, want none", len(got))
	}
	// A run that ends while paused stops reading as waiting.
	patch("cmd-wait", "RUNNING", waiting)
	if r := patch("cmd-wait", "FAILED", ""); r.AwaitingStep != "" {
		t.Fatalf("awaiting = %q on a failed run, want empty", r.AwaitingStep)
	}
}
