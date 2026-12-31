package api

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// recordingNotifier records NotifyRunFailed calls so a test can assert the
// stuck-run timeout fires the existing failure-notification path exactly once.
// Corrections are recorded apart from failures: the reaper never sends one, and a
// test that counted both together could not say so.
type recordingNotifier struct {
	mu        sync.Mutex
	runs      []store.Run
	corrected []store.Run
	awaiting  []store.Run
}

func (n *recordingNotifier) NotifyRunFailed(_ context.Context, run store.Run) {
	n.mu.Lock()
	n.runs = append(n.runs, run)
	n.mu.Unlock()
}

func (n *recordingNotifier) NotifyRunCorrected(_ context.Context, run store.Run) {
	n.mu.Lock()
	n.corrected = append(n.corrected, run)
	n.mu.Unlock()
}

func (n *recordingNotifier) NotifyRunAwaiting(_ context.Context, run store.Run) {
	n.mu.Lock()
	n.awaiting = append(n.awaiting, run)
	n.mu.Unlock()
}

func (n *recordingNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.runs)
}

func (n *recordingNotifier) corrections() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.corrected)
}

// TestRunReaperFailsStuckPendingRun proves the reaper transitions a run stuck at
// PENDING past the timeout to FAILED with the clear message and fires the failure
// notifier, while leaving a fresh PENDING run alone and never re-firing.
func TestRunReaperFailsStuckPendingRun(t *testing.T) {
	st := store.NewMemory()
	now := time.Now()

	// A run dispatched 30m ago that the connector never acked (still PENDING).
	stuckID, _ := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-stuck", Phase: "PENDING", CreatedAt: now.Add(-30 * time.Minute),
	})
	// A run dispatched moments ago: still legitimately PENDING, must be untouched.
	freshID, _ := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-fresh", Phase: "PENDING", CreatedAt: now,
	})

	notifier := &recordingNotifier{}
	r := &RunReaper{Runs: st, Notifier: notifier, Now: time.Now, Timeout: 15 * time.Minute}

	r.tick(context.Background())

	got, _ := st.GetRun(stuckID, store.GlobalOwner)
	if got.Phase != "FAILED" {
		t.Fatalf("stuck run phase = %q, want FAILED", got.Phase)
	}
	if got.Message != stuckRunMessage {
		t.Fatalf("stuck run message = %q, want %q", got.Message, stuckRunMessage)
	}
	if got.FinishedAt == nil {
		t.Fatal("stuck run FinishedAt not set")
	}
	if notifier.count() != 1 {
		t.Fatalf("notifier fired %d times, want exactly 1", notifier.count())
	}

	fresh, _ := st.GetRun(freshID, store.GlobalOwner)
	if fresh.Phase != "PENDING" {
		t.Fatalf("fresh run phase = %q, want PENDING (untouched)", fresh.Phase)
	}

	// Idempotent: a second sweep finds nothing still PENDING+old, so it never
	// re-fails or re-notifies the already-failed run.
	r.tick(context.Background())
	if notifier.count() != 1 {
		t.Fatalf("notifier re-fired: count = %d, want 1", notifier.count())
	}
}

// recordingChecks records ReportRunCheck calls. The reaper posts a check run as
// well as a notification, so a wrong verdict reaches the commit too.
type recordingChecks struct {
	mu   sync.Mutex
	runs []store.Run
}

func (c *recordingChecks) ReportRunStarted(context.Context, store.Run) {}

func (c *recordingChecks) ReportRunCheck(_ context.Context, run store.Run) {
	c.mu.Lock()
	c.runs = append(c.runs, run)
	c.mu.Unlock()
}

func (c *recordingChecks) ids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.runs))
	for _, r := range c.runs {
		out = append(out, r.ID)
	}
	return out
}

// ackPending feeds one connector status report for a Workflow that exists and is
// sitting Pending, through the same wire-to-patch mapping ReportStatus uses, so the
// row under test is one the production path wrote rather than one a test invented.
func ackPending(t *testing.T, st *store.Memory, connID, commandID, name, message string) {
	t.Helper()
	u := statusUpdateToPatch(&connectorv1.StatusUpdate{
		CommandId: commandID,
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_PENDING,
		Message:   message,
		WorkflowRef: &connectorv1.WorkflowRef{
			Namespace:      "argo",
			Name:           name,
			Uid:            "uid-" + commandID,
			ArgoInstanceId: "inst-1",
		},
	})
	u.OwnerID, u.ConnectorID = store.GlobalOwner, connID
	if _, err := st.UpdateRunStatus(u); err != nil {
		t.Fatalf("ack %s: %v", commandID, err)
	}
}

