package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// policyRig is the app boxes' shared world: one trigger store, one run store and a clock the test moves.
type policyRig struct {
	t        *testing.T
	triggers store.TriggerStore
	runs     store.RunStore
	conns    store.ConnectorStore

	mu         sync.Mutex
	now        time.Time
	dispatched []string
	stopped    []string
	stopErr    error
	// hold, when set, parks the first dispatch between the claim and the run row existing.
	hold    chan struct{}
	entered chan struct{}
}

func (rg *policyRig) setNow(t time.Time) {
	rg.mu.Lock()
	rg.now = t
	rg.mu.Unlock()
}

func (rg *policyRig) fires() ([]string, []string) {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return append([]string(nil), rg.dispatched...), append([]string(nil), rg.stopped...)
}

// scheduler is one app box's Scheduler over the shared stores.
func (rg *policyRig) scheduler() *Scheduler {
	return &Scheduler{
		Triggers:   rg.triggers,
		Connectors: rg.conns,
		Runs:       rg.runs,
		Now: func() time.Time {
			rg.mu.Lock()
			defer rg.mu.Unlock()
			return rg.now
		},
		Dispatch: func(owner, workflowID, connectorID, _, _, triggerID, source, _ string, _ []string, _ map[string]string, _ map[string]runFile, _ bool, _ []store.RunTarget) (string, error) {
			rg.mu.Lock()
			hold, entered := rg.hold, rg.entered
			rg.hold = nil
			n := len(rg.dispatched)
			rg.mu.Unlock()
			if hold != nil {
				entered <- struct{}{}
				<-hold
			}
			id, err := rg.runs.CreateRun(store.Run{
				OwnerID: owner, WorkflowID: workflowID, ConnectorID: connectorID, TriggerID: triggerID,
				CommandID: fmt.Sprintf("cmd-%s-%d", triggerID, n), Phase: "RUNNING", Source: source,
			})
			if err != nil {
				return "", err
			}
			rg.mu.Lock()
			rg.dispatched = append(rg.dispatched, id)
			rg.mu.Unlock()
			return id, nil
		},
		Stop: func(_ store.Trigger, run store.Run) error {
			rg.mu.Lock()
			err := rg.stopErr
			rg.mu.Unlock()
			if err != nil {
				return err
			}
			rg.finish(run, "FAILED")
			rg.mu.Lock()
			rg.stopped = append(rg.stopped, run.ID)
			rg.mu.Unlock()
			return nil
		},
	}
}

func (rg *policyRig) finish(run store.Run, phase string) {
	rg.t.Helper()
	if _, err := rg.runs.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, CommandID: run.CommandID, Phase: phase,
	}); err != nil {
		rg.t.Fatalf("UpdateRunStatus %s: %v", phase, err)
	}
}

func (rg *policyRig) run(id string) store.Run {
	rg.t.Helper()
	r, err := rg.runs.GetRun(id, store.GlobalOwner)
	if err != nil {
		rg.t.Fatalf("GetRun %s: %v", id, err)
	}
	return r
}

func (rg *policyRig) trigger(id string) store.Trigger {
	rg.t.Helper()
	tr, err := rg.triggers.GetTrigger(id, store.GlobalOwner)
	if err != nil {
		rg.t.Fatalf("GetTrigger: %v", err)
	}
	return tr
}

// newPolicyRig seeds a due every-minute cron trigger with the given policy and returns the rig and its id.
func newPolicyRig(t *testing.T, triggers store.TriggerStore, runs store.RunStore, conns store.ConnectorStore, connID, policy string, window time.Time) (*policyRig, string) {
	t.Helper()
	rg := &policyRig{t: t, triggers: triggers, runs: runs, conns: conns, now: window.Add(time.Second)}
	due := window
	id, err := triggers.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: "wf", ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeCron, Enabled: true,
		CronSpec: "* * * * *", NextFireAt: &due, ConcurrencyPolicy: policy,
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	return rg, id
}

func memoryPolicyRig(t *testing.T, policy string) (*policyRig, string, time.Time) {
	t.Helper()
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	window := time.Now().UTC().Truncate(time.Minute)
	rg, id := newPolicyRig(t, st, st, st, connID, policy, window)
	return rg, id, window
}

