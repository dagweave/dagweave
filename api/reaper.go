package api

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/dagweave/dagweave/store"
)

// stuckRunMessage is the failure message stamped on a run the reaper times out.
// It is written to the run's message (and so flows into the failure email/Slack
// via failureDetail) and is written to be user-legible for a semi-technical owner.
const stuckRunMessage = "no response from the connector. Is it online?"

// abandonedRunMessage is stamped on an acked run that never left PENDING and has
// gone past AbandonedTimeout. It claims nothing about the connector, because
// nothing here knows whether one is listening; it reports what dagweave did.
const abandonedRunMessage = "this run never started on the cluster and nothing has reported on it since, so dagweave gave its slot back"

// RunReaper is the stuck-run watchdog. A run dispatched to an offline or absent
// connector sits at PENDING forever: nothing ever acks it, the only failure
// alert fires on a real terminal FAILED, and the in-memory command buffer is
// dropped on restart, so a stranded run alerts nobody. The reaper is a periodic
// background sweep (mirroring the cron Scheduler) that transitions any run stuck
// at PENDING past Timeout to FAILED with stuckRunMessage, routed through the same
// store.UpdateRunStatus path a connector report uses. That makes the transition
// fire JustFailed exactly once, so the existing run-failure notifier runs and the
// SSE fan-out updates any live viewer without needing a viewer to trigger it.
//
// PENDING past Timeout is not on its own evidence of silence, which is what
// stuckRunMessage claims. An acknowledged run stays PENDING for as long as its
// Workflow sits Pending on the cluster, and a workflow-scope mutex holds one there
// for the length of another whole run. So the sweep skips any run carrying an
// ArgoUID and fails only the ones nothing ever acked. The uid is the one identity
// dispatch cannot know: Kubernetes mints it when the object is created, so a run
// holding one was seen on a cluster and reported back.
// That guard assumes a Workflow that still exists. Once the object is deleted
// nothing reports on it again and the row is non-terminal forever, holding a
// concurrency slot, so AbandonedTimeout is a second and far longer bound over exactly the rows
// the first one spares.
//
// The verdict is bookkeeping and not control. Failing a run cancels no Workflow and
// frees no mutex, so a run this sweep gives up on can still be running on the cluster
// and still holding a lock. Losing sight of a run is no reason to destroy work a
// cluster is doing correctly, and after the guard above there is nothing to cancel
// anyway, because every run this sweep still fails is one no connector ever named a
// Workflow for.
//
// The verdict is also not final. A connector that comes back reports the same run, and the
// store then drops the message and the finish stamped here instead of leaving a green
// run claiming its connector never answered.
// Now is injected so the loop is unit-testable with a controlled clock; it
// defaults to time.Now.
type RunReaper struct {
	Runs     store.RunStore
	Events   *RunEvents
	Notifier RunFailureNotifier
	// Checks tells GitHub about a run it started that nothing ever answered for.
	Checks   RunCheckReporter
	Now      func() time.Time
	Interval time.Duration
	Timeout  time.Duration
	// AbandonedTimeout is the second and far longer bound, over exactly the runs
	// Timeout spares: acked, still PENDING, and named on a Workflow the cluster has
	// since deleted. Nothing reports on a deleted object, so the row is non-terminal
	// forever, and with a concurrency ceiling in place that is a slot gone for
	// good. Zero disables it.
	//
	// There are two bounds because they answer different questions
	// and owe different messages. Timeout bounds how long a run may go unacked, which
	// fifteen minutes can be right about. This bounds how long
	// dagweave holds capacity for a run acked once and never mentioned again.
	//
	// The default is a day because a short bound would fail runs that are only
	// waiting in a mutex queue, and nothing bounds that queue. A wrong verdict here
	// undoes itself: the column that qualifies a row is argo_uid, the key
	// UpdateRunStatus falls back to, so a Workflow that really was only waiting
	// reports again and the store takes the phase, the message and the finish stamp
	// back off the row.
	//
	// PENDING only. A run that has started nothing can be judged on its age; how long
	// a run may legitimately run is the user's business, and no timeout tells a
	// thirty-hour job from a row whose Workflow was collected. Ending one of those
	// takes the cluster's own answer or a person, which is endRunOverride.
	AbandonedTimeout time.Duration
	// Spent API write keys are pruned on this sweep; nil when the server mounts no writes.
	Idempotency store.IdempotencyStore
	// Spent signed-webhook nonces ride the same sweep; nil when the trigger store has no such record.
	Nonces store.WebhookNonceStore
	// Expired artifact capabilities too; nil when no artifact origin is configured.
	ArtifactTokens store.ArtifactTokenStore
}