// TestRunReaperSparesAQueuedRunAndFailsAStrandedOne is both directions of a
// distinction the timeout alone cannot draw. Two rows, same age, both well past
// fifteen minutes at PENDING, and only one of them means what stuckRunMessage says.
//
// The queued one is a run waiting on a workflow-scope mutex, so it waits out the
// holder's entire run, about twenty minutes. Its connector answered: the Workflow
// exists, is named, and says why it is waiting. The stranded one is the row left
// behind when the status stream was refused at open and every report was thrown
// away, so nothing ever named a Workflow for it.
func TestRunReaperSparesAQueuedRunAndFailsAStrandedOne(t *testing.T) {
	st := store.NewMemory()
	now := time.Now()

	const lockMessage = "Waiting for argo/Mutex/dagweave-image-build lock. Lock status: 0/1"
	queuedID, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-queued", Phase: "PENDING", CreatedAt: now.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateRun queued: %v", err)
	}
	ackPending(t, st, "conn-1", "cmd-queued", "dagweave-ci-check-e2e-and-inte-cb26dd2f", lockMessage)

	strandedID, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-stranded", Phase: "PENDING", CreatedAt: now.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateRun stranded: %v", err)
	}

	notifier, checks := &recordingNotifier{}, &recordingChecks{}
	r := &RunReaper{Runs: st, Notifier: notifier, Checks: checks, Now: time.Now, Timeout: 15 * time.Minute}
	r.tick(context.Background())

	queued, err := st.GetRun(queuedID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun queued: %v", err)
	}
	if queued.ArgoUID == "" {
		t.Fatal("the ack left no uid on the row, so this test is not testing what it says it is")
	}
	if queued.Phase != "PENDING" {
		t.Fatalf("a run queued on %s was moved to %q; the connector answered for it and reported the workflow %s at uid %s, so the wait is the lock and not silence",
			"argo/Mutex/dagweave-image-build", queued.Phase, queued.ArgoName, queued.ArgoUID)
	}
	if queued.Message != lockMessage {
		t.Fatalf("queued run message = %q, want the lock message it arrived with", queued.Message)
	}
	if queued.FinishedAt != nil {
		t.Error("queued run was given a finish time by a sweep that should not have touched it")
	}

	stranded, err := st.GetRun(strandedID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun stranded: %v", err)
	}
	if stranded.Phase != "FAILED" {
		t.Fatalf("stranded run phase = %q, want FAILED: nothing ever acked it, which is the case the reaper exists for", stranded.Phase)
	}
	if stranded.Message != stuckRunMessage {
		t.Fatalf("stranded run message = %q, want %q unchanged", stranded.Message, stuckRunMessage)
	}
	if stranded.FinishedAt == nil {
		t.Error("stranded run FinishedAt not set")
	}

	if got := notifier.count(); got != 1 {
		t.Fatalf("notifier fired %d times, want exactly 1 (the stranded run only)", got)
	}
	if notifier.runs[0].ID != strandedID {
		t.Errorf("notified about run %s, want the stranded %s", notifier.runs[0].ID, strandedID)
	}
	if ids := checks.ids(); len(ids) != 1 || ids[0] != strandedID {
		t.Errorf("check runs posted for %v, want only the stranded %s", ids, strandedID)
	}
}

// TestDispatchIdentifiesNoWorkflowSoAStrandedRunIsStillFailed is the other half of
// the test above: the exemption only works if the argo identity is written on
// acknowledgement and not optimistically at dispatch. Either column filled in on the
// way out would spare every run and retire the watchdog.
//
// Both are asserted, not just the uid the guard reads. dispatchRun already computes
// the Workflow's metadata.name from the run id (nameRunManifest), so the name could
// be denormalised onto the row at any point; the uid it cannot know at all. This
// pins both so the guard can use either.
func TestDispatchIdentifiesNoWorkflowSoAStrandedRunIsStillFailed(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "wf", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	runID, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil)
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}

	dispatched, err := st.GetRun(runID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if dispatched.ArgoUID != "" || dispatched.ArgoName != "" {
		t.Fatalf("dispatch wrote argo identity uid=%q name=%q. Nothing has acknowledged this run, so an identity here makes every stranded run look queued and the reaper stops catching any of them",
			dispatched.ArgoUID, dispatched.ArgoName)
	}
	if dispatched.Phase != "PENDING" {
		t.Fatalf("dispatched run phase = %q, want PENDING", dispatched.Phase)
	}

	notifier := &recordingNotifier{}
	r := &RunReaper{Runs: st, Notifier: notifier, Timeout: 15 * time.Minute,
		Now: func() time.Time { return time.Now().Add(20 * time.Minute) }}
	r.tick(context.Background())

	got, err := st.GetRun(runID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun after sweep: %v", err)
	}
	if got.Phase != "FAILED" || got.Message != stuckRunMessage {
		t.Fatalf("run dispatched and never acked = %q/%q, want FAILED/%q", got.Phase, got.Message, stuckRunMessage)
	}
	if notifier.count() != 1 {
		t.Fatalf("notifier fired %d times, want exactly 1", notifier.count())
	}
}