func TestSchedulerForbidSkipsWhileTheLastRunIsGoing(t *testing.T) {
	rg, tid, window := memoryPolicyRig(t, store.ConcurrencyForbid)
	sc := rg.scheduler()

	sc.tick()
	runs, _ := rg.fires()
	if len(runs) != 1 {
		t.Fatalf("first window dispatched %d runs, want 1", len(runs))
	}

	rg.setNow(window.Add(61 * time.Second))
	sc.tick()
	if runs, _ = rg.fires(); len(runs) != 1 {
		t.Fatalf("Forbid started a second run while the first was going: %v", runs)
	}
	tr := rg.trigger(tid)
	if tr.LastError != errLastRunStillGoing.Error() {
		t.Fatalf("LastError = %q, want the plain skip sentence", tr.LastError)
	}
	if tr.NextFireAt == nil || !tr.NextFireAt.After(window.Add(61*time.Second)) {
		t.Fatalf("a skipped window must still move on, NextFireAt = %v", tr.NextFireAt)
	}

	rg.finish(rg.run(runs[0]), "SUCCEEDED")
	rg.setNow(window.Add(121 * time.Second))
	sc.tick()
	if runs, _ = rg.fires(); len(runs) != 2 {
		t.Fatalf("Forbid did not fire once the last run finished: %v", runs)
	}
	if tr = rg.trigger(tid); tr.LastError != "" {
		t.Fatalf("a clean fire after a skip must clear the message, got %q", tr.LastError)
	}
}

func TestSchedulerReplaceStopsTheLastRunThenStarts(t *testing.T) {
	rg, _, window := memoryPolicyRig(t, store.ConcurrencyReplace)
	sc := rg.scheduler()

	sc.tick()
	rg.setNow(window.Add(61 * time.Second))
	sc.tick()

	runs, stopped := rg.fires()
	if len(runs) != 2 {
		t.Fatalf("Replace dispatched %d runs over two windows, want 2", len(runs))
	}
	if len(stopped) != 1 || stopped[0] != runs[0] {
		t.Fatalf("Replace stopped %v, want the first run %s", stopped, runs[0])
	}
	if p := rg.run(runs[0]).Phase; p != "FAILED" {
		t.Fatalf("the replaced run is %s, want it stopped before the next one started", p)
	}
}

func TestSchedulerReplaceStartsNothingWhenTheStopFails(t *testing.T) {
	rg, tid, window := memoryPolicyRig(t, store.ConcurrencyReplace)
	sc := rg.scheduler()

	sc.tick()
	rg.stopErr = errors.New("the connector is offline")
	rg.setNow(window.Add(61 * time.Second))
	sc.tick()

	if runs, _ := rg.fires(); len(runs) != 1 {
		t.Fatalf("Replace started a run beside one it could not stop: %v", runs)
	}
	if got := rg.trigger(tid).LastError; !strings.Contains(got, "couldn't be stopped") || !strings.Contains(got, "offline") {
		t.Fatalf("LastError = %q, want the reason in plain words", got)
	}
}

func TestSchedulerAllowStillOverlaps(t *testing.T) {
	rg, _, window := memoryPolicyRig(t, store.ConcurrencyAllow)
	sc := rg.scheduler()

	sc.tick()
	rg.setNow(window.Add(61 * time.Second))
	sc.tick()
	if runs, stopped := rg.fires(); len(runs) != 2 || len(stopped) != 0 {
		t.Fatalf("Allow dispatched %v and stopped %v, want two runs and no stop", runs, stopped)
	}
}

func TestSchedulerReplaceTakesAQueuedRunOutOfTheQueue(t *testing.T) {
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	s := &Server{Runs: st}
	tr := store.Trigger{ID: "t1", OwnerID: store.GlobalOwner}
	id, err := st.CreateRun(store.Run{OwnerID: store.GlobalOwner, ConnectorID: connID, TriggerID: "t1", Phase: store.PhaseQueued})
	if err != nil {
		t.Fatal(err)
	}
	run, _ := st.GetRun(id, store.GlobalOwner)
	if err := s.stopForReplace(tr, run); err != nil {
		t.Fatalf("stopForReplace on a queued run: %v", err)
	}
	if _, err := st.GetRun(id, store.GlobalOwner); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the queued run is still there (err %v); Replace would leave it to start later", err)
	}
}

func TestTwoSchedulersForbidRaceOnMemory(t *testing.T) {
	rg, tid, window := memoryPolicyRig(t, store.ConcurrencyForbid)
	twoSchedulersForbidRace(t, rg, tid, window)
}

func TestTwoSchedulersReplaceRaceOnMemory(t *testing.T) {
	rg, tid, window := memoryPolicyRig(t, store.ConcurrencyReplace)
	twoSchedulersReplaceRace(t, rg, tid, window)
}

// parkFirstFire starts box A's tick and returns once its dispatch is parked before the run row exists.
func parkFirstFire(rg *policyRig, a *Scheduler) (release func()) {
	hold, entered := make(chan struct{}), make(chan struct{}, 1)
	rg.mu.Lock()
	rg.hold, rg.entered = hold, entered
	rg.mu.Unlock()
	done := make(chan struct{})
	go func() { a.tick(); close(done) }()
	<-entered
	return func() { close(hold); <-done }
}

