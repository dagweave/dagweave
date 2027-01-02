package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// Who approved or rejected a run is on the run and its list row with no audit trail, and a
// rejected run is not counted or filtered as a failure.
func TestRunKeepsWhoDecided(t *testing.T) {
	for _, c := range []struct {
		route, end string
		approvals  int
		rejected   bool
		failed     int
	}{
		{"terminate", "FAILED", 0, true, 0},
		{"resume", "FAILED", 1, false, 1},
	} {
		t.Run(c.route, func(t *testing.T) {
			h := newQueueHarness(t, 5)
			id := startRunning(t, h)
			answerControls(t, h, true)
			run, _ := h.store.GetRun(id, store.GlobalOwner)
			report := func(phase, node string) {
				t.Helper()
				if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
					CommandID: run.CommandID, Phase: phase,
					Nodes: json.RawMessage(`[{"id":"s1","name":"approve-prod","phase":"` + node + `","type":"Suspend"}]`)}); err != nil {
					t.Fatal(err)
				}
			}
			report("RUNNING", "RUNNING")
			postStatus(t, h.http.URL+"/api/runs/"+id+"/"+c.route, nil, http.StatusNoContent)
			report(c.end, "FAILED")

			var d runDetail
			getJSON(t, h.http.URL+"/api/runs/"+id, &d)
			if len(d.Approvals) != c.approvals || (d.Rejection != nil) != c.rejected {
				t.Fatalf("approvals %+v rejection %+v", d.Approvals, d.Rejection)
			}
			var list, failed []runSummary
			getJSON(t, h.http.URL+"/api/runs", &list)
			if len(list) != 1 || (list[0].Rejection != nil) != c.rejected {
				t.Fatalf("list = %+v", list)
			}
			if c.rejected && list[0].Rejection.Steps != "approve-prod" {
				t.Fatalf("rejected at %q, want approve-prod", list[0].Rejection.Steps)
			}
			getJSON(t, h.http.URL+"/api/runs?phase=failed", &failed)
			if len(failed) != c.failed {
				t.Fatalf("phase=failed listed %d, want %d", len(failed), c.failed)
			}
			m, err := h.store.OwnerMetrics(run.OwnerID, run.CreatedAt.Add(-1))
			if err != nil || m.Failed != c.failed {
				t.Fatalf("metrics failed = %d (%v), want %d", m.Failed, err, c.failed)
			}
			if !c.rejected {
				return
			}
			// Retried, it can fail for a real reason, and that is a failure.
			// Rows written when a rejected run could still be retried hold this.
			if err := h.store.AddRunDecision(id, run.OwnerID, store.RunDecision{Kind: store.RunRetried, Steps: "approve-prod"}); err != nil {
				t.Fatal(err)
			}
			report("RUNNING", "RUNNING")
			report("FAILED", "FAILED")
			var retried runDetail
			getJSON(t, h.http.URL+"/api/runs/"+id, &retried)
			m, err = h.store.OwnerMetrics(run.OwnerID, run.CreatedAt.Add(-1))
			if err != nil || retried.Rejection != nil || m.Failed != 1 {
				t.Fatalf("after retry: phase %s rejection %+v failed %d (%v), want a plain failure", retried.Phase, retried.Rejection, m.Failed, err)
			}
		})
	}
}

