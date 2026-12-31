package store

import (
	"testing"
	"time"
)

// TestRunVerdictFlagsSeparateTheEndFromTheAnswer is the Memory half; the Postgres
// half is in run_verdict_flags_postgres_integration_test.go.
func TestRunVerdictFlagsSeparateTheEndFromTheAnswer(t *testing.T) {
	runVerdictFlagsSeparateTheEndFromTheAnswer(t, NewMemory())
}

// runVerdictFlagsSeparateTheEndFromTheAnswer covers the edges the four transient flags have to
// tell apart, run against both stores.
//
// JustTerminal is a run arriving at its end and it is what a per-run namespace is
// released on, so it has to stay false when an already-terminal run changes its
// answer, or the release fires twice. JustOverturned is that same change, and it is
// what the check run on the commit is re-posted from, because a check saying failure
// is wrong the moment the row stops saying it. JustUnfailed is narrower again: a run
// leaving a failure, which is the only edge where somebody was emailed something that
// has since stopped being true.
//
// Each case starts from a row already sitting on its "from" phase, because that is
// what the store reads: the previous phase comes off the row and not off the patch.
func runVerdictFlagsSeparateTheEndFromTheAnswer(t *testing.T, s RunStore) {
	t.Helper()
	cases := []struct {
		name       string
		from       string
		patch      RunStatusUpdate
		wantPhase  string
		failed     bool
		terminal   bool
		overturned bool
		unfailed   bool
	}{
		{
			name: "a dispatched run reaches its end", from: "PENDING",
			patch: RunStatusUpdate{Phase: "FAILED"}, wantPhase: "FAILED",
			failed: true, terminal: true,
		},
		{
			name: "the connector redelivers the same failure", from: "FAILED",
			patch: RunStatusUpdate{Phase: "FAILED"}, wantPhase: "FAILED",
		},
		{
			// The restart shape, and the row that left the commit red.
			name: "failed straight to succeeded", from: "FAILED",
			patch: RunStatusUpdate{Phase: "SUCCEEDED"}, wantPhase: "SUCCEEDED",
			overturned: true, unfailed: true,
		},
		{
			name: "corrected by way of running", from: "FAILED",
			patch: RunStatusUpdate{Phase: "RUNNING"}, wantPhase: "RUNNING",
			overturned: true, unfailed: true,
		},
		{
			// Nothing to retract, but failure and action_required are different colours.
			name: "one terminal failure replaced by another", from: "FAILED",
			patch: RunStatusUpdate{Phase: "ERROR"}, wantPhase: "ERROR",
			overturned: true,
		},
		{
			// The other direction: a green commit that has to go red.
			name: "a green run turns out to have failed", from: "SUCCEEDED",
			patch: RunStatusUpdate{Phase: "FAILED"}, wantPhase: "FAILED",
			failed: true, overturned: true,
		},
		{
			name: "a patch that carries no phase at all", from: "FAILED",
			patch: RunStatusUpdate{Progress: "3/5"}, wantPhase: "FAILED",
		},
		{
			name: "a queued run starts", from: "PENDING",
			patch: RunStatusUpdate{Phase: "RUNNING"}, wantPhase: "RUNNING",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := "cmd-" + tc.name
			if _, err := s.CreateRun(Run{
				OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1",
				CommandID: cmd, Phase: tc.from,
			}); err != nil {
				t.Fatalf("CreateRun: %v", err)
			}
			u := tc.patch
			u.OwnerID, u.ConnectorID, u.CommandID = "alice", "conn-1", cmd
			got, err := s.UpdateRunStatus(u)
			if err != nil {
				t.Fatalf("UpdateRunStatus: %v", err)
			}
			if got.Phase != tc.wantPhase {
				t.Fatalf("phase = %q, want %q", got.Phase, tc.wantPhase)
			}
			if got.JustFailed != tc.failed {
				t.Errorf("JustFailed = %v, want %v for %s to %s", got.JustFailed, tc.failed, tc.from, tc.wantPhase)
			}
			if got.JustTerminal != tc.terminal {
				t.Errorf("JustTerminal = %v, want %v for %s to %s; this is what releases the run's namespace, and it releases nothing twice",
					got.JustTerminal, tc.terminal, tc.from, tc.wantPhase)
			}
			if got.JustOverturned != tc.overturned {
				t.Errorf("JustOverturned = %v, want %v for %s to %s; this is what re-posts the check run to the commit",
					got.JustOverturned, tc.overturned, tc.from, tc.wantPhase)
			}
			if got.JustUnfailed != tc.unfailed {
				t.Errorf("JustUnfailed = %v, want %v for %s to %s; this is what withdraws the email that said it failed",
					got.JustUnfailed, tc.unfailed, tc.from, tc.wantPhase)
			}
			if got.JustTerminal && got.JustOverturned {
				t.Fatal("one patch both ended a run and overturned one, so the namespace release now rides an overturn too")
			}
		})
	}

	// Nobody was alerted to a rejection, so retrying the run withdraws nothing, whichever of the
	// retry and the report comes first. A real failure after the retry is withdrawn as usual.
	for name, late := range map[string]bool{"retry recorded first": false, "report first": true} {
		t.Run("a rejected run is retried, "+name, func(t *testing.T) {
			cmd, now := "cmd-rejected-"+name, time.Now().UTC().Truncate(time.Second)
			id, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: cmd, Phase: "RUNNING"})
			if err != nil {
				t.Fatalf("CreateRun: %v", err)
			}
			decide := func(kind string, at time.Time) {
				t.Helper()
				if err := s.(RunDecisionStore).AddRunDecision(id, "alice", RunDecision{Kind: kind, Steps: "gate", At: at}); err != nil {
					t.Fatalf("AddRunDecision: %v", err)
				}
			}
			report := func(phase string, finished *time.Time) Run {
				t.Helper()
				got, err := s.UpdateRunStatus(RunStatusUpdate{OwnerID: "alice", ConnectorID: "conn-1", CommandID: cmd, Phase: phase, FinishedAt: finished})
				if err != nil {
					t.Fatalf("UpdateRunStatus: %v", err)
				}
				return got
			}
			ended, failedAgain := now.Add(time.Minute), now.Add(time.Hour)
			decide(RunRejected, now)
			report("FAILED", &ended)
			if !late {
				decide(RunRetried, now.Add(2*time.Minute))
			}
			if report("RUNNING", nil).JustUnfailed {
				t.Error("JustUnfailed after a rejection; the team is told a failure it never heard of did not happen")
			}
			if late {
				decide(RunRetried, now.Add(2*time.Minute))
			}
			report("FAILED", &failedAgain)
			if !report("RUNNING", nil).JustUnfailed {
				t.Error("a real failure after the retry was not withdrawn")
			}
		})
	}
}
