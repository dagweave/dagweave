// One table over the columns a run list hands back, driven over both stores. The three lists
// select 25 of the 33 columns and the read still selects all of them, so the failures are quiet: a
// payload column back on the list is a page that weighs megabytes again and answers every
// assertion it did before, and a scalar off the list is an empty field on a row nobody can explain.
// The expectations are written down instead of read off runFields, because a test that takes its
// answer from the table it is testing moves with the mutation.
package store

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"
)

// The payload columns, which a list must not carry.
var runListDropped = []string{"Nodes", "Artifacts", "Logs", "Resources", "Params", "InputArtifacts", "UploadArtifacts", "Manifest", "Placement", "Annotations", "Outputs", "GitSource", "NodeStarts"}

// The transient signals UpdateRunStatus raises; no column holds any of them.
var runNeverStored = []string{"JustFailed", "JustTerminal", "JustOverturned", "JustUnfailed", "JustAwaiting"}

func runRunListColumns(t *testing.T, s RunStore) {
	t.Helper()
	const owner, wf, conn = "alice", "wf-cols", "conn-cols"
	at := time.Date(2026, 8, 8, 9, 0, 0, 0, time.UTC)
	started, finished, dispatchedAt := at.Add(time.Second), at.Add(time.Minute), at.Add(2*time.Second)

	full := Run{
		ID:               "run-dispatched",
		OwnerID:          owner,
		ConnectorID:      conn,
		WorkflowID:       wf,
		TriggerID:        "trg-1",
		CommandID:        "cmd-1",
		ArgoNamespace:    "argo-prod",
		ArgoName:         "nightly-etl-x7k2m",
		ArgoUID:          "uid-dispatched",
		ArgoInstanceID:   "argo-eu-central-1",
		Phase:            "FAILED",
		Message:          "workflow failed",
		Progress:         "19/20",
		Nodes:            json.RawMessage(`[{"id":"n1","name":"extract","phase":"FAILED"}]`),
		Artifacts:        json.RawMessage(`[{"name":"out","bucket":"b","key":"k"}]`),
		Logs:             json.RawMessage(`[{"nodeId":"n1","location":"s3://b/n1.log"}]`),
		StartedAt:        &started,
		FinishedAt:       &finished,
		CreatedAt:        at,
		Source:           "cron",
		ActorID:          "usr-1",
		Resources:        json.RawMessage(`{"n1":{"requests":{"cpu":"500m"}}}`),
		RootCauseNode:    "extract",
		RootCauseMessage: "exit code 1",
		AwaitingStep:     "approve-prod",
		Decisions:        json.RawMessage(`[{"kind":"approved","steps":"approve-prod"}]`),
		StopRequested:    true,
		StoppedBy:        "dana@example.com",
		Suspended:        true,
		NodeStarts:       json.RawMessage(`{"s1":["2026-01-01T00:00:00Z"]}`),
		Params:           json.RawMessage(`{"shards":"64"}`),
		InputArtifacts:   json.RawMessage(`{"rows.csv":"a,b\n1,2\n"}`),
		UploadArtifacts:  json.RawMessage(`{"fixture.png":"iVBORw0KGgo="}`),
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
		SharedAt:         &finished,
		TraceID:          "4bf92f3577b34da6a3ce929d0e0e4736",
	}

	// Fatal and ahead of the subtests: an unset field passes both halves of every case below.
	fields := reflect.VisibleFields(reflect.TypeOf(Run{}))
	for _, f := range fields {
		if slices.Contains(runNeverStored, f.Name) {
			continue
		}
		if reflect.ValueOf(full).FieldByIndex(f.Index).IsZero() {
			t.Fatalf("the fixture leaves Run.%s at its zero value, so nothing below can tell a column the list dropped from one the fixture never set", f.Name)
		}
	}

	// Adopted is the one field the two rows disagree about: no list holds both populations.
	dispatched := full
	dispatched.Adopted = false
	dispatched.Archived = false
	adopted := full
	adopted.ID, adopted.ArgoUID = "run-adopted", "uid-adopted"
	for _, r := range []Run{dispatched, adopted} {
		if _, err := s.CreateRun(r); err != nil {
			t.Fatalf("CreateRun %s: %v", r.ID, err)
		}
	}

	t.Run("the read still carries every column", func(t *testing.T) {
		got, err := s.GetRun(dispatched.ID, owner)
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		for _, f := range fields {
			if slices.Contains(runNeverStored, f.Name) || f.Name == "Adopted" || f.Name == "Archived" {
				continue
			}
			if reflect.ValueOf(got).FieldByIndex(f.Index).IsZero() {
				t.Fatalf("GetRun returned Run.%s empty; the lists are what got narrowed, and the run view is the one caller that needs the payload columns", f.Name)
			}
		}
	})

	for _, list := range []struct {
		name string
		want Run
		page func() ([]Run, error)
	}{
		{"ListRunsPaged", dispatched, func() ([]Run, error) { return s.ListRunsPaged(owner, "", 0, 0, true, RunFilter{}) }},
		{"ListAdoptedRuns", adopted, func() ([]Run, error) { return s.ListAdoptedRuns(owner, "", []string{conn}, 0, 0, RunFilter{}) }},
		{"ListRunsByWorkflow", dispatched, func() ([]Run, error) {
			return s.ListRunsByWorkflow(owner, wf, "", true, time.Time{}, 0, 0, nil)
		}},
	} {
		t.Run(list.name, func(t *testing.T) {
			rows, err := list.page()
			if err != nil {
				t.Fatalf("%s: %v", list.name, err)
			}
			if len(rows) != 1 {
				t.Fatalf("%s returned %d rows, want the 1 the fixture put in its population", list.name, len(rows))
			}
			got := rows[0]
			for _, f := range fields {
				if slices.Contains(runNeverStored, f.Name) {
					continue
				}
				value := reflect.ValueOf(got).FieldByIndex(f.Index)
				if slices.Contains(runListDropped, f.Name) {
					if !value.IsZero() {
						t.Fatalf("%s returned Run.%s, %d bytes of it, want it empty; nothing on a list row renders that column, and 200 rows of it is the megabytes this page stopped reading",
							list.name, f.Name, value.Len())
					}
					continue
				}
				want := reflect.ValueOf(list.want).FieldByIndex(f.Index)
				if !runFieldSame(value, want) {
					t.Fatalf("%s returned Run.%s = %v, want %v; the list sheds payload columns and nothing else, and a scalar that comes back empty or holding its neighbour's value is a row nobody can question",
						list.name, f.Name, value.Interface(), want.Interface())
				}
			}
		})
	}
}

// runFieldSame compares two Run fields, letting a timestamp round-trip through
// Postgres in another location and JSONB come back respaced and reordered.
func runFieldSame(got, want reflect.Value) bool {
	switch x := got.Interface().(type) {
	case time.Time:
		return x.Equal(want.Interface().(time.Time))
	case *time.Time:
		y, _ := want.Interface().(*time.Time)
		if x == nil || y == nil {
			return x == y
		}
		return x.Equal(*y)
	case json.RawMessage:
		var a, b any
		if json.Unmarshal(x, &a) == nil && json.Unmarshal(want.Interface().(json.RawMessage), &b) == nil {
			return reflect.DeepEqual(a, b)
		}
	}
	return reflect.DeepEqual(got.Interface(), want.Interface())
}

// The memory half of the table, in `go test ./store/` with no tag.
func TestMemoryRunListColumns(t *testing.T) {
	runRunListColumns(t, NewMemory())
}
