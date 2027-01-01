package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// runningFor seeds a run the owner's connector reports as running, and answers every stop sent to it.
func (f *v1Fixture) runningFor(t *testing.T, owner string) string {
	t.Helper()
	wfID, connID := f.runnable(t, owner)
	id, err := f.store.CreateRun(store.Run{OwnerID: owner, WorkflowID: wfID, ConnectorID: connID, Phase: "RUNNING",
		ArgoName: "hello-abc", ArgoNamespace: "argo", ArgoInstanceID: "inst-1"})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	answerApplies(t, &queueHarness{dispatcher: f.srv.Dispatcher, connID: connID}, true)
	return id
}

// The public stop is the run view's Stop button: the same shutdown reaches the
// cluster, the same trail row lands, and it names the token.
func TestV1StopRunStopsThroughTheUIHandler(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.runningFor(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	w := f.post("/api/v1/runs/"+runID+"/stop", tok.Token, "stop-1", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("POST stop = %d, body %s", w.Code, w.Body.String())
	}
	events := f.auditFor(t, uid, auditActionRunStop)
	if len(events) != 1 || events[0].ActorTokenID != tok.ID {
		t.Fatalf("run.stop events = %+v, want one naming the token", events)
	}

	// The same key again answers from the record and sends nothing more.
	w = f.post("/api/v1/runs/"+runID+"/stop", tok.Token, "stop-1", "")
	if w.Code != http.StatusNoContent || w.Header().Get(idempotencyReplayed) != "true" {
		t.Fatalf("replayed stop = %d replayed=%q", w.Code, w.Header().Get(idempotencyReplayed))
	}
	if n := len(f.auditFor(t, uid, auditActionRunStop)); n != 1 {
		t.Fatalf("run.stop events after a replay = %d, want still one", n)
	}
}

func TestV1StopRunNeedsRunsWriteAndAKey(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.runningFor(t, uid)

	reader := f.mint(t, sess, scopeRunsRead)
	if w := f.post("/api/v1/runs/"+runID+"/stop", reader.Token, "k", ""); w.Code != http.StatusForbidden {
		t.Fatalf("stop with runs:read = %d, want 403", w.Code)
	}
	writer := f.mint(t, sess, scopeRunsWrite)
	if w := f.post("/api/v1/runs/"+runID+"/stop", writer.Token, "", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("stop without a key = %d, want 400", w.Code)
	}
	if w := f.post("/api/v1/runs/"+runID+"/stop", writer.Token, "k2", `{"strategy":"terminate"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("stop with an undeclared field = %d, want 400", w.Code)
	}
	if n := len(f.succeededFor(t, uid, auditActionRunStop)); n != 0 {
		t.Fatalf("run.stop events = %d, want none", n)
	}
}

// Another owner's run is a 404, the same as one that does not exist.
func TestV1StopRunCannotReachAnotherOwnersRun(t *testing.T) {
	f := newV1Fixture(t)
	other, _ := f.user(t, "other@test")
	runID := f.runningFor(t, other)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsWrite)
	if w := f.post("/api/v1/runs/"+runID+"/stop", tok.Token, "k", ""); w.Code != http.StatusNotFound {
		t.Fatalf("stop of another owner's run = %d, want 404", w.Code)
	}
}

func TestMCPStopRunCallsThePublicStop(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.runningFor(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
		"name": "dagweave_stop_run", "arguments": map[string]any{"runId": runID, "idempotencyKey": "m1"},
	}})
	w := f.post("/api/v1/mcp", tok.Token, "", string(body))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatalf("tools/call = %d, body %s", w.Code, w.Body.String())
	}
	if n := len(f.auditFor(t, uid, auditActionRunStop)); n != 1 {
		t.Fatalf("run.stop events = %d, want one", n)
	}
}

// Terminate and suspend ride the same public gate as stop: the runs:write scope, a key, a trail row naming the token.
func TestV1TerminateAndSuspendRunThroughTheUIHandler(t *testing.T) {
	for _, c := range []struct{ verb, action string }{
		{"terminate", auditActionRunTerminate},
		{"suspend", auditActionRunSuspend},
	} {
		f := newV1Fixture(t)
		uid, sess := f.user(t, "owner@test")
		runID := f.runningFor(t, uid)

		reader := f.mint(t, sess, scopeRunsRead)
		if w := f.post("/api/v1/runs/"+runID+"/"+c.verb, reader.Token, "k", ""); w.Code != http.StatusForbidden {
			t.Fatalf("%s with runs:read = %d, want 403", c.verb, w.Code)
		}
		tok := f.mint(t, sess, scopeRunsWrite)
		if w := f.post("/api/v1/runs/"+runID+"/"+c.verb, tok.Token, "k1", `{"x":1}`); w.Code != http.StatusBadRequest {
			t.Fatalf("%s with an undeclared field = %d, want 400", c.verb, w.Code)
		}
		if w := f.post("/api/v1/runs/"+runID+"/"+c.verb, tok.Token, "k2", ""); w.Code != http.StatusNoContent {
			t.Fatalf("POST %s = %d, body %s", c.verb, w.Code, w.Body.String())
		}
		events := f.succeededFor(t, uid, c.action)
		if len(events) != 1 || events[0].ActorTokenID != tok.ID {
			t.Fatalf("%s events = %+v, want one naming the token", c.action, events)
		}

		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
			"name": "dagweave_" + c.verb + "_run", "arguments": map[string]any{"runId": runID, "idempotencyKey": "m1"},
		}})
		w := f.post("/api/v1/mcp", tok.Token, "", string(body))
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"isError":true`) {
			t.Fatalf("MCP %s = %d, body %s", c.verb, w.Code, w.Body.String())
		}
		if n := len(f.succeededFor(t, uid, c.action)); n != 2 {
			t.Fatalf("%s events after MCP = %d, want 2", c.action, n)
		}
	}
}