// NewRunReaper wires a RunReaper from the server's run store + event hub. The
// caller sets Notifier (main wires it after the notifier is built) before Run.
func (s *Server) NewRunReaper(interval, timeout, abandoned time.Duration) *RunReaper {
	r := &RunReaper{
		Runs:             s.Runs,
		Events:           s.Events,
		Now:              time.Now,
		Interval:         interval,
		Timeout:          timeout,
		AbandonedTimeout: abandoned,
		Idempotency:      s.Idempotency,

		ArtifactTokens: s.ArtifactTokens,
	}
	if n, ok := s.Triggers.(store.WebhookNonceStore); ok {
		r.Nonces = n
	}
	return r
}

// Run drives the reaper until ctx is cancelled.
func (r *RunReaper) Run(ctx context.Context) {
	iv := r.Interval
	if iv <= 0 {
		iv = time.Minute
	}
	ticker := time.NewTicker(iv)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.tick(ctx)
		}
	}
}

// tick fails every unacknowledged run still PENDING past Timeout, then every acked
// one still PENDING past AbandonedTimeout. The two populations are disjoint by
// construction: one guard reads ArgoUID empty and the other reads it filled, so a
// row is failed under one message or the other and never both.
func (r *RunReaper) tick(ctx context.Context) {
	// Spent write keys ride along here, the way spent assertion jtis ride the connector sweep.
	if r.Idempotency != nil {
		if err := r.Idempotency.PruneIdempotentWrites(); err != nil {
			log.Printf("run reaper: prune idempotent writes: %v", err)
		}
	}
	// Spent webhook nonces too: nothing else runs often enough to keep the table to one window's traffic.
	if r.Nonces != nil {
		if err := r.Nonces.PruneWebhookNonces(); err != nil {
			log.Printf("run reaper: prune webhook nonces: %v", err)
		}
	}
	// An artifact capability is spent by being read, never by being used up, so only its expiry takes it off the table.
	if r.ArtifactTokens != nil {
		if err := r.ArtifactTokens.PruneArtifactTokens(r.now()); err != nil {
			log.Printf("run reaper: prune artifact tokens: %v", err)
		}
	}
	stuck, err := r.Runs.StuckPendingRuns(r.now().Add(-r.Timeout))
	if err != nil {
		log.Printf("run reaper: list stuck runs: %v", err)
		return
	}
	// Both lists are read before anything is written, so the uid decides which sweep owns a row, not which loop ran first.
	abandoned := r.abandonedRuns()
	for _, run := range stuck {
		// A uid only exists because a connector saw the object, so the wait after it is the cluster's queue.
		if run.ArgoUID != "" {
			continue
		}
		r.fail(ctx, run, stuckRunMessage)
	}
	for _, run := range abandoned {
		// An unacked row belongs to the sweep above however old it is, and that message is the true one for it.
		if run.ArgoUID == "" {
			continue
		}
		r.fail(ctx, run, abandonedRunMessage)
	}
}

// abandonedRuns runs the same query at the second, far longer cutoff. Both bounds
// age a run from one clock, dispatch falling back to creation, and only the cutoff
// differs. Empty when the bound is off or the read fails.
func (r *RunReaper) abandonedRuns() []store.Run {
	if r.AbandonedTimeout <= 0 {
		return nil
	}
	runs, err := r.Runs.StuckPendingRuns(r.now().Add(-r.AbandonedTimeout))
	if err != nil {
		log.Printf("run reaper: list abandoned runs: %v", err)
		return nil
	}
	return runs
}