// twoSchedulersForbidRace: box B reaches the next window while box A's run has no row yet.
func twoSchedulersForbidRace(t *testing.T, rg *policyRig, tid string, window time.Time) {
	a, b := rg.scheduler(), rg.scheduler()
	release := parkFirstFire(rg, a)

	rg.setNow(window.Add(61 * time.Second))
	b.tick()
	if runs, _ := rg.fires(); len(runs) != 0 {
		release()
		t.Fatalf("box B fired while box A's run was being created: %v", runs)
	}

	release()
	b.tick()
	runs, _ := rg.fires()
	if len(runs) != 1 {
		t.Fatalf("two boxes dispatched %d runs under Forbid, want 1: %v", len(runs), runs)
	}
	if got := rg.trigger(tid).LastError; got != errLastRunStillGoing.Error() {
		t.Fatalf("box B's window: LastError = %q, want the skip", got)
	}
}

func twoSchedulersReplaceRace(t *testing.T, rg *policyRig, tid string, window time.Time) {
	a, b := rg.scheduler(), rg.scheduler()
	release := parkFirstFire(rg, a)

	rg.setNow(window.Add(61 * time.Second))
	b.tick()
	release()
	b.tick()

	runs, stopped := rg.fires()
	if len(runs) != 2 || len(stopped) != 1 || stopped[0] != runs[0] {
		t.Fatalf("Replace across two boxes: runs %v, stopped %v; want box A's run stopped and one new run", runs, stopped)
	}
	if got := rg.trigger(tid).LastError; got != "" {
		t.Fatalf("LastError = %q after a clean replace", got)
	}
}

func TestFireLeaseFreesACrashedFire(t *testing.T) {
	st := store.NewMemory()
	window := time.Now().UTC().Truncate(time.Minute)
	due := window
	id, _ := st.CreateTrigger(store.Trigger{OwnerID: "a", Type: store.TriggerTypeCron, Enabled: true, CronSpec: "* * * * *", NextFireAt: &due})

	next := window.Add(time.Minute)
	if won, _ := st.ClaimCronFireAlone(id, window, next, window, window.Add(fireLease)); !won {
		t.Fatal("the first claim lost")
	}
	// That box never records the fire, as if it died mid-dispatch.
	later := next.Add(time.Minute)
	if won, _ := st.ClaimCronFireAlone(id, next, later, next.Add(time.Second), next.Add(fireLease)); won {
		t.Fatal("a claim won while the lease was still live")
	}
	if won, _ := st.ClaimCronFireAlone(id, next, later, window.Add(fireLease), window.Add(2*fireLease)); !won {
		t.Fatal("an expired lease still blocked the trigger")
	}
}

func TestTriggerAPIConcurrencyPolicy(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	base := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","enabled":true,`

	var created map[string]any
	postJSON(t, srv.URL+"/api/triggers", []byte(base+`"type":"cron","cronSpec":"0 * * * *"}`), http.StatusOK, &created)
	if created["concurrencyPolicy"] != "Allow" {
		t.Fatalf("a cron trigger with no policy reads %v, want Allow", created["concurrencyPolicy"])
	}
	tid := created["id"].(string)

	postJSON(t, srv.URL+"/api/triggers", []byte(base+`"type":"cron","cronSpec":"0 * * * *","concurrencyPolicy":"Forbid"}`), http.StatusOK, &created)
	if created["concurrencyPolicy"] != "Forbid" {
		t.Fatalf("created policy = %v, want Forbid", created["concurrencyPolicy"])
	}

	for _, bad := range []string{
		base + `"type":"cron","cronSpec":"0 * * * *","concurrencyPolicy":"Sometimes"}`,
		base + `"type":"webhook","concurrencyPolicy":"Forbid"}`,
	} {
		resp, err := http.Post(srv.URL+"/api/triggers", "application/json", strings.NewReader(bad))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST %s = %d, want 400", bad, resp.StatusCode)
		}
	}

	url := srv.URL + "/api/triggers/" + tid
	if code, out := putTrigger(t, url, []byte(`{"namespace":"argo","enabled":true,"cronSpec":"0 * * * *","concurrencyPolicy":"Replace"}`)); code != http.StatusOK || out["concurrencyPolicy"] != "Replace" {
		t.Fatalf("PUT Replace = %d %v", code, out)
	}
	// The enable toggle sends no policy, and must not reset it.
	if code, _ := putTrigger(t, url, []byte(`{"namespace":"argo","enabled":false,"cronSpec":"0 * * * *"}`)); code != http.StatusOK {
		t.Fatalf("PUT without a policy = %d", code)
	}
	if got, _ := st.GetTrigger(tid, store.GlobalOwner); got.ConcurrencyPolicy != store.ConcurrencyReplace {
		t.Fatalf("an unrelated edit changed the policy to %q", got.ConcurrencyPolicy)
	}
	if code, _ := putTrigger(t, url, []byte(`{"namespace":"argo","enabled":true,"cronSpec":"0 * * * *","concurrencyPolicy":"Never"}`)); code != http.StatusBadRequest {
		t.Fatalf("PUT a bad policy = %d, want 400", code)
	}
}
