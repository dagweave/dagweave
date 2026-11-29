package api

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// recordingScheduler wires a Scheduler over a memory store with an enrolled
// connector and a dispatch func that records each fired trigger id under a fixed
// clock. It returns the scheduler and a func returning the recorded fires.
func recordingScheduler(t *testing.T, now time.Time) (*Scheduler, *store.Memory, func() []string) {
	t.Helper()
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	var mu sync.Mutex
	var fired []string
	sc := &Scheduler{
		Triggers:   st,
		Connectors: st,
		Now:        func() time.Time { return now },
		Dispatch: func(owner, workflowID, connectorID, namespace, argoInstanceID, triggerID, source, actorID string, teamIDs []string, params map[string]string, inputArtifacts map[string]runFile, test bool, ranked []store.RunTarget) (string, error) {
			// Cron dispatch records source "cron", no actor, nil team ids and nil params: there is no caller
			// session, so deploy-time WFT resolution stays owner-exact, and no runtime params on the system path.
			if source != "cron" || actorID != "" || teamIDs != nil || params != nil {
				t.Errorf("cron dispatch: source=%q actorID=%q teamIDs=%v params=%v, want cron / empty / nil / nil", source, actorID, teamIDs, params)
			}
			mu.Lock()
			defer mu.Unlock()
			fired = append(fired, triggerID)
			return "run-" + triggerID, nil
		},
	}
	// Expose connID to callers via the returned store; keep it referenced.
	_ = connID
	return sc, st, func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := make([]string, len(fired))
		copy(out, fired)
		return out
	}
}

func enrolledConnID(t *testing.T, st *store.Memory) string {
	t.Helper()
	id, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	return id
}

func TestSchedulerFiresDueCronOnceAcrossTicks(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	sc, st, fires := recordingScheduler(t, now)
	connID := enrolledConnID(t, st)

	past := now.Add(-time.Minute)
	tid, _ := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: "wf", ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeCron, Enabled: true,
		CronSpec: "* * * * *", NextFireAt: &past,
	})

	// Two overlapping ticks at the same instant: the ClaimCronFire CAS guarantees
	// the trigger fires exactly once (the first tick advances NextFireAt into the
	// future, so the second sees nothing due).
	sc.tick()
	sc.tick()

	got := fires()
	if len(got) != 1 || got[0] != tid {
		t.Fatalf("want the cron to fire exactly once, got %v", got)
	}
	// NextFireAt was advanced past now.
	tr, _ := st.GetTrigger(tid, store.GlobalOwner)
	if tr.NextFireAt == nil || !tr.NextFireAt.After(now) {
		t.Fatalf("NextFireAt not advanced into the future: %+v", tr.NextFireAt)
	}
	if tr.LastFiredAt == nil {
		t.Fatal("LastFiredAt not recorded")
	}
}

func TestSchedulerNeverFiresDisabledTrigger(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	sc, st, fires := recordingScheduler(t, now)
	connID := enrolledConnID(t, st)

	past := now.Add(-time.Minute)
	st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: "wf", ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeCron, Enabled: false,
		CronSpec: "* * * * *", NextFireAt: &past,
	})

	sc.tick()
	if got := fires(); len(got) != 0 {
		t.Fatalf("disabled cron must never fire, got %v", got)
	}
}

func TestSchedulerSkipsUnenrolledConnector(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	sc, st, fires := recordingScheduler(t, now)

	// A pending (never enrolled) connector: the window is claimed but no dispatch.
	connID, _, _ := st.CreateConnector(store.GlobalOwner, "pending")
	past := now.Add(-time.Minute)
	st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: "wf", ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeCron, Enabled: true,
		CronSpec: "* * * * *", NextFireAt: &past,
	})

	sc.tick()
	if got := fires(); len(got) != 0 {
		t.Fatalf("unenrolled connector must not dispatch, got %v", got)
	}
}

// TestSchedulerRecordsFireError proves a cron fire whose dispatch fails records
// the error on the trigger (last_error + last_fired_at), so a scheduled workflow
// pointed at a dead connector shows a user-visible reason instead of silently
// stopping.
func TestSchedulerRecordsFireError(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	st := store.NewMemory()
	connID := enrolledConnID(t, st)

	sc := &Scheduler{
		Triggers:   st,
		Connectors: st,
		Now:        func() time.Time { return now },
		Dispatch: func(_, _, _, _, _, _, _, _ string, _ []string, _ map[string]string, _ map[string]runFile, _ bool, _ []store.RunTarget) (string, error) {
			return "", errors.New("The cluster is offline. Check that its connector is running.")
		},
	}

	past := now.Add(-time.Minute)
	tid, _ := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: "wf", ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeCron, Enabled: true,
		CronSpec: "* * * * *", NextFireAt: &past,
	})

	sc.tick()

	tr, _ := st.GetTrigger(tid, store.GlobalOwner)
	if tr.LastFiredAt == nil {
		t.Fatal("LastFiredAt not recorded on a failed fire")
	}
	if tr.LastError == "" {
		t.Fatal("LastError not recorded on a failed fire")
	}
}

// TestSchedulerCleanFireClearsError proves a subsequent successful fire clears a
// prior last_error (recorded via the recordingScheduler's succeeding dispatch).
func TestSchedulerCleanFireClearsError(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	sc, st, _ := recordingScheduler(t, now)
	connID := enrolledConnID(t, st)

	past := now.Add(-time.Minute)
	tid, _ := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: "wf", ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeCron, Enabled: true,
		CronSpec: "* * * * *", NextFireAt: &past,
	})
	// Seed a prior error, as a previous failed fire would have.
	if err := st.RecordTriggerFire(tid, past, "boom"); err != nil {
		t.Fatalf("seed RecordTriggerFire: %v", err)
	}

	sc.tick()

	tr, _ := st.GetTrigger(tid, store.GlobalOwner)
	if tr.LastError != "" {
		t.Fatalf("LastError = %q, want cleared after a clean fire", tr.LastError)
	}
	if tr.LastFiredAt == nil {
		t.Fatal("LastFiredAt not recorded on a clean fire")
	}
}
