// One table over the read that narrows a run to one node, driven over both stores. The failures
// are quiet in both directions: a narrowing that does not narrow answers every assertion the whole
// run answers while the log click still carries the fan-out, and a narrowing that drops the wrong
// half leaves the caller reading an empty node list and concluding the node has no phase. So every
// field is checked against what GetRun returns for the same row, and the two narrowed columns are
// checked against the entries GetRun's own lists hold for the node.
package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

// The two columns the narrowing touches; every other field must survive it.
var runNodeLogNarrowed = []string{"Nodes", "Logs"}

func runRunNodeLogs(t *testing.T, s RunStore) {
	t.Helper()
	const owner, wf, conn = "alice", "wf-nodelogs", "conn-nodelogs"
	// Three of each and the target in the middle: first or last would pass by luck.
	const target = "step-2"
	at := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	started, finished, dispatchedAt := at.Add(time.Second), at.Add(time.Minute), at.Add(2*time.Second)

	full := Run{
		ID:             "run-nodelogs",
		OwnerID:        owner,
		ConnectorID:    conn,
		WorkflowID:     wf,
		TriggerID:      "trg-1",
		CommandID:      "cmd-1",
		ArgoNamespace:  "argo-prod",
		ArgoName:       "nightly-etl-x7k2m",
		ArgoUID:        "uid-nodelogs",
		ArgoInstanceID: "argo-eu-central-1",
		Phase:          "FAILED",
		Message:        "workflow failed",
		Progress:       "3/3",
		Nodes: json.RawMessage(`[
			{"id":"step-1","name":"extract","phase":"SUCCEEDED"},
			{"id":"step-2","name":"transform","phase":"FAILED","message":"exit code 1"},
			{"id":"step-3","name":"load","phase":"PENDING"}]`),
		Artifacts: json.RawMessage(`[{"name":"out","bucket":"b","key":"k"}]`),
		Logs: json.RawMessage(`[
			{"nodeId":"step-1","location":"s3://b/step-1.log"},
			{"nodeId":"step-2","location":"s3://b/step-2.log"},
			{"nodeId":"step-3","location":"s3://b/step-3.log"}]`),
		StartedAt:        &started,
		FinishedAt:       &finished,
		CreatedAt:        at,
		Source:           "cron",
		ActorID:          "usr-1",
		Resources:        json.RawMessage(`{"step-2":{"requests":{"cpu":"500m"}}}`),
		RootCauseNode:    "transform",
		RootCauseMessage: "exit code 1",
		AwaitingStep:     "approve-prod",
		Decisions:        json.RawMessage(`[{"kind":"approved","steps":"approve-prod"}]`),
		StopRequested:    true,
		StoppedBy:        "dana@example.com",
		Suspended:        true,
		NodeStarts:       json.RawMessage(`{"s1":["2026-01-01T00:00:00Z"]}`),
		Params:           json.RawMessage(`{"shards":"64"}`),
		InputArtifacts:   json.RawMessage(`{"rows.csv":"a,b\n1,2\n"}`),
		UploadArtifacts:  json.RawMessage(`{"big.bin":{"filename":"quarterly.csv","content":"AAAA"}}`),
		TriggeredBy:      json.RawMessage(`{"kind":"user","id":"u1"}`),
		Annotations:      json.RawMessage(`{"acme.example.com/env":"pr-1"}`),
		Outputs:          json.RawMessage(`{"parameters":[{"name":"url","value":"https://x"}]}`),
		GitSource:        json.RawMessage(`{"repo":"acme/flows","sha":"abc123"}`),
		Test:             true,
		Manifest:         "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\n",
		Adopted:          true,
		Archived:         true,
		ParentRunID:      "run-parent",
		StartFingerprint: "fp-1",
		IRHash:           "sha256:6b86b273",
		TeamIDs:          []string{"team-1"},
		DispatchedAt:     &dispatchedAt,
		Placement:        json.RawMessage(`{"choice":1}`),
		LocalOwnerUserID: "usr-1",
		SharedAt:         &dispatchedAt,
		TraceID:          "4bf92f3577b34da6a3ce929d0e0e4736",
	}

	// Fatal and ahead of the subtests: an unset field passes both halves of every case below.
	fields := reflect.VisibleFields(reflect.TypeOf(Run{}))
	for _, f := range fields {
		if slices.Contains(runNeverStored, f.Name) {
			continue
		}
		if reflect.ValueOf(full).FieldByIndex(f.Index).IsZero() {
			t.Fatalf("the fixture leaves Run.%s at its zero value, so nothing below can tell a column the narrowed read dropped from one the fixture never set", f.Name)
		}
	}
	if _, err := s.CreateRun(full); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	wide, err := s.GetRun(full.ID, owner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if n := len(decodeList(t, wide.Nodes)); n < 2 {
		t.Fatalf("GetRun returned %d nodes, so a read that narrowed nothing would pass every case below", n)
	}

	got, err := s.GetRunForNodeLogs(full.ID, owner, target)
	if err != nil {
		t.Fatalf("GetRunForNodeLogs: %v", err)
	}

	t.Run("it narrows the two lists and carries every other column whole", func(t *testing.T) {
		for _, f := range fields {
			if slices.Contains(runNeverStored, f.Name) || slices.Contains(runNodeLogNarrowed, f.Name) {
				continue
			}
			value := reflect.ValueOf(got).FieldByIndex(f.Index)
			want := reflect.ValueOf(wide).FieldByIndex(f.Index)
			if !runFieldSame(value, want) {
				t.Fatalf("GetRunForNodeLogs returned Run.%s = %v, want the %v GetRun returns; this read narrows two lists and nothing else, and a scalar that comes back empty or holding its neighbour's value is a row nobody can question",
					f.Name, value.Interface(), want.Interface())
			}
		}
	})

	t.Run("the node list is the node's own entry", func(t *testing.T) {
		want := entriesFor(t, wide.Nodes, "id", target)
		if got := decodeList(t, got.Nodes); !reflect.DeepEqual(got, want) {
			t.Fatalf("GetRunForNodeLogs returned nodes %v, want %v; the Loki source reads this node's phase off here, and a list that is empty or holds somebody else's node kills the collecting state and the failed-only retention",
				got, want)
		}
	})

	t.Run("the pointer list is the node's own pointer", func(t *testing.T) {
		want := entriesFor(t, wide.Logs, "nodeId", target)
		if got := decodeList(t, got.Logs); !reflect.DeepEqual(got, want) {
			t.Fatalf("GetRunForNodeLogs returned logs %v, want %v; the pointer source answers the endpoint off here", got, want)
		}
	})

	t.Run("a node the run does not have is an answer, not an error", func(t *testing.T) {
		none, err := s.GetRunForNodeLogs(full.ID, owner, "step-nope")
		if err != nil {
			t.Fatalf("GetRunForNodeLogs for an absent node: %v", err)
		}
		if got := decodeList(t, none.Nodes); len(got) != 0 {
			t.Fatalf("nodes came back %v for a node the run does not have, want nothing", got)
		}
		if got := decodeList(t, none.Logs); len(got) != 0 {
			t.Fatalf("logs came back %v for a node the run does not have, want nothing", got)
		}
		if none.ID != full.ID {
			t.Fatalf("the run came back as %q; an unknown node narrows the lists and leaves the run alone", none.ID)
		}
	})

	t.Run("a list that is not an array has no entry, and is not an error", func(t *testing.T) {
		odd := full
		odd.ID, odd.ArgoUID = "run-nodelogs-null", "uid-nodelogs-null"
		odd.Nodes, odd.Logs = json.RawMessage(`null`), json.RawMessage(`null`)
		if _, err := s.CreateRun(odd); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		if _, err := s.GetRun(odd.ID, owner); err != nil {
			t.Fatalf("GetRun over a non-array list: %v; the premise of the case below is that the read being replaced serves this row", err)
		}
		got, err := s.GetRunForNodeLogs(odd.ID, owner, target)
		if err != nil {
			t.Fatalf("GetRunForNodeLogs over a non-array list: %v; GetRun answers every row in the table and so must this, which is why the SQL is a strict jsonpath and not jsonb_array_elements", err)
		}
		if n := decodeList(t, got.Nodes); len(n) != 0 {
			t.Fatalf("nodes came back %v off a column holding no array, want nothing", n)
		}
		if l := decodeList(t, got.Logs); len(l) != 0 {
			t.Fatalf("logs came back %v off a column holding no array, want nothing", l)
		}
	})

	t.Run("it is owner-scoped like the read it replaces", func(t *testing.T) {
		if _, err := s.GetRunForNodeLogs(full.ID, "mallory", target); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another owner got %v, want ErrNotFound; this read is the ownership check on the log endpoint", err)
		}
		if _, err := s.GetRunForNodeLogs("run-nope", owner, target); !errors.Is(err, ErrNotFound) {
			t.Fatalf("an unknown run got %v, want ErrNotFound", err)
		}
	})
}

// decodeList reads a stored per-node list as values, because the two stores agree
// on what a list holds and not on how jsonb spaces it.
func decodeList(t *testing.T, raw json.RawMessage) []map[string]any {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var out []map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out
}

// entriesFor is the answer written out of the whole list the other read returns,
// rather than off the narrowing being tested.
func entriesFor(t *testing.T, raw json.RawMessage, key, nodeID string) []map[string]any {
	t.Helper()
	out := []map[string]any{}
	for _, e := range decodeList(t, raw) {
		if id, ok := e[key].(string); ok && id == nodeID {
			out = append(out, e)
		}
	}
	return out
}

// The memory half of the table, in `go test ./store/` with no tag.
func TestMemoryRunNodeLogs(t *testing.T) {
	runRunNodeLogs(t, NewMemory())
}
