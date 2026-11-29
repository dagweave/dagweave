package api

import (
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

const (
	supTrigger = "trig-ci"
	supRepo    = "acme/app"
)

func pushParams(repo, branch string) map[string]string {
	return map[string]string{
		paramGitHubRepo: repo, paramGitHubEvent: store.GitEventPush,
		paramGitHubBranch: branch, paramGitHubSha: "abc123",
	}
}

type supRun struct {
	trigger string
	source  string
	phase   string
	nodes   string
	params  map[string]string
}

func (r supRun) with(f func(*supRun)) supRun {
	f(&r)
	return r
}

// seed stores a run as it would sit after a webhook dispatch, created age ago.
func (h *queueHarness) seed(t *testing.T, r supRun, age time.Duration) string {
	t.Helper()
	params, _ := json.Marshal(r.params)
	run := store.Run{
		OwnerID: store.GlobalOwner, ConnectorID: h.connID, WorkflowID: h.wfID,
		TriggerID: r.trigger, Source: r.source, Phase: r.phase, Params: params,
		CreatedAt: time.Now().Add(-age),
	}
	if r.nodes != "" {
		run.Nodes = json.RawMessage(r.nodes)
	}
	if r.phase != store.PhaseQueued {
		run.CommandID = "cmd-" + age.String()
		run.ArgoName, run.ArgoNamespace, run.ArgoInstanceID = "wf-"+age.String(), "argo", "inst-1"
	}
	id, err := h.store.CreateRun(run)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return id
}

func (h *queueHarness) supersedeFor(fresh string, params map[string]string) {
	h.srv.supersedeEarlierPushRuns(store.Trigger{ID: supTrigger, OwnerID: store.GlobalOwner}, fresh, params)
}

func TestPushSupersedesEarlierUnstartedRunsOfTheSameRowAndBranch(t *testing.T) {
	push := supRun{trigger: supTrigger, source: runSourceGitHub, phase: "PENDING", params: pushParams(supRepo, "main")}
	cases := []struct {
		name string
		old  supRun
		want string // superseded, deleted or untouched
	}{
		{"same row, same branch, pending", push, "superseded"},
		{"only a pending node", push.with(func(r *supRun) { r.nodes = `[{"id":"a","phase":"Pending"}]` }), "superseded"},
		{"still queued in the app", push.with(func(r *supRun) { r.phase = store.PhaseQueued }), "deleted"},
		{"other branch", push.with(func(r *supRun) { r.params = pushParams(supRepo, "renovate/x") }), "untouched"},
		{"other repo", push.with(func(r *supRun) { r.params = pushParams("acme/other", "main") }), "untouched"},
		{"other row", push.with(func(r *supRun) { r.trigger = "trig-other" }), "untouched"},
		{"a node has started", push.with(func(r *supRun) { r.nodes = `[{"id":"a","phase":"Running"}]` }), "untouched"},
		{"already running", push.with(func(r *supRun) { r.phase = "RUNNING" }), "untouched"},
		{"already finished", push.with(func(r *supRun) { r.phase = "SUCCEEDED" }), "untouched"},
		{"pull request run", push.with(func(r *supRun) {
			r.params = map[string]string{paramGitHubRepo: supRepo, paramGitHubEvent: store.GitEventPullRequest, paramGitHubBranch: "main"}
		}), "untouched"},
		{"cron run", supRun{trigger: supTrigger, source: "cron", phase: "PENDING"}, "untouched"},
		{"hand-started run", supRun{source: "manual", phase: "PENDING"}, "untouched"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newQueueHarness(t, 5)
			seen := answerApplies(t, h, true)
			old := h.seed(t, tc.old, time.Hour)
			fresh := h.seed(t, push, time.Second)

			h.supersedeFor(fresh, pushParams(supRepo, "main"))

			got, err := h.store.GetRun(old, store.GlobalOwner)
			switch tc.want {
			case "deleted":
				if !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("queued run should be cancelled, got err=%v", err)
				}
				if len(*seen) != 0 {
					t.Fatalf("a queued run touched the cluster: %d applies", len(*seen))
				}
			case "superseded":
				if err != nil || got.Phase != store.PhaseSuperseded || got.Message != "superseded by "+fresh {
					t.Fatalf("run = %q %q (%v), want superseded by %s", got.Phase, got.Message, err, fresh)
				}
				if len(*seen) != 1 || !strings.Contains(string((*seen)[0].GetManifestYaml()), "shutdown: Stop") {
					t.Fatalf("expected one shutdown apply, got %d", len(*seen))
				}
			default:
				if err != nil || got.Phase != tc.old.phase {
					t.Fatalf("run changed to %q (%v), want untouched %q", got.Phase, err, tc.old.phase)
				}
				if len(*seen) != 0 {
					t.Fatalf("an untouched run sent %d applies", len(*seen))
				}
			}
			if h.phase(t, fresh) != "PENDING" {
				t.Fatalf("the new run changed to %q", h.phase(t, fresh))
			}
		})
	}
}