// fail moves one run to FAILED with message and fans the result out. The patch
// goes through UpdateRunStatus keyed on the run's own command/owner/connector, so
// it merges exactly like a connector report.
func (r *RunReaper) fail(ctx context.Context, run store.Run, message string) {
	now := r.now()
	updated, err := r.Runs.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID:     run.OwnerID,
		ConnectorID: run.ConnectorID,
		CommandID:   run.CommandID,
		Phase:       "FAILED",
		Message:     message,
		FinishedAt:  &now,
	})
	if err != nil {
		// A run that was concurrently acked (no longer matches by command id, or
		// moved off PENDING between the list and the patch) is not an error worth
		// logging; it is not stuck anymore.
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("run reaper: fail stuck run %s: %v", run.ID, err)
		}
		return
	}
	if r.Events != nil {
		r.Events.PublishRun(r.Runs, updated)
	}
	if updated.JustFailed && r.Notifier != nil {
		r.Notifier.NotifyRunFailed(ctx, updated)
	}
	if updated.JustTerminal && r.Checks != nil {
		r.Checks.ReportRunCheck(ctx, updated)
	}
}

func (r *RunReaper) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// ConnectorReaper is the connector-liveness watchdog. A connector's "offline"
// status is derived at read time from a stale heartbeat (see connectorStatus), so
// nothing pushes an alert when one goes dark. This periodic sweep
// (mirroring RunReaper) flips every enrolled connector whose
// heartbeat has gone stale past Threshold from the stored "online" to "offline"
// (via MarkOfflineConnectors, atomic and exactly-once) and fires the offline notifier
// on each online-to-offline edge. The stored "offline" is the idempotency marker, so
// a connector that stays offline is not returned again: the owner is alerted once
// per outage, not every tick, and a reconnect (TouchHeartbeat re-arms "online")
// makes the next outage alert again. The marker is persisted, so a restart mid-
// outage does not re-alert.
//
// Now is injected so the loop is unit-testable with a controlled clock; it defaults
// to time.Now.
type ConnectorReaper struct {
	Connectors store.ConnectorStore
	Notifier   ConnectorOfflineNotifier
	Now        func() time.Time
	Interval   time.Duration
	Threshold  time.Duration
}

// NewConnectorReaper wires a ConnectorReaper from the server's connector store. The
// staleness Threshold is locked to connectorOfflineThreshold, the same cutoff the
// read-time status derivation uses, so the pushed alert and the UI badge can never
// disagree about when a connector is offline. The caller sets Notifier before Run.
func (s *Server) NewConnectorReaper(interval time.Duration) *ConnectorReaper {
	return &ConnectorReaper{
		Connectors: s.Connectors,
		Now:        time.Now,
		Interval:   interval,
		Threshold:  connectorOfflineThreshold,
	}
}

// Run drives the reaper until ctx is cancelled.
func (r *ConnectorReaper) Run(ctx context.Context) {
	iv := r.Interval
	if iv <= 0 {
		iv = time.Minute
	}
	ticker := time.NewTicker(iv)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.tick(ctx)
		}
	}
}

// tick claims the online-to-offline transitions this sweep and alerts each owner
// once. MarkOfflineConnectors returns only connectors that transitioned on this
// call (already-offline ones are excluded by the stored marker), so the notifier
// fires exactly once per outage.
func (r *ConnectorReaper) tick(ctx context.Context) {
	now := r.now()
	// Spent jtis ride along on this sweep; nothing else runs often enough to keep the replay record from growing.
	if err := r.Connectors.PruneAssertionJTIs(); err != nil {
		log.Printf("connector reaper: prune assertion jtis: %v", err)
	}
	offline, err := r.Connectors.MarkOfflineConnectors(now.Add(-r.Threshold))
	if err != nil {
		log.Printf("connector reaper: mark offline: %v", err)
		return
	}
	for _, c := range offline {
		if r.Notifier != nil {
			r.Notifier.NotifyConnectorOffline(ctx, c, now)
		}
	}
}

func (r *ConnectorReaper) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}
