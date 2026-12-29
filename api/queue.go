package api

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/dagweave/dagweave/store"
)

// RunQueue holds runs at dagweave while none of the clusters they ranked can take
// them, and releases them as one comes free. A held run has no Workflow
// object anywhere: it is a row at store.PhaseQueued and nothing else, which is
// what keeps the choice of cluster open until the moment it actually goes out.
// Dispatching first and suspending on the cluster would settle that choice immediately.
//
// Nothing about the queue lives in this process. Every sweep re-reads the waiting
// runs and their order from the store, so a restart resumes the same queue, and
// two API instances cannot both release the same run:
// ClaimQueuedRun is a compare-and-swap on the phase.
//
// The order runs come back in is plain FIFO. Any fairness weighting has exactly one
// place to land: store.ListQueuedRuns.
//
// Now is injected so the sweep is unit-testable with a controlled clock; it
// defaults to time.Now.
type RunQueue struct {
	Runs store.RunStore
	// Release dispatches one waiting run, reporting whether the run left the
	// queue. False means it is still waiting (no cluster it ranked can take it
	// yet) and the slot it did not use is still free for the run behind it. It is
	// Server.releaseQueuedRun; the field lets the sweep be tested without
	// a compiler or a connector.
	Release  func(run store.Run) (bool, error)
	Now      func() time.Time
	Interval time.Duration
}

// NewRunQueue wires a RunQueue from the server's run store.
func (s *Server) NewRunQueue(interval time.Duration) *RunQueue {
	return &RunQueue{
		Runs:     s.Runs,
		Release:  s.releaseQueuedRun,
		Now:      time.Now,
		Interval: interval,
	}
}

// Run drives the release sweep until ctx is cancelled.
func (q *RunQueue) Run(ctx context.Context) {
	iv := q.Interval
	if iv <= 0 {
		iv = 5 * time.Second
	}
	ticker := time.NewTicker(iv)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			q.tick()
		}
	}
}

// park records the run as queued. The dispatch path uses it for a run whose every
// ranked cluster is unavailable: a run that goes somewhere nobody chose is worse
// than a run that is late.
func (q *RunQueue) park(run store.Run) error {
	run.Phase = store.PhaseQueued
	// No command exists yet, and the id it will go out under is minted at release.
	run.CommandID = ""
	if run.CreatedAt.IsZero() {
		run.CreatedAt = q.now()
	}
	_, err := q.Runs.CreateRun(run)
	return err
}

// tick offers every waiting run, oldest first across all teams, to Release.
func (q *RunQueue) tick() {
	waiting, err := q.Runs.ListQueuedRuns()
	if err != nil {
		log.Printf("run queue: list queued runs: %v", err)
		return
	}
	for _, run := range waiting {
		if _, err := q.Release(run); err != nil {
			log.Printf("run queue: release run %s: %v", run.ID, err)
		}
	}
}

func (q *RunQueue) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

// releaseQueuedRun dispatches one waiting run, reporting whether it left the
// queue. The cluster is chosen here and not at submit: a run held for an hour
// goes to whichever of its ranked choices can take it now, not whichever could
// when it was accepted. A run that ranked nothing goes where it always did.
//
// Placement comes before the claim so a run with nowhere to go is left untouched
// at QUEUED, still holding its place in the line. The claim is then what makes
// release exactly-once: it flips QUEUED to PENDING under the run's new command id
// and its chosen cluster, so a run another instance already took, or one
// cancelled since the sweep read it, returns ErrNotFound here and is not
// dispatched.
//
// Placement never waits for a cluster to answer. A run whose namespaces are still
// being read for a template stays queued, so a silent cluster holds up only the
// runs that ranked it.
//
// A run goes out only as the workflow was when it was queued: dispatchToCluster is
// handed the fingerprint taken then and refuses a run whose workflow has changed
// since, or that has none (queue_pin.go).
//
// A dispatch that fails after the claim is failed through the same status path a
// connector report takes, so it fires the failure notifier once and reaches any
// live viewer instead of sitting at PENDING until the stuck-run reaper notices.
func (s *Server) releaseQueuedRun(run store.Run) (bool, error) {
	target, placement, ok := s.placeRun(run)
	if !ok {
		return false, nil
	}
	// A fire deferred for an offline connector stays queued until it is back.
	if run.Source == runSourceGitHub && len(placement.Ranked) == 0 && s.connectorOffline(run.OwnerID, target.ConnectorID) {
		return false, nil
	}
	commandID, err := newCommandID()
	if err != nil {
		return false, err
	}
	claimed, err := s.Runs.ClaimQueuedRun(run.ID, run.OwnerID, commandID, time.Now(), store.RunDispatch{
		ConnectorID:    target.ConnectorID,
		ArgoInstanceID: target.ArgoInstanceID,
		Namespace:      target.Namespace,
		Placement:      encodePlacement(placement),
	})
	// Cancelled, or already taken by another instance: gone from the queue either way.
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}

	// A grant revoked while the run waited must not be honoured on the way out.
	if err := s.authorizeDispatch(claimed.OwnerID, claimed.ConnectorID, claimed.ArgoInstanceID, claimed.ArgoNamespace, claimed.ActorID, claimed.TriggerID); err != nil {
		s.failReleasedRun(claimed, err)
		return true, err
	}

	// All release has left to record is the namespace, which per-run ephemeral scopes settle on the way out.
	if err := s.dispatchToCluster(claimed, func(r store.Run) error {
		if r.ArgoNamespace == claimed.ArgoNamespace {
			return nil
		}
		_, err := s.Runs.UpdateRunStatus(store.RunStatusUpdate{
			OwnerID:          r.OwnerID,
			ConnectorID:      r.ConnectorID,
			CommandID:        r.CommandID,
			SetArgoNamespace: r.ArgoNamespace,
		})
		return err
	}, func(ir []byte) error {
		return s.checkStartFingerprint(claimed, ir)
	}); err != nil {
		s.failReleasedRun(claimed, err)
		return true, err
	}

	if s.Events != nil {
		s.Events.PublishRun(s.Runs, claimed)
	}
	return true, nil
}

// failReleasedRun marks a run that could not be dispatched after it was claimed.
func (s *Server) failReleasedRun(run store.Run, cause error) {
	now := time.Now()
	updated, err := s.Runs.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID:     run.OwnerID,
		ConnectorID: run.ConnectorID,
		CommandID:   run.CommandID,
		Phase:       "FAILED",
		Message:     cause.Error(),
		FinishedAt:  &now,
	})
	if err != nil {
		log.Printf("run queue: fail released run %s: %v", run.ID, err)
		return
	}
	if s.Events != nil {
		s.Events.PublishRun(s.Runs, updated)
	}
	if updated.JustFailed && s.RunFailures != nil {
		s.RunFailures.NotifyRunFailed(context.Background(), updated)
	}
	// Spelled as the connector path spells it, so "the commit is owed the answer" means one thing.
	if (updated.JustTerminal || updated.JustOverturned) && s.RunChecks != nil {
		s.RunChecks.ReportRunCheck(context.Background(), updated)
	}
}

// connectorOffline reports whether the connector is enrolled and gone quiet. A connector it cannot read is not offline: release goes on and fails as it always did.
func (s *Server) connectorOffline(ownerID, connectorID string) bool {
	c, err := s.Connectors.GetConnector(connectorID, ownerID)
	return err == nil && c.Enrolled && connectorStatus(c, time.Now()) == store.ConnectorStatusOffline
}