// Two people act on one waiting run: the second, on an old screen, changes nothing.
func TestALateDecisionIsRefused(t *testing.T) {
	const waiting = `[{"id":"s1","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`
	const again = `[{"id":"s1","name":"approve-prod","phase":"SUCCEEDED","type":"Suspend"},{"id":"s2","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`
	const shown = `{"steps":"approve-prod"}`
	setup := func(t *testing.T) (*queueHarness, string, *[]*connectorv1.Command, func(string)) {
		h := newQueueHarness(t, 5)
		id := startRunning(t, h)
		seen := answerControls(t, h, true)
		run, _ := h.store.GetRun(id, store.GlobalOwner)
		report := func(nodes string) {
			t.Helper()
			if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
				CommandID: run.CommandID, Phase: "RUNNING", Nodes: json.RawMessage(nodes)}); err != nil {
				t.Fatal(err)
			}
		}
		report(waiting)
		return h, id, seen, report
	}
	post := func(t *testing.T, h *queueHarness, id, route, body string, want int) {
		t.Helper()
		postStatus(t, h.http.URL+"/api/runs/"+id+"/"+route, []byte(body), want)
	}
	decisions := func(h *queueHarness, id string) int {
		run, _ := h.store.GetRun(id, store.GlobalOwner)
		return len(run.DecisionList())
	}
	for _, c := range []struct{ first, late, body string }{
		{"terminate", "resume", shown},
		{"terminate", "resume", ""},
		{"resume", "terminate", shown},
		{"resume", "resume", shown},
		{"resume", "resume", ""},
	} {
		t.Run(c.first+" then "+c.late+c.body, func(t *testing.T) {
			h, id, seen, _ := setup(t)
			post(t, h, id, c.first, shown, http.StatusNoContent)
			post(t, h, id, c.late, c.body, http.StatusConflict)
			if len(*seen) != 1 || decisions(h, id) != 1 {
				t.Fatalf("commands %d decisions %d, want 1 and 1", len(*seen), decisions(h, id))
			}
		})
	}
	t.Run("steps the run is not at", func(t *testing.T) {
		h, id, seen, _ := setup(t)
		for _, route := range []string{"resume", "terminate"} {
			post(t, h, id, route, `{"steps":"approve-dev"}`, http.StatusConflict)
		}
		post(t, h, id, "resume", `{`, http.StatusBadRequest)
		if len(*seen) != 0 || decisions(h, id) != 0 {
			t.Fatalf("commands %d decisions %d, want none", len(*seen), decisions(h, id))
		}
	})
	t.Run("the same step waits again", func(t *testing.T) {
		h, id, _, report := setup(t)
		post(t, h, id, "resume", shown, http.StatusNoContent)
		report(again)
		post(t, h, id, "resume", shown, http.StatusNoContent)
	})
	t.Run("changed steps", func(t *testing.T) {
		h, id, _, report := setup(t)
		report(`[{"id":"s3","name":"approve-eu","phase":"RUNNING","type":"Suspend"}]`)
		resp, err := http.Post(h.http.URL+"/api/runs/"+id+"/resume", "application/json", strings.NewReader(shown))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "have changed") {
			t.Fatalf("%d %s", resp.StatusCode, body)
		}
	})
	t.Run("a step restarted after the rejection can be approved", func(t *testing.T) {
		h, id, _, report := setup(t)
		post(t, h, id, "terminate", shown, http.StatusNoContent)
		report(`[{"id":"s1","name":"approve-prod","phase":"RUNNING","type":"Suspend","startedAt":"2099-01-01T00:00:00Z"}]`)
		post(t, h, id, "resume", shown, http.StatusNoContent)
	})
	t.Run("approve while the rejection is in flight", func(t *testing.T) {
		h, id, seen, _ := setup(t)
		run, _ := h.store.GetRun(id, store.GlobalOwner)
		if _, err := h.store.ClaimRunDecision(id, run.OwnerID, func(store.Run) (store.RunDecision, error) {
			return store.RunDecision{Kind: store.RunRejected, Steps: "approve-prod", At: time.Now()}, nil
		}); err != nil {
			t.Fatal(err)
		}
		post(t, h, id, "resume", "", http.StatusConflict)
		if len(*seen) != 0 {
			t.Fatalf("sent %d commands", len(*seen))
		}
	})
	t.Run("a refused command takes the decision back", func(t *testing.T) {
		h := newQueueHarness(t, 5)
		id := startRunning(t, h)
		answerApplies(t, h, false)
		run, _ := h.store.GetRun(id, store.GlobalOwner)
		if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
			CommandID: run.CommandID, Phase: "RUNNING", Nodes: json.RawMessage(waiting)}); err != nil {
			t.Fatal(err)
		}
		post(t, h, id, "terminate", shown, http.StatusBadGateway)
		if n := decisions(h, id); n != 0 {
			t.Fatalf("decisions = %d, want none", n)
		}
	})
	t.Run("a succeeded run is not rejected", func(t *testing.T) {
		h, id, _, _ := setup(t)
		post(t, h, id, "terminate", shown, http.StatusNoContent)
		run, _ := h.store.GetRun(id, store.GlobalOwner)
		run.Phase = "SUCCEEDED"
		if run.Rejection() != nil {
			t.Fatal("rejection on a succeeded run")
		}
	})
	t.Run("waits again after a retry", func(t *testing.T) {
		h, id, _, report := setup(t)
		post(t, h, id, "terminate", shown, http.StatusNoContent)
		run, _ := h.store.GetRun(id, store.GlobalOwner)
		if err := h.store.AddRunDecision(id, run.OwnerID, store.RunDecision{Kind: store.RunRetried, Steps: "approve-prod"}); err != nil {
			t.Fatal(err)
		}
		report(waiting)
		post(t, h, id, "resume", shown, http.StatusNoContent)
	})
	t.Run("a rejection shows while the run is still running", func(t *testing.T) {
		h, id, _, _ := setup(t)
		post(t, h, id, "terminate", shown, http.StatusNoContent)
		var d runDetail
		getJSON(t, h.http.URL+"/api/runs/"+id, &d)
		if d.Rejection == nil || d.AwaitingStep != "" {
			t.Fatalf("detail rejection %+v awaiting %q", d.Rejection, d.AwaitingStep)
		}
		for filter, want := range map[string]int{"approval": 0, "rejected": 1, "failed": 0, "running": 1} {
			var list []runSummary
			getJSON(t, h.http.URL+"/api/runs?phase="+filter, &list)
			if len(list) != want {
				t.Fatalf("phase=%s listed %d, want %d", filter, len(list), want)
			}
			if want == 1 && (list[0].Rejection == nil || list[0].AwaitingStep != "") {
				t.Fatalf("phase=%s row = %+v", filter, list[0])
			}
		}
		run, _ := h.store.GetRun(id, store.GlobalOwner)
		ev := (&RunEvents{}).newRunEvent(h.store, run)
		if ev.Rejection == nil || ev.AwaitingStep != "" {
			t.Fatalf("event rejection %+v awaiting %q", ev.Rejection, ev.AwaitingStep)
		}
		health, err := h.store.WorkflowsHealth(run.OwnerID, run.CreatedAt.Add(-1), run.CreatedAt)
		if err != nil || len(health) != 1 || health[0].NeedsApproval != 0 || health[0].Running != 1 || health[0].Failed != 0 {
			t.Fatalf("health = %+v (%v)", health, err)
		}
	})
}