// recordingConnectorNotifier records NotifyConnectorOffline calls so a test can
// assert the connector reaper alerts exactly once per online->offline transition.
type recordingConnectorNotifier struct {
	mu    sync.Mutex
	names []string
}

func (n *recordingConnectorNotifier) NotifyConnectorOffline(_ context.Context, c store.Connector, _ time.Time) {
	n.mu.Lock()
	n.names = append(n.names, c.Name)
	n.mu.Unlock()
}

func (n *recordingConnectorNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.names)
}

// TestConnectorReaperEdgeTriggersOfflineAlertOnce proves the edge logic: a healthy
// connector is not alerted; once its heartbeat goes stale past the threshold it is
// flipped offline and its owner alerted exactly once; a later sweep while it stays
// offline does not re-alert; and a never-enrolled (pending) connector is never
// alerted.
func TestConnectorReaperEdgeTriggersOfflineAlertOnce(t *testing.T) {
	st := store.NewMemory()
	base := time.Now()

	// An enrolled connector (online, last seen ~base).
	onlineID, _, err := st.CreateConnector("owner-1", "prod-cluster")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(onlineID, []byte("pk"), "cluster", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	// A connector that never phoned home: pending, must never be alerted.
	pendingID, _, err := st.CreateConnector("owner-1", "staging")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}

	spy := &recordingConnectorNotifier{}

	// A sweep at ~base: the heartbeat is fresh, so nothing is offline yet.
	fresh := &ConnectorReaper{Connectors: st, Notifier: spy,
		Now: func() time.Time { return base }, Threshold: 90 * time.Second}
	fresh.tick(context.Background())
	if spy.count() != 0 {
		t.Fatalf("fresh online connector alerted %d times, want 0", spy.count())
	}

	// A sweep 10m later: the heartbeat is now stale past the threshold -> one alert.
	r := &ConnectorReaper{Connectors: st, Notifier: spy,
		Now: func() time.Time { return base.Add(10 * time.Minute) }, Threshold: 90 * time.Second}
	r.tick(context.Background())
	if spy.count() != 1 {
		t.Fatalf("offline transition alerted %d times, want exactly 1", spy.count())
	}
	if spy.names[0] != "prod-cluster" {
		t.Fatalf("alerted for %q, want prod-cluster", spy.names[0])
	}
	got, _ := st.GetConnector(onlineID, "owner-1")
	if got.Status != store.ConnectorStatusOffline {
		t.Fatalf("stored status = %q, want offline", got.Status)
	}

	// Idempotent edge: another sweep while it stays offline must NOT re-alert.
	r.tick(context.Background())
	if spy.count() != 1 {
		t.Fatalf("re-alerted while still offline: count = %d, want 1", spy.count())
	}

	// The never-enrolled connector was never alerted and stays pending.
	p, _ := st.GetConnector(pendingID, "owner-1")
	if p.Status != store.ConnectorStatusPending {
		t.Fatalf("pending connector status = %q, want pending", p.Status)
	}
}

// reportRunning feeds one connector status report for a Workflow that is up and
// running, through the same wire-to-patch mapping ReportStatus uses. It carries no
// finished_at, because a workflow that has not finished has none to send, so the
// reaper's stamp survives it.
func reportRunning(t *testing.T, st *store.Memory, connID, commandID, name string, startedAt time.Time) store.Run {
	t.Helper()
	u := statusUpdateToPatch(&connectorv1.StatusUpdate{
		CommandId: commandID,
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
		StartedAt: timestamppb.New(startedAt),
		WorkflowRef: &connectorv1.WorkflowRef{
			Namespace:      "argo",
			Name:           name,
			Uid:            "uid-" + commandID,
			ArgoInstanceId: "inst-1",
		},
	})
	u.OwnerID, u.ConnectorID = store.GlobalOwner, connID
	run, err := st.UpdateRunStatus(u)
	if err != nil {
		t.Fatalf("report running %s: %v", commandID, err)
	}
	return run
}

