package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/dagweave/dagweave/store"
)

// Scheduler fires enabled cron triggers whose persisted NextFireAt has come due.
// Firing is driven by dagweave (not a cron library timer) so it is restart-safe:
// NextFireAt lives in the store, and a ClaimCronFire compare-and-swap advances it
// exactly once per window even across overlapping ticks or multiple instances.
// There is no missed-window backfill: a trigger that was due while the process
// was down fires once, then resumes on its schedule from now.
//
// Now is injected so the loop is unit-testable with a controlled clock; it
// defaults to time.Now. Dispatch is the shared run-dispatch core (Server.dispatchRun).
type Scheduler struct {
	Triggers   store.TriggerStore
	Connectors store.ConnectorStore
	Dispatch   func(owner, workflowID, connectorID, namespace, argoInstanceID, triggerID, source, actorID string, teamIDs []string, params map[string]string, inputArtifacts map[string]runFile, test bool, ranked []store.RunTarget) (string, error)
	// Audit records the fire in the owning team's trail; nil in tests that only drive the schedule.
	Audit func(t store.Trigger, runID string, dispatchErr error)
	// Runs and Stop back the Forbid and Replace policies; nil Runs treats every trigger as Allow.
	Runs     store.RunStore
	Stop     func(t store.Trigger, run store.Run) error
	Now      func() time.Time
	Interval time.Duration
}

// fireLease bounds a fire that died holding its trigger's lease: a Replace stop can wait applyAckTimeout per run.
const fireLease = 5 * time.Minute

// NewScheduler wires a Scheduler from the server's stores and dispatch core.
func (s *Server) NewScheduler(interval time.Duration) *Scheduler {
	return &Scheduler{
		Triggers:   s.Triggers,
		Connectors: s.Connectors,
		Dispatch:   s.dispatchRun,
		Audit:      s.auditCronFire,
		Runs:       s.Runs,
		Stop:       s.stopForReplace,
		Now:        time.Now,
		Interval:   interval,
	}
}

// Run drives the scheduler until ctx is cancelled. The 30s default poll is well
// under cron's 1-minute granularity, so no window is missed.
func (sc *Scheduler) Run(ctx context.Context) {
	iv := sc.Interval
	if iv <= 0 {
		iv = 30 * time.Second
	}
	ticker := time.NewTicker(iv)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sc.tick()
		}
	}
}

// tick fires every cron trigger that is due as of now. For each it computes the
// next fire time, claims the advance via CAS (skipping if another tick/instance
// already won the window), re-validates the connector is enrolled, and dispatches.
func (sc *Scheduler) tick() {
	now := sc.now()
	due, err := sc.Triggers.DueCronTriggers(now)
	if err != nil {
		log.Printf("scheduler: DueCronTriggers: %v", err)
		return
	}
	for _, t := range due {
		if t.NextFireAt == nil {
			continue
		}
		sched, err := cron.ParseStandard(t.CronSpec)
		if err != nil {
			log.Printf("scheduler: trigger %s has invalid cron spec %q: %v", t.ID, t.CronSpec, err)
			continue
		}
		newNext := sched.Next(now)
		// Defensive: an unsatisfiable spec returns the zero time, which never
		// advances past now and would hot-loop dispatches every tick. Creation
		// already rejects these (nextCronFire), so this only guards stale rows.
		if !newNext.After(now) {
			log.Printf("scheduler: trigger %s cron spec %q has no future fire time, skipping", t.ID, t.CronSpec)
			continue
		}
		alone := sc.Runs != nil && (t.ConcurrencyPolicy == store.ConcurrencyForbid || t.ConcurrencyPolicy == store.ConcurrencyReplace)
		var won bool
		if alone {
			won, err = sc.Triggers.ClaimCronFireAlone(t.ID, *t.NextFireAt, newNext, now, now.Add(fireLease))
		} else {
			won, err = sc.Triggers.ClaimCronFire(t.ID, *t.NextFireAt, newNext, now)
		}
		if err != nil {
			log.Printf("scheduler: ClaimCronFire %s: %v", t.ID, err)
			continue
		}
		if !won {
			continue // another tick or instance already fired this window, or holds the lease
		}
		c, err := sc.Connectors.GetConnector(t.ConnectorID, t.OwnerID)
		if err != nil || !c.Enrolled {
			log.Printf("scheduler: trigger %s connector %s not dispatchable, skipping", t.ID, t.ConnectorID)
			// Record the skip as the trigger's last error so a scheduled workflow whose
			// connector is gone shows a user-visible reason instead of silently stopping.
			sc.recordFire(t.ID, now, fmt.Errorf("The cluster for this trigger was removed or isn't connected (connector %s).", t.ConnectorID))
			continue
		}
		if alone {
			if err := sc.makeRoom(t); err != nil {
				sc.recordFire(t.ID, now, err)
				continue
			}
		}
		// Cron is an automated source: no actor, and no caller session, so nil team
		// ids keep deploy-time WFT resolution owner-exact, and
		// nil params keep the dispatch byte-identical.
		runID, derr := sc.Dispatch(t.OwnerID, t.WorkflowID, t.ConnectorID, t.Namespace, t.ArgoInstanceID, t.ID, "cron", "", nil, nil, nil, false, nil)
		if derr != nil {
			log.Printf("scheduler: dispatch trigger %s: %v", t.ID, derr)
		}
		if sc.Audit != nil {
			sc.Audit(t, runID, derr)
		}
		// Record the fire outcome (last_fired_at + last_error) so the triggers UI can
		// show "last fired … / last error: …". A nil derr clears any prior error.
		sc.recordFire(t.ID, now, derr)
	}
}

var errLastRunStillGoing = errors.New("Skipped this run because the last one from this trigger is still going.")

// makeRoom applies a Forbid or Replace policy, and a non-nil error means do not start the run.
func (sc *Scheduler) makeRoom(t store.Trigger) error {
	live, err := sc.Runs.LiveTriggerRuns(t.OwnerID, t.ID)
	if err != nil {
		return fmt.Errorf("Dagweave didn't start this run because it couldn't check whether the last one is still going. %w", err)
	}
	if len(live) == 0 {
		return nil
	}
	if t.ConcurrencyPolicy == store.ConcurrencyForbid {
		return errLastRunStillGoing
	}
	for _, run := range live {
		if err := sc.Stop(t, run); err != nil {
			return fmt.Errorf("Dagweave didn't start this run because the last one couldn't be stopped. %w", err)
		}
	}
	return nil
}

// recordFire persists the outcome of a fire attempt on a trigger (last_fired_at +
// last_error). Best-effort: a record failure is logged, never propagated, so it
// can never break scheduling.
func (sc *Scheduler) recordFire(id string, now time.Time, fireErr error) {
	msg := ""
	if fireErr != nil {
		msg = fireErr.Error()
	}
	if err := sc.Triggers.RecordTriggerFire(id, now, msg); err != nil {
		log.Printf("scheduler: record fire for trigger %s: %v", id, err)
	}
}

func (sc *Scheduler) now() time.Time {
	if sc.Now != nil {
		return sc.Now()
	}
	return time.Now()
}