// The 409 names who got there first.
func TestLateDecisionWords(t *testing.T) {
	for want, d := range map[string]*store.RunDecision{
		"marco@example.com already rejected this run at approve-prod.": {Kind: store.RunRejected, By: "marco@example.com", Steps: "approve-prod"},
		"marco@example.com already approved approve-prod.":             {Kind: store.RunApproved, By: "marco@example.com", Steps: "approve-prod"},
		"This run is no longer waiting at approve-prod.":               nil,
		"You already rejected this run at approve-prod.":               {Kind: store.RunRejected, By: "me@example.com", Steps: "approve-prod"},
		"This run was already rejected at approve-prod.":               {Kind: store.RunRejected, Steps: "approve-prod"},
	} {
		var run store.Run
		run.Phase = "RUNNING"
		if d != nil {
			run.Decisions, _ = json.Marshal([]store.RunDecision{*d})
		}
		if err := lateDecision(run, "approve-prod", true, "me@example.com"); err == nil || err.Error() != want {
			t.Errorf("lateDecision = %v, want %q", err, want)
		}
	}
}

// A cluster that never acknowledged may never have had the answer, so a run still waiting
// there can be answered again. The first answer is kept until then.
func TestAnUnconfirmedDecisionCanBeAnsweredAgain(t *testing.T) {
	old := applyAckTimeout
	applyAckTimeout = 50 * time.Millisecond
	t.Cleanup(func() { applyAckTimeout = old })
	for _, first := range []string{"resume", "terminate"} {
		for _, second := range []string{"resume", "terminate"} {
			t.Run(first+" then "+second, func(t *testing.T) {
				h := newQueueHarness(t, 5)
				id := startRunning(t, h)
				run, _ := h.store.GetRun(id, store.GlobalOwner)
				if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
					CommandID: run.CommandID, Phase: "RUNNING",
					Nodes: json.RawMessage(`[{"id":"s1","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`)}); err != nil {
					t.Fatal(err)
				}
				post := func(route string, want int) {
					t.Helper()
					postStatus(t, h.http.URL+"/api/runs/"+id+"/"+route, []byte(`{"steps":"approve-prod"}`), want)
				}
				// Connected, and nothing answers it.
				sub := h.dispatcher.Subscribe(h.connID)
				h.dispatcher.MarkControlsRuns(h.connID, sub, true)
				post(first, http.StatusGatewayTimeout)
				h.dispatcher.Unsubscribe(h.connID, sub)
				run, _ = h.store.GetRun(id, store.GlobalOwner)
				if ds := run.DecisionList(); len(ds) != 1 || !ds[0].Unconfirmed || run.Waiting() != "approve-prod" || len(approvalsOf(run)) != map[string]int{"resume": 1}[first] {
					t.Fatalf("after the 504: decisions %+v, waiting %q", ds, run.Waiting())
				}
				h.dispatcher.drain(h.connID)
				answerControls(t, h, true)
				post(second, http.StatusNoContent)
				post("resume", http.StatusConflict)
				run, _ = h.store.GetRun(id, store.GlobalOwner)
				if got, want := len(approvalsOf(run)), map[string]int{"resume": 1}[second]; got != want {
					t.Fatalf("approvals = %d, want %d: %+v", got, want, run.DecisionList())
				}
			})
		}
	}
}
