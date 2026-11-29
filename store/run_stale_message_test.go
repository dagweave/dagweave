package store

import (
	"testing"
	"time"
)

// The wait notice is Argo's own wording, copied onto the row by the connector.
const lockWaitNotice = "Waiting for argo/Mutex/dagweave-image-build lock. Lock status: 0/1"

// TestRunLosesTheWaitNoticeWhenItEnds is the Memory half; the Postgres half is in
// run_stale_message_postgres_integration_test.go.
func TestRunLosesTheWaitNoticeWhenItEnds(t *testing.T) {
	runLosesTheWaitNoticeWhenItEnds(t, NewMemory())
}

// TestRunKeepsAMessageStillWorthSaying is the other direction, and is what stops the
// clear above from being an unconditional wipe.
func TestRunKeepsAMessageStillWorthSaying(t *testing.T) {
	runKeepsAMessageStillWorthSaying(t, NewMemory())
}

// runLosesTheWaitNoticeWhenItEnds drives the four patches production applies, in order,
// to a run that queues behind the image-build mutex and then goes green.
//
// Argo reports the lock as the workflow's message while it waits and has nothing to say
// Argo reports the lock as the workflow's message while it waits and has nothing to say once the
// wait is over, so every patch after the first carries an empty message. A write guarded on the
// message being non-empty would never take the notice off, and the last non-empty thing written
// would win forever.
func runLosesTheWaitNoticeWhenItEnds(t *testing.T, s RunStore) {
	t.Helper()
	startedAt := time.Date(2026, 8, 17, 9, 41, 12, 0, time.UTC)
	finishedAt := time.Date(2026, 8, 17, 10, 3, 58, 0, time.UTC)

	id, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-lock", Phase: "PENDING"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	patch := func(u RunStatusUpdate) Run {
		t.Helper()
		u.OwnerID, u.ConnectorID, u.CommandID = "alice", "conn-1", "cmd-lock"
		r, err := s.UpdateRunStatus(u)
		if err != nil {
			t.Fatalf("UpdateRunStatus %s: %v", u.Phase, err)
		}
		return r
	}

	// The connector reports the workflow sitting behind the mutex.
	if run := patch(RunStatusUpdate{Phase: "PENDING", Message: lockWaitNotice}); run.Message != lockWaitNotice {
		t.Fatalf("message = %q, want the lock notice; nothing below proves anything unless it landed", run.Message)
	}

	// Still queued, and a second report of the same phase must not cost the row its reason.
	if run := patch(RunStatusUpdate{Phase: "PENDING"}); run.Message != lockWaitNotice {
		t.Fatalf("message = %q, want the lock notice kept: the run is still waiting and a PENDING row that will not say why is what the notice is there for", run.Message)
	}

	// The lock frees, and this change leaves the RUNNING window alone: only an ending clears.
	if run := patch(RunStatusUpdate{Phase: "RUNNING", StartedAt: &startedAt}); run.Message != lockWaitNotice {
		t.Fatalf("message = %q, want the lock notice still: PENDING to RUNNING is not what this clears on", run.Message)
	}

	// The run ends, saying nothing, which is the patch that has to clear the notice.
	run := patch(RunStatusUpdate{Phase: "SUCCEEDED", FinishedAt: &finishedAt})
	if run.Message != "" {
		t.Fatalf("a SUCCEEDED run still says %q; the wait it describes ended two patches ago", run.Message)
	}
	if run.JustOverturned {
		t.Fatal("the ending was reported as an overturn, so the per-run namespace release now rides a run that simply finished")
	}

	stored, err := s.GetRun(id, "alice")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if stored.Message != "" {
		t.Fatalf("stored message = %q; the returned copy was cleaned and the row was not, so every reader of GET /api/runs still sees it", stored.Message)
	}
}

// runKeepsAMessageStillWorthSaying pins the three shapes that look like the one above
// and must survive it: an ending that has its own account of itself, a redelivery of an
// ending already recorded, and dagweave's own note that a verdict was reversed.
func runKeepsAMessageStillWorthSaying(t *testing.T, s RunStore) {
	t.Helper()
	failedAt := time.Date(2026, 8, 17, 11, 15, 2, 0, time.UTC)
	finishedAt := time.Date(2026, 8, 17, 12, 30, 9, 0, time.UTC)
	patch := func(cmd string, u RunStatusUpdate) Run {
		t.Helper()
		u.OwnerID, u.ConnectorID, u.CommandID = "alice", "conn-1", cmd
		r, err := s.UpdateRunStatus(u)
		if err != nil {
			t.Fatalf("UpdateRunStatus %s %s: %v", cmd, u.Phase, err)
		}
		return r
	}

	// An ending that says why it ended keeps what it said, and a redelivery does not undo that.
	if _, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1", CommandID: "cmd-oom", Phase: "RUNNING"}); err != nil {
		t.Fatalf("CreateRun oom: %v", err)
	}
	if run := patch("cmd-oom", RunStatusUpdate{Phase: "FAILED", Message: "exit 137 (OOMKilled)", FinishedAt: &failedAt}); run.Message != "exit 137 (OOMKilled)" {
		t.Fatalf("message = %q, want the failure's own account of itself", run.Message)
	}
	if run := patch("cmd-oom", RunStatusUpdate{Phase: "FAILED"}); run.Message != "exit 137 (OOMKilled)" {
		t.Fatalf("message = %q, want the first FAILED's message: a redelivery is not a run arriving anywhere and must not erase why it failed", run.Message)
	}

	// A reaped run carries dagweave's note about the reversal to its real ending.
	const overturned = "a later report replaced an earlier FAILED verdict on this run"
	if _, err := s.CreateRun(Run{OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-2", CommandID: "cmd-reaped", Phase: "PENDING", Message: lockWaitNotice}); err != nil {
		t.Fatalf("CreateRun reaped: %v", err)
	}
	patch("cmd-reaped", RunStatusUpdate{Phase: "FAILED", Message: "no response from the connector", FinishedAt: &failedAt})
	if run := patch("cmd-reaped", RunStatusUpdate{Phase: "RUNNING"}); run.Message != overturned {
		t.Fatalf("message = %q, want %q", run.Message, overturned)
	}
	if run := patch("cmd-reaped", RunStatusUpdate{Phase: "SUCCEEDED", FinishedAt: &finishedAt}); run.Message != overturned {
		t.Fatalf("message = %q, want the overturn note: dagweave wrote it about the row rather than copying it off a cluster, and counting these rows is how the watchdog's misfire was measured", run.Message)
	}
}
