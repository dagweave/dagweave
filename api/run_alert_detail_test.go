package api

import (
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// TestAFailureAlertDoesNotBlameTheLockItWaitedOn: failureDetail falls back to the
// run's message, which the failure email, the Slack post and the GitHub check
// summary all carry. A run that queued behind the image-build mutex carries Argo's
// lock notice, and a later failure does not always bring a message to replace it:
// the connector copies wf.Status.Message verbatim and Argo often leaves it empty.
//
// The patches are the ones a connector sends, applied through the real store,
// because the bug is in how they compose.
func TestAFailureAlertDoesNotBlameTheLockItWaitedOn(t *testing.T) {
	const lock = "Waiting for argo/Mutex/dagweave-image-build lock. Lock status: 0/1"
	mem := store.NewMemory()
	if _, err := mem.CreateRun(store.Run{
		OwnerID: "alice", ConnectorID: "conn-1", WorkflowID: "wf-1",
		CommandID: "cmd-1", Phase: "PENDING",
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	patch := func(u store.RunStatusUpdate) store.Run {
		t.Helper()
		u.OwnerID, u.ConnectorID, u.CommandID = "alice", "conn-1", "cmd-1"
		r, err := mem.UpdateRunStatus(u)
		if err != nil {
			t.Fatalf("UpdateRunStatus %s: %v", u.Phase, err)
		}
		return r
	}

	startedAt := time.Date(2026, 8, 17, 9, 41, 12, 0, time.UTC)
	patch(store.RunStatusUpdate{Phase: "PENDING", Message: lock})
	patch(store.RunStatusUpdate{Phase: "RUNNING", StartedAt: &startedAt})

	// Argo says the workflow failed and gives no reason.
	run := patch(store.RunStatusUpdate{Phase: "FAILED"})
	if !run.JustFailed {
		t.Fatal("the run did not read as a first failure, so nothing would have alerted and this test proves nothing")
	}

	if got := failureDetail(run); got != "" {
		t.Errorf("failureDetail = %q; the run failed for a reason nobody recorded, and a lock it stopped waiting for is not that reason", got)
	}
	email := runFailedEmailBody("nightly build", run, "https://dagweave.test/runs/1")
	slack := runFailedSlackText("nightly build", run, "https://dagweave.test/runs/1")
	for name, body := range map[string]string{"email": email, "slack": slack} {
		if strings.Contains(body, "Mutex") || strings.Contains(body, "Waiting for") {
			t.Errorf("the %s alert names the lock the run queued on:\n%s", name, body)
		}
	}
}