// A suspend after a stop would clear spec.shutdown, so the handler refuses it, and the refusal sends nothing.
func TestV1SuspendIsRefusedOnceTheRunIsStopping(t *testing.T) {
	for _, first := range []string{"stop", "terminate"} {
		f := newV1Fixture(t)
		f.srv.Audit = nil // the trail is off by default; the refusal must not depend on it
		uid, sess := f.user(t, "owner@test")
		runID := f.runningFor(t, uid)
		tok := f.mint(t, sess, scopeRunsWrite)

		if w := f.post("/api/v1/runs/"+runID+"/"+first, tok.Token, "a", ""); w.Code != http.StatusNoContent {
			t.Fatalf("%s = %d, body %s", first, w.Code, w.Body.String())
		}
		w := f.post("/api/v1/runs/"+runID+"/suspend", tok.Token, "b", "")
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already stopping") {
			t.Fatalf("suspend after %s = %d, body %s, want 409 saying the run is stopping", first, w.Code, w.Body.String())
		}
		// The other order is fine: suspend, then stop.
	}
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.runningFor(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)
	for i, verb := range []string{"suspend", "stop"} {
		if w := f.post("/api/v1/runs/"+runID+"/"+verb, tok.Token, "k"+string(rune('a'+i)), ""); w.Code != http.StatusNoContent {
			t.Fatalf("%s = %d, body %s", verb, w.Code, w.Body.String())
		}
	}
}

const waitingAtProd = `[{"id":"s1","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`

// waitingRun is a run of the owner's that waits for an approval, with a connector that takes every command.
func (f *v1Fixture) waitingRun(t *testing.T, owner string) (string, *[]*connectorv1.Command) {
	t.Helper()
	wfID, connID := f.runnable(t, owner)
	id, err := f.store.CreateRun(store.Run{OwnerID: owner, WorkflowID: wfID, ConnectorID: connID, CommandID: "cmd-1",
		Phase: "RUNNING", ArgoName: "hello-abc", ArgoNamespace: "argo", ArgoInstanceID: "inst-1"})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := f.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: owner, ConnectorID: connID, CommandID: "cmd-1",
		Phase: "RUNNING", Nodes: json.RawMessage(waitingAtProd)}); err != nil {
		t.Fatal(err)
	}
	return id, answerControls(t, &queueHarness{dispatcher: f.srv.Dispatcher, connID: connID}, true)
}

func TestV1TerminateAndResumeTakeSteps(t *testing.T) {
	for _, verb := range []string{"terminate", "resume"} {
		t.Run(verb, func(t *testing.T) {
			f := newV1Fixture(t)
			uid, sess := f.user(t, "owner@test")
			runID, seen := f.waitingRun(t, uid)
			tok := f.mint(t, sess, scopeRunsWrite)
			post := func(key, body string, want int) {
				t.Helper()
				if w := f.post("/api/v1/runs/"+runID+"/"+verb, tok.Token, key, body); w.Code != want {
					t.Fatalf("%s %s = %d, body %s, want %d", verb, body, w.Code, w.Body.String(), want)
				}
			}
			post("a", `{"steps":"approve-prod","x":1}`, http.StatusBadRequest)
			post("b", `{"steps":1}`, http.StatusBadRequest)
			post("c", `{"steps":"approve-prod"}{"x":1}`, http.StatusBadRequest)
			post("d", `{"steps":"approve-dev"}`, http.StatusConflict)
			if len(*seen) != 0 {
				t.Fatalf("refused calls sent %d commands", len(*seen))
			}
			post("e", `{"steps":"approve-prod"}`, http.StatusNoContent)
			post("f", `{"steps":"approve-prod"}`, http.StatusConflict)
			if len(*seen) != 1 {
				t.Fatalf("commands = %d, want 1", len(*seen))
			}
		})
	}
	// With no steps a terminate is a plain stop, even after somebody approved.
	for _, body := range []string{"", "{}"} {
		f := newV1Fixture(t)
		uid, sess := f.user(t, "owner@test")
		runID, seen := f.waitingRun(t, uid)
		tok := f.mint(t, sess, scopeRunsWrite)
		if w := f.post("/api/v1/runs/"+runID+"/resume", tok.Token, "a", body); w.Code != http.StatusNoContent {
			t.Fatalf("resume %q = %d, body %s", body, w.Code, w.Body.String())
		}
		if w := f.post("/api/v1/runs/"+runID+"/terminate", tok.Token, "b", body); w.Code != http.StatusNoContent {
			t.Fatalf("terminate %q = %d, body %s", body, w.Code, w.Body.String())
		}
		if len(*seen) != 2 {
			t.Fatalf("commands = %d, want 2", len(*seen))
		}
	}
}
