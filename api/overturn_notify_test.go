package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/notify"
	"github.com/dagweave/dagweave/store"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// countingReleaser stands in for the per-run namespace release. It counts rather
// than deletes, because the ledger row already makes a second delete a no-op and the
// question here is whether a second one was ever asked for.
type countingReleaser struct {
	mu  sync.Mutex
	ids []string
}

func (c *countingReleaser) ReleaseRunNamespace(_, runID string) {
	c.mu.Lock()
	c.ids = append(c.ids, runID)
	c.mu.Unlock()
}

func (c *countingReleaser) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.ids)
}

// TestAnOverturnedVerdictRePostsTheCheckAndReleasesOnce is the Memory half; the
// Postgres half is in overturn_notify_postgres_integration_test.go.
func TestAnOverturnedVerdictRePostsTheCheckAndReleasesOnce(t *testing.T) {
	overturnRePostsTheCheckAndReleasesOnce(t, store.NewMemory())
}

// overturnRePostsTheCheckAndReleasesOnce walks one run through a late resync: a
// connector whose status was refused for a whole session fails under the stuck-run
// sweep, then a later session delivers SUCCEEDED in one report, with no RUNNING in
// between.
//
// Three things follow from that last report. GitHub is owed the new verdict, because
// its check says failure and the run succeeded. The per-run namespace is not owed a
// second delete, because the run ended once and the delete went then. And the person
// emailed about the failure is owed the retraction. None of the three can ride
// store.Run.JustTerminal, which is false here.
//
// The FAILED that opens it comes over the connector's own stream, not out of the
// reaper, so the namespace release has a first firing to be counted against.
func overturnRePostsTheCheckAndReleasesOnce(t *testing.T, runs store.RunStore) {
	t.Helper()
	ctx := context.Background()
	mem := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: mem, Connectors: mem, Runs: runs, Dispatcher: dispatcher}
	f := newFakeGitHubChecks(t)

	connID, priv := enrolledOwnedConnector(t, mem, store.GlobalOwner)
	wfID, _ := mem.Create([]byte(`{}`), "payments-sync", "", store.GlobalOwner)

	ns := &countingReleaser{}
	notifier := &recordingNotifier{}
	cs := NewConnectorService(mem, runs, dispatcher, nil)
	cs.Checks = reporterAgainst(t, f, mem)
	cs.Namespaces = ns
	cs.Notifier = notifier
	srv := httptest.NewServer(s.OuterHandler(cs))
	defer srv.Close()

	const sha = "d3adb33fd3adb33fd3adb33fd3adb33fd3adb33f"
	if _, err := runs.CreateRun(store.Run{
		ID: "run-x", OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: wfID,
		CommandID: "cmd-x", Phase: "PENDING", Source: runSourceGitHub, TriggerID: "trg-1",
		Params: githubRunParams(t, "acme/widget", sha),
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	started := time.Date(2026, 8, 16, 17, 24, 35, 0, time.UTC)
	finished := time.Date(2026, 8, 16, 17, 40, 51, 0, time.UTC)
	failed := &connectorv1.StatusUpdate{
		CommandId: "cmd-x",
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED,
		Message:   "no response from the connector",
	}

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)
	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs.Send(failed); err != nil {
		t.Fatalf("Send FAILED: %v", err)
	}
	// A redelivery in between, so the counts below are about the overturn and not it.
	if err := rs.Send(failed); err != nil {
		t.Fatalf("Send FAILED (redelivered): %v", err)
	}
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId:  "cmd-x",
		Phase:      connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
		StartedAt:  timestamppb.New(started),
		FinishedAt: timestamppb.New(finished),
	}); err != nil {
		t.Fatalf("Send SUCCEEDED: %v", err)
	}
	// The same bug pointing the other way: a green commit that has to go red.
	if err := rs.Send(&connectorv1.StatusUpdate{
		CommandId: "cmd-x",
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED,
		Message:   "exit 1",
	}); err != nil {
		t.Fatalf("Send FAILED after SUCCEEDED: %v", err)
	}
	if _, err := rs.CloseAndReceive(); err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}

	posts := f.checkRuns()
	if len(posts) != 3 {
		t.Fatalf("check runs posted = %d, want 3: the failure, the report taking it back, and the one taking that back (all requests: %+v)",
			len(posts), f.all())
	}
	conclusions := make([]string, 0, len(posts))
	for i, p := range posts {
		var body map[string]any
		if err := json.Unmarshal(p.Body, &body); err != nil {
			t.Fatalf("decode check-run body %d %q: %v", i, p.Body, err)
		}
		if body["head_sha"] != sha {
			t.Errorf("check run %d head_sha = %v, want the commit the push carried, %s", i, body["head_sha"], sha)
		}
		if body["external_id"] != "run-x" {
			t.Errorf("check run %d external_id = %v, want run-x", i, body["external_id"])
		}
		concl, _ := body["conclusion"].(string)
		conclusions = append(conclusions, concl)
		if i == 1 {
			out, _ := body["output"].(map[string]any)
			if out["title"] != "Run succeeded" {
				t.Errorf("the second check reads %v, want Run succeeded", out["title"])
			}
		}
	}
	if conclusions[0] != "failure" || conclusions[1] != "success" || conclusions[2] != "failure" {
		t.Fatalf("conclusions = %v, want [failure success failure]: the commit follows the verdict wherever it goes", conclusions)
	}

	if ns.count() != 1 {
		t.Fatalf("the per-run namespace was released %d times, want exactly 1: the run reached its end once, and an overturn is not a second end", ns.count())
	}
	if notifier.count() != 2 {
		t.Fatalf("run-failure alerts = %d, want 2: the reap and the real failure at the end", notifier.count())
	}
	if notifier.corrections() != 1 {
		t.Fatalf("run-corrected alerts = %d, want exactly 1: only one of the three reports left a failure behind it", notifier.corrections())
	}

	// Read only to name the run the three checks and the retraction were about.
	got, err := runs.GetRun("run-x", store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Phase != "FAILED" {
		t.Fatalf("phase = %q, want FAILED", got.Phase)
	}
}