// TestAReapedRunThatReportsAgainKeepsNoPartOfTheVerdict is both directions of the
// repair, on two rows the same sweep failed in the same tick.
//
// The reaper is right to stamp a finish: a run nothing will report again needs a
// terminal timestamp or it sits in the history forever. What it cannot do is take
// the stamp back, because by the time it is wrong the sweep is long over and the
// correction arrives on the connector's stream.
//
// The run that reports again: the connector's session drops status for a while, the
// same process resyncs later still carrying the command ids it was dispatched with,
// and the row is found by command_id. The one that never reports is every
// genuinely stranded run, and it has to keep the message, the phase and the finish
// exactly as the sweep left them.
func TestAReapedRunThatReportsAgainKeepsNoPartOfTheVerdict(t *testing.T) {
	st := store.NewMemory()
	now := time.Now()

	correctedID, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-corrected", Phase: "PENDING", CreatedAt: now.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateRun corrected: %v", err)
	}
	strandedID, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-stranded", Phase: "PENDING", CreatedAt: now.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateRun stranded: %v", err)
	}

	notifier, checks := &recordingNotifier{}, &recordingChecks{}
	r := &RunReaper{Runs: st, Notifier: notifier, Checks: checks, Now: time.Now, Timeout: 15 * time.Minute}
	r.tick(context.Background())

	reaped, err := st.GetRun(correctedID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun reaped: %v", err)
	}
	if reaped.Phase != "FAILED" || reaped.Message != stuckRunMessage || reaped.FinishedAt == nil {
		t.Fatalf("the sweep did not fail this run (%q/%q/finish=%v), so the repair below is not being tested",
			reaped.Phase, reaped.Message, reaped.FinishedAt)
	}
	reapedFinish := *reaped.FinishedAt

	// The connector comes back, and the workflow it names is running rather than lost.
	startedAt := reapedFinish.Add(2*time.Minute + 46*time.Second)
	run := reportRunning(t, st, "conn-1", "cmd-corrected", "dagweave-ci-check-e2e-and-inte-4672cefc", startedAt)

	if run.Phase != "RUNNING" {
		t.Fatalf("corrected run phase = %q, want RUNNING", run.Phase)
	}
	if run.Message == stuckRunMessage {
		t.Fatalf("a run the connector is reporting on still says %q; the phase was corrected and the message was not, which is what put that sentence on two green runs", run.Message)
	}
	if run.Message == "" {
		t.Fatal("corrected run message is empty; the row is the only place dagweave records that this run was declared dead and then was not")
	}
	if run.FinishedAt != nil {
		t.Fatalf("corrected run FinishedAt = %v against StartedAt %v, a finish stamped %v before its own start",
			run.FinishedAt, startedAt, startedAt.Sub(*run.FinishedAt))
	}
	if run.StartedAt == nil || !run.StartedAt.Equal(startedAt) {
		t.Fatalf("corrected run StartedAt = %v, want %v", run.StartedAt, startedAt)
	}

	stranded, err := st.GetRun(strandedID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun stranded: %v", err)
	}
	if stranded.Phase != "FAILED" {
		t.Fatalf("stranded run phase = %q, want FAILED: nothing has reported for it", stranded.Phase)
	}
	if stranded.Message != stuckRunMessage {
		t.Fatalf("stranded run message = %q, want %q: no report has contradicted this one", stranded.Message, stuckRunMessage)
	}
	if stranded.FinishedAt == nil {
		t.Fatal("stranded run lost its finish time; without one it sits in the history unfinished forever, which is what the sweep exists to prevent")
	}

	// A second sweep: the corrected run is no longer PENDING and the stranded one is
	// already failed, so neither is failed or notified a second time.
	r.tick(context.Background())
	if got := notifier.count(); got != 2 {
		t.Fatalf("notifier fired %d times, want 2 (one per run, on the sweep that failed them)", got)
	}
	if ids := checks.ids(); len(ids) != 2 {
		t.Fatalf("check runs posted for %v, want one per run", ids)
	}
}

