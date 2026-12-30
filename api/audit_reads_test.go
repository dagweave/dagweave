// A read that worked writes one row: on a token, through the MCP server, and for a step's
// logs.
package api

import (
	"context"
	"encoding/csv"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// newReads is what the trail gained since before, oldest first.
func (f *v1Fixture) newReads(t *testing.T, owner string, before int) []store.AuditEvent {
	t.Helper()
	all := f.allAudit(t, owner)
	added := all[:len(all)-before]
	out := make([]store.AuditEvent, 0, len(added))
	for i := len(added) - 1; i >= 0; i-- {
		out = append(out, added[i])
	}
	return out
}

func assertTokenRead(t *testing.T, e store.AuditEvent, action, objectType, objectID, tokenName string) {
	t.Helper()
	if e.Action != action || e.ObjectType != objectType || e.ObjectID != objectID {
		t.Errorf("row is %s %s %q, want %s %s %q", e.Action, e.ObjectType, e.ObjectID, action, objectType, objectID)
	}
	if !e.Read || e.Outcome != store.AuditOutcomeSuccess {
		t.Errorf("row read=%v outcome=%s, want a successful read", e.Read, e.Outcome)
	}
	if e.ActorCredential != store.AuditCredentialToken || e.ActorTokenName != tokenName {
		t.Errorf("row names %s %q, want token %q", e.ActorCredential, e.ActorTokenName, tokenName)
	}
	if e.ActorEmail != "owner@test" {
		t.Errorf("row names %q, want the person behind the token", e.ActorEmail)
	}
	if e.ActorIP == "" {
		t.Error("row has no IP")
	}
}

func TestATokenGetWritesOneAuditRow(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "CI poller", scopeRunsRead)
	runID := f.seedRunWithNode(t, uid, "node-1")

	before := len(f.allAudit(t, uid))
	if w := f.get("/api/v1/runs/"+runID, tok.Token); w.Code != http.StatusOK {
		t.Fatalf("GET run = %d body %s", w.Code, w.Body.String())
	}
	rows := f.newReads(t, uid, before)
	if len(rows) != 1 {
		t.Fatalf("one GET wrote %d rows, want 1", len(rows))
	}
	assertTokenRead(t, rows[0], auditActionRunRead, "run", runID, "CI poller")
}

func TestAnMCPReadToolWritesOneAuditRow(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "assistant", scopeRunsRead)
	f.seedRunWithNode(t, uid, "node-1")

	before := len(f.allAudit(t, uid))
	_, resp := f.callTool(t, tok.Token, "dagweave_list_runs", map[string]any{})
	if _, isErr := toolText(t, resp); isErr {
		t.Fatalf("dagweave_list_runs failed: %+v", resp)
	}
	rows := f.newReads(t, uid, before)
	if len(rows) != 1 {
		t.Fatalf("one tool call wrote %d rows, want 1", len(rows))
	}
	assertTokenRead(t, rows[0], auditActionRunList, "run", "", "assistant")
}

func TestALogReadWritesOneAuditRow(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "log tail", scopeRunsLogs)
	runID := f.seedRunWithNode(t, uid, "node-1")

	before := len(f.allAudit(t, uid))
	if w := f.get(nodeLogsPath("/api/v1", runID, "node-1")+"?tail=50", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("GET logs = %d body %s", w.Code, w.Body.String())
	}
	rows := f.newReads(t, uid, before)
	if len(rows) != 1 {
		t.Fatalf("one log read wrote %d rows, want 1", len(rows))
	}
	assertTokenRead(t, rows[0], auditActionRunLogsRead, "run", runID, "log tail")
	if d := string(rows[0].Details); !strings.Contains(d, `"nodeId":"node-1"`) || !strings.Contains(d, `tail=50`) {
		t.Errorf("details %s, want the node and the query", d)
	}
}

// A token is never folded: two reads, two rows.
func TestEveryTokenReadIsItsOwnRow(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "CI poller", scopeWorkflowsRead)

	before := len(f.allAudit(t, uid))
	for i := 0; i < 3; i++ {
		if w := f.get("/api/v1/workflows", tok.Token); w.Code != http.StatusOK {
			t.Fatalf("GET workflows = %d", w.Code)
		}
	}
	if n := len(f.newReads(t, uid, before)); n != 3 {
		t.Fatalf("three reads wrote %d rows, want 3", n)
	}
}

func TestAReadThatFailedWritesNoReadRow(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "CI poller", scopeRunsRead)

	before := len(f.allAudit(t, uid))
	if w := f.get("/api/v1/runs/nope", tok.Token); w.Code != http.StatusNotFound {
		t.Fatalf("GET missing run = %d, want 404", w.Code)
	}
	for _, e := range f.newReads(t, uid, before) {
		if e.Read {
			t.Fatalf("a 404 wrote read row %s", e.Action)
		}
	}
}