func TestOlderDeliveryNeverSupersedesANewerRun(t *testing.T) {
	h := newQueueHarness(t, 5)
	seen := answerApplies(t, h, true)
	r := supRun{trigger: supTrigger, source: runSourceGitHub, phase: "PENDING", params: pushParams(supRepo, "main")}
	older := h.seed(t, r, time.Hour)
	newer := h.seed(t, r, time.Second)

	h.supersedeFor(older, pushParams(supRepo, "main"))

	if h.phase(t, newer) != "PENDING" || len(*seen) != 0 {
		t.Fatalf("an older delivery ended a newer run (phase %q, %d applies)", h.phase(t, newer), len(*seen))
	}
}

func TestPullRequestAndTagEventsSupersedeNothing(t *testing.T) {
	for _, event := range []string{store.GitEventPullRequest, store.GitEventTag} {
		h := newQueueHarness(t, 5)
		seen := answerApplies(t, h, true)
		r := supRun{trigger: supTrigger, source: runSourceGitHub, phase: "PENDING", params: pushParams(supRepo, "main")}
		old := h.seed(t, r, time.Hour)
		fresh := h.seed(t, r, time.Second)
		p := pushParams(supRepo, "main")
		p[paramGitHubEvent] = event

		h.supersedeFor(fresh, p)

		if h.phase(t, old) != "PENDING" || len(*seen) != 0 {
			t.Fatalf("%s event ended an earlier run (phase %q)", event, h.phase(t, old))
		}
	}
}

func TestSupersedeLeavesTheRunAloneWhenTheClusterRefusesTheStop(t *testing.T) {
	h := newQueueHarness(t, 5)
	answerApplies(t, h, false)
	r := supRun{trigger: supTrigger, source: runSourceGitHub, phase: "PENDING", params: pushParams(supRepo, "main")}
	old := h.seed(t, r, time.Hour)
	fresh := h.seed(t, r, time.Second)

	h.supersedeFor(fresh, pushParams(supRepo, "main"))

	if got := h.phase(t, old); got != "PENDING" {
		t.Fatalf("a refused stop still marked the run %q; it is still on the cluster", got)
	}
}

// The stop makes Argo report the Workflow failed. That report must not turn a superseded run red.
func TestSupersededRunIgnoresTheClustersLaterReport(t *testing.T) {
	h := newQueueHarness(t, 5)
	answerApplies(t, h, true)
	r := supRun{trigger: supTrigger, source: runSourceGitHub, phase: "PENDING", params: pushParams(supRepo, "main")}
	old := h.seed(t, r, time.Hour)
	fresh := h.seed(t, r, time.Second)
	h.supersedeFor(fresh, pushParams(supRepo, "main"))

	run, _ := h.store.GetRun(old, store.GlobalOwner)
	updated, err := h.store.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, CommandID: run.CommandID,
		Phase: "FAILED", Message: "Stopped with strategy 'Stop'",
	})
	if err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if updated.Phase != store.PhaseSuperseded || updated.Message != "superseded by "+fresh || updated.JustFailed {
		t.Fatalf("report changed the run to %q %q failed=%v", updated.Phase, updated.Message, updated.JustFailed)
	}
	live, _ := h.store.LiveTriggerRuns(store.GlobalOwner, supTrigger)
	for _, l := range live {
		if l.ID == old {
			t.Fatal("a superseded run is still counted live")
		}
	}
}

func TestSupersededCheckIsCancelledNotFailed(t *testing.T) {
	if c, _ := checkVerdict(store.PhaseSuperseded); c != "cancelled" {
		t.Fatalf("superseded check conclusion = %q, want cancelled", c)
	}
}

// A stop the connector was too slow to answer is sent again, because it may or may not have landed.
func TestSupersedeAsksAgainWhenTheFirstStopGetsNoAnswer(t *testing.T) {
	defer func(d time.Duration) { applyAckTimeout = d }(applyAckTimeout)
	applyAckTimeout = 50 * time.Millisecond
	h := newQueueHarness(t, 5)
	sub := h.dispatcher.Subscribe(h.connID)
	var applies atomic.Int32
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range h.dispatcher.drain(h.connID) {
				if cmd.GetApplyWorkflowTemplate() == nil {
					continue
				}
				if applies.Add(1) > 1 {
					h.dispatcher.ResolveApply(h.connID, cmd.GetCommandId(), &connectorv1.ApplyResourceResult{Ok: true})
				}
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		h.dispatcher.Unsubscribe(h.connID, sub)
	})
	r := supRun{trigger: supTrigger, source: runSourceGitHub, phase: "PENDING", params: pushParams(supRepo, "main")}
	old := h.seed(t, r, time.Hour)
	fresh := h.seed(t, r, time.Second)

	h.supersedeFor(fresh, pushParams(supRepo, "main"))

	if got := h.phase(t, old); got != store.PhaseSuperseded {
		t.Fatalf("run is %q after a stop that was answered on the second try, want %q (applies: %d)", got, store.PhaseSuperseded, applies.Load())
	}
}