// TestAPersonToldARunFailedIsToldItDidNot is the half that reaches a person: the
// failure email arrived in an inbox and nothing went back to retract it.
//
// It runs the real notifier over a recording mailer and a fake Slack webhook, through
// the connector's own status stream, so what is asserted is the message that would be
// sent.
func TestAPersonToldARunFailedIsToldItDidNot(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	as := auth.NewMemoryStore()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	wfID, _ := st.Create([]byte(`{}`), "payments-sync", "", store.GlobalOwner)
	if err := as.CreateTeam(ctx, auth.Team{ID: store.GlobalOwner, Name: "t"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}

	slackSrv, slackHits := fakeSlack(http.StatusOK)
	defer slackSrv.Close()
	if err := as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{
		NotifyOnFailure: true, NotifyEmail: "ops@test", SlackWebhookURL: slackSrv.URL,
	}); err != nil {
		t.Fatalf("SetNotificationSettings: %v", err)
	}
	mm := &recordingMailer{}

	cs := NewConnectorService(st, st, dispatcher, nil)
	cs.Notifier = NewRunNotifier(as, as, st, mm, &notify.SlackNotifier{HTTP: slackSrv.Client()}, "https://app.test")
	srv := httptest.NewServer(s.OuterHandler(cs))
	defer srv.Close()

	if _, err := st.CreateRun(store.Run{
		ID: "run-x", OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: wfID,
		CommandID: "cmd-x", Phase: "PENDING",
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)
	send := func(u *connectorv1.StatusUpdate) {
		t.Helper()
		rs := client.ReportStatus(ctx)
		rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
		if err := rs.Send(u); err != nil {
			t.Fatalf("Send %v: %v", u.GetPhase(), err)
		}
		if _, err := rs.CloseAndReceive(); err != nil {
			t.Fatalf("CloseAndReceive: %v", err)
		}
	}

	send(&connectorv1.StatusUpdate{
		CommandId: "cmd-x",
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED,
		Message:   "no response from the connector",
	})
	if mm.count() != 1 {
		t.Fatalf("after the failure: emails = %d, want 1", mm.count())
	}

	send(&connectorv1.StatusUpdate{
		CommandId: "cmd-x",
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
	})
	if mm.count() != 2 {
		t.Fatalf("emails = %d, want 2: the failure and the retraction of it", mm.count())
	}
	if got := atomic.LoadInt32(slackHits); got != 2 {
		t.Fatalf("slack posts = %d, want 2: the failure and the retraction of it", got)
	}

	c := mm.calls[1]
	if c.to != "ops@test" {
		t.Errorf("retraction went to %q, want the address the failure went to", c.to)
	}
	if c.subject != "dagweave run did not fail: payments-sync" {
		t.Errorf("retraction subject = %q, want one that reads in a notification list", c.subject)
	}
	for _, want := range []string{"payments-sync", "did not fail", "SUCCEEDED", "https://app.test/runs/run-x"} {
		if !strings.Contains(c.body, want) {
			t.Errorf("retraction body missing %q: %s", want, c.body)
		}
	}

	// A redelivered SUCCEEDED leaves no failure, so there is nothing left to withdraw.
	send(&connectorv1.StatusUpdate{
		CommandId: "cmd-x",
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
	})
	if mm.count() != 2 {
		t.Fatalf("emails = %d after a redelivered SUCCEEDED, want 2", mm.count())
	}
}
