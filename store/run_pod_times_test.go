package store

import (
	"encoding/json"
	"testing"
)

func TestUpdateRunStatusKeepsPodTimesAfterThePodIsGone(t *testing.T) {
	runKeepsPodTimes(t, NewMemory())
}

// runKeepsPodTimes is the report sequence a CI cluster sends for every step. The pod times arrive
// while the step runs, then the report after podGC carries none, and they must not be wiped.
func runKeepsPodTimes(t *testing.T, s RunStore) {
	t.Helper()
	id, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-p", Phase: "PENDING"})
	if err != nil {
		t.Fatal(err)
	}
	report := func(nodes string) {
		t.Helper()
		if _, err := s.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: "cmd-p", Phase: "RUNNING", Nodes: json.RawMessage(nodes)}); err != nil {
			t.Fatal(err)
		}
	}
	report(`[{"id":"a","name":"clone","phase":"RUNNING","startedAt":"2026-09-24T09:16:50Z","podCreatedAt":"2026-09-24T09:16:51Z","podScheduledAt":"2026-09-24T09:16:52Z","containerStartedAt":"2026-09-24T09:16:56Z","hasPod":true}]`)
	// The pod is gone, and a new node has appeared that has never had a pod read.
	report(`[{"id":"a","name":"clone","phase":"SUCCEEDED","startedAt":"2026-09-24T09:16:50Z","finishedAt":"2026-09-24T09:16:59Z","hasPod":true},{"id":"b","name":"next","phase":"RUNNING","hasPod":true}]`)

	run, err := s.GetRun(id, "alice")
	if err != nil {
		t.Fatal(err)
	}
	var nodes []map[string]any
	if err := json.Unmarshal(run.Nodes, &nodes); err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes = %d, want 2", len(nodes))
	}
	a, b := nodes[0], nodes[1]
	for f, want := range map[string]string{
		"containerStartedAt": "2026-09-24T09:16:56Z",
		"podCreatedAt":       "2026-09-24T09:16:51Z",
		"podScheduledAt":     "2026-09-24T09:16:52Z",
	} {
		if a[f] != want {
			t.Errorf("a.%s = %v, want %s", f, a[f], want)
		}
		if _, ok := b[f]; ok {
			t.Errorf("b.%s = %v, want absent: nothing was ever read for it", f, b[f])
		}
	}
	// The rest of the node is this report's, not the last one's.
	if a["phase"] != "SUCCEEDED" || a["finishedAt"] != "2026-09-24T09:16:59Z" {
		t.Errorf("a lost this report's own fields: %v", a)
	}

	// A fresh reading wins over a remembered one.
	report(`[{"id":"a","name":"clone","phase":"SUCCEEDED","containerStartedAt":"2026-09-24T09:16:57Z"}]`)
	run, _ = s.GetRun(id, "alice")
	_ = json.Unmarshal(run.Nodes, &nodes)
	if nodes[0]["containerStartedAt"] != "2026-09-24T09:16:57Z" {
		t.Errorf("containerStartedAt = %v, want the fresh reading", nodes[0]["containerStartedAt"])
	}
}