func TestEveryPublicReadHasItsOwnAction(t *testing.T) {
	for _, rt := range productionConfigServer(t).v1Routes() {
		if _, ok := v1Reads[rt.method+" "+rt.pattern]; rt.readOnly && !ok {
			t.Errorf("%s %s is a read with no action in v1Reads, so it would be recorded as %s", rt.method, rt.pattern, auditActionAPIRead)
		}
	}
}

// The log view re-reads every few seconds while a step runs. One row per person and step, not one per poll.
func TestABrowserLogPollIsOneRow(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := seedRun(t, f.store, uid, "wf-1", "node-1", "FAILED", "s3://logs/node-1", nil)

	before := len(f.allAudit(t, uid))
	for i := 0; i < 5; i++ {
		if w := f.session(nodeLogsPath("/api", runID, "node-1"), sess); w.Code != http.StatusOK {
			t.Fatalf("session log read = %d body %s", w.Code, w.Body.String())
		}
	}
	rows := f.newReads(t, uid, before)
	if len(rows) != 1 {
		t.Fatalf("five polls wrote %d rows, want 1", len(rows))
	}
	e := rows[0]
	if e.Action != auditActionRunLogsRead || e.ObjectID != runID || !e.Read || e.ActorCredential != store.AuditCredentialSession {
		t.Fatalf("row = %+v, want a browser read of the run's logs", e)
	}
}

func TestTheFoldLetsAReadThroughAfterTheWindow(t *testing.T) {
	var f readFold
	now := time.Now()
	if !f.due("k", now) {
		t.Fatal("the first read was folded")
	}
	if f.due("k", now.Add(browserReadFold-time.Second)) {
		t.Fatal("a repeat inside the window was recorded")
	}
	if !f.due("other", now) {
		t.Fatal("a different object was folded into the first")
	}
	if !f.due("k", now.Add(browserReadFold)) {
		t.Fatal("a read after the window was folded")
	}
}

func TestTheReadsFilterAndTheExport(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "CI poller", scopeWorkflowsRead)
	if w := f.get("/api/v1/workflows", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("GET workflows = %d", w.Code)
	}

	for _, tc := range []struct {
		reads    string
		wantRead bool
	}{{"only", true}, {"hide", false}} {
		events, err := f.store.ListAudit(store.AuditFilter{OwnerID: uid, Reads: tc.reads})
		if err != nil || len(events) == 0 {
			t.Fatalf("reads=%s: %d rows, %v", tc.reads, len(events), err)
		}
		for _, e := range events {
			if e.Read != tc.wantRead {
				t.Errorf("reads=%s returned %s with read=%v", tc.reads, e.Action, e.Read)
			}
		}
	}
	if w := f.session("/api/audit?reads=some", sess); w.Code != http.StatusBadRequest {
		t.Errorf("reads=some = %d, want 400", w.Code)
	}

	before := len(f.allAudit(t, uid))
	w := f.session("/api/audit?format=csv&reads=only", sess)
	if w.Code != http.StatusOK {
		t.Fatalf("export = %d body %s", w.Code, w.Body.String())
	}
	records, err := csv.NewReader(w.Body).ReadAll()
	if err != nil || len(records) != 2 {
		t.Fatalf("export has %d records (%v), want a header and the one read", len(records), err)
	}
	if head, row := records[0], records[1]; slices.Index(head, "read") != 11 || row[11] != "true" || row[6] != auditActionWorkflowList {
		t.Fatalf("export header %v row %v, want the read column set on workflow.list", head, row)
	}
	rows := f.newReads(t, uid, before)
	if len(rows) != 1 || rows[0].Action != auditActionAuditExport || !rows[0].Read {
		t.Fatalf("the export wrote %+v, want one audit.export read", rows)
	}
}

func TestPruneTakesOldReadsAndNothingElse(t *testing.T) {
	m := store.NewMemory()
	old := time.Now().Add(-store.AuditReadRetention - time.Hour)
	for _, e := range []store.AuditEvent{
		{OwnerID: "o", Action: "run.list", Outcome: "success", Read: true, OccurredAt: old},
		{OwnerID: "o", Action: "run.list", Outcome: "success", Read: true},
		{OwnerID: "o", Action: "workflow.delete", Outcome: "success", OccurredAt: old},
	} {
		if _, err := m.AppendAudit(e); err != nil {
			t.Fatal(err)
		}
	}
	n, err := m.PruneAuditReads(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("pruned %d (%v), want the one old read", n, err)
	}
	left, _ := m.ListAudit(store.AuditFilter{OwnerID: "o"})
	if len(left) != 2 {
		t.Fatalf("%d rows left, want the recent read and the old delete", len(left))
	}
}