// TestRunReaperEndsAnAbandonedRunAndSparesOneQueuedOnAMutex is both directions of
// the hole the unacked guard leaves open, in one sweep, over three rows.
//
// The ghost was dispatched, acked by a connector that named a real Workflow, and is
// still PENDING three days later because the object its uid names was taken by
// Argo's retentionPolicy and nothing reports on a deleted object. It would hold a
// concurrent-run slot forever.
//
// The queued one is the run the guard protects: acked, PENDING, twenty minutes old,
// waiting out the whole of another run behind a workflow-scope mutex. It is well
// past the fifteen minute bound and must still be untouched.
//
// The stranded one is neither, and it is here to pin the messages apart. It is
// older than the abandoned bound as well as the stuck one, so a sweep that read
// the two populations off the age instead of off the uid would relabel it.
func TestRunReaperEndsAnAbandonedRunAndSparesOneQueuedOnAMutex(t *testing.T) {
	st := store.NewMemory()
	now := time.Now()

	const lockMessage = "Waiting for argo/Mutex/dagweave-image-build lock. Lock status: 0/1"

	ghostID, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-ghost", Phase: "PENDING", CreatedAt: now.Add(-72 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateRun ghost: %v", err)
	}
	ackPending(t, st, "conn-1", "cmd-ghost", "dagweave-ci-check-e2e-and-inte-4672cefc", "")

	queuedID, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-queued", Phase: "PENDING", CreatedAt: now.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateRun queued: %v", err)
	}
	ackPending(t, st, "conn-1", "cmd-queued", "dagweave-ci-check-e2e-and-inte-cb26dd2f", lockMessage)

	strandedID, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf",
		CommandID: "cmd-stranded", Phase: "PENDING", CreatedAt: now.Add(-72 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateRun stranded: %v", err)
	}

	notifier, checks := &recordingNotifier{}, &recordingChecks{}
	r := &RunReaper{Runs: st, Notifier: notifier, Checks: checks, Now: time.Now,
		Timeout: 15 * time.Minute, AbandonedTimeout: 24 * time.Hour}
	r.tick(context.Background())

	ghost, err := st.GetRun(ghostID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun ghost: %v", err)
	}
	if ghost.ArgoUID == "" {
		t.Fatal("the ack left no uid on the ghost, so this test is not testing what it says it is")
	}
	if ghost.Phase != "FAILED" {
		t.Fatalf("a run acked three days ago and PENDING ever since is %q; the Workflow at uid %s was collected days ago and nothing will report on it again, so the slot never comes back", ghost.Phase, ghost.ArgoUID)
	}
	if ghost.Message != abandonedRunMessage {
		t.Fatalf("ghost message = %q, want %q", ghost.Message, abandonedRunMessage)
	}
	if ghost.FinishedAt == nil {
		t.Error("ghost run FinishedAt not set; without one it sits in the history unfinished forever")
	}

	queued, err := st.GetRun(queuedID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun queued: %v", err)
	}
	if queued.Phase != "PENDING" {
		t.Fatalf("a run queued on %s was moved to %q; its connector answered for it twenty minutes ago and the Workflow %s says why it is waiting, so the wait is the lock and not silence",
			"argo/Mutex/dagweave-image-build", queued.Phase, queued.ArgoName)
	}
	if queued.Message != lockMessage {
		t.Fatalf("queued run message = %q, want the lock message it arrived with", queued.Message)
	}
	if queued.FinishedAt != nil {
		t.Error("queued run was given a finish time by a sweep that should not have touched it")
	}

	stranded, err := st.GetRun(strandedID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun stranded: %v", err)
	}
	if stranded.Message != stuckRunMessage {
		t.Fatalf("stranded run message = %q, want %q: nothing ever acked it, so the connector is exactly what there is to say about it", stranded.Message, stuckRunMessage)
	}

	if got := notifier.count(); got != 2 {
		t.Fatalf("notifier fired %d times, want 2: the ghost and the stranded run, never the one on the lock", got)
	}
	if ids := checks.ids(); len(ids) != 2 {
		t.Fatalf("check runs posted for %v, want one each for the ghost and the stranded run", ids)
	}

	// A second sweep finds neither still PENDING, so nothing is failed or notified twice.
	r.tick(context.Background())
	if got := notifier.count(); got != 2 {
		t.Fatalf("notifier re-fired: count = %d, want 2", got)
	}
}
