package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/notify"
	"github.com/dagweave/dagweave/store"
)

// A run that starts waiting at an approval step is said once, on both channels, and only by a
// team that asked. The failing mailer is there so one channel cannot silence the other.
func TestAWaitingRunAlertsOncePerStep(t *testing.T) {
	ctx := context.Background()
	as := auth.NewMemoryStore()
	st := store.NewMemory()
	if err := as.CreateTeam(ctx, auth.Team{ID: store.GlobalOwner, Name: "t"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	wfID, _ := st.Create([]byte(`{}`), "release-with-approval", "", store.GlobalOwner)
	waiting := json.RawMessage(`[{"id":"n1","name":"approve-prod","type":"Suspend","phase":"Running"}]`)
	running := func(uid string, nodes json.RawMessage) store.RunStatusUpdate {
		return store.RunStatusUpdate{OwnerID: store.GlobalOwner, ConnectorID: "c1", ArgoUID: uid, Phase: "Running", Nodes: nodes}
	}
	report := func(local string) store.Run {
		uid := "uid-" + local
		id, err := st.CreateRun(store.Run{OwnerID: store.GlobalOwner, WorkflowID: wfID, LocalOwnerUserID: local,
			ConnectorID: "c1", ArgoUID: uid})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		run, err := st.UpdateRunStatus(running(uid, waiting))
		if err != nil {
			t.Fatalf("UpdateRunStatus: %v", err)
		}
		if run.ID != id {
			t.Fatalf("patched %s, want %s", run.ID, id)
		}
		return run
	}

	slackSrv, slackHits := fakeSlack(http.StatusOK)
	defer slackSrv.Close()
	settings := auth.NotificationSettings{NotifyEmail: "ops@test", SlackWebhookURL: slackSrv.URL}
	if err := as.SetNotificationSettings(ctx, store.GlobalOwner, settings); err != nil {
		t.Fatalf("SetNotificationSettings: %v", err)
	}
	mail := &recordingMailer{failErr: context.DeadlineExceeded}
	n := NewRunNotifier(as, as, st, mail, &notify.SlackNotifier{HTTP: slackSrv.Client()}, "https://app.test")

	run := report("")
	if len(run.JustAwaiting) != 1 || run.JustAwaiting[0] != "approve-prod" {
		t.Fatalf("JustAwaiting = %v, want [approve-prod]", run.JustAwaiting)
	}
	again, err := st.UpdateRunStatus(running("uid-", waiting))
	if err != nil || len(again.JustAwaiting) != 0 {
		t.Fatalf("second report JustAwaiting = %v (%v), want none", again.JustAwaiting, err)
	}

	n.NotifyRunAwaiting(ctx, run)
	if mail.count() != 0 || atomic.LoadInt32(slackHits) != 0 {
		t.Fatalf("off by default: email=%d slack=%d", mail.count(), atomic.LoadInt32(slackHits))
	}

	settings.NotifyOnApproval = true
	if err := as.SetNotificationSettings(ctx, store.GlobalOwner, settings); err != nil {
		t.Fatalf("SetNotificationSettings: %v", err)
	}
	n.NotifyRunAwaiting(ctx, report("alice"))
	if mail.count() != 0 || atomic.LoadInt32(slackHits) != 0 {
		t.Fatalf("local run: email=%d slack=%d", mail.count(), atomic.LoadInt32(slackHits))
	}

	n.NotifyRunAwaiting(ctx, run)
	if mail.count() != 1 || atomic.LoadInt32(slackHits) != 1 {
		t.Fatalf("on: email=%d slack=%d, want 1 and 1", mail.count(), atomic.LoadInt32(slackHits))
	}
	rejected := run
	rejected.Decisions = json.RawMessage(`[{"kind":"rejected","at":"2099-01-01T00:00:00Z","steps":"approve-prod"}]`)
	settings.NotifyOnFailure = true
	if err := as.SetNotificationSettings(ctx, store.GlobalOwner, settings); err != nil {
		t.Fatalf("SetNotificationSettings: %v", err)
	}
	n.NotifyRunAwaiting(ctx, rejected)
	rejected.Phase = "FAILED"
	n.NotifyRunFailed(ctx, rejected)
	if mail.count() != 1 || atomic.LoadInt32(slackHits) != 1 {
		t.Fatalf("rejected: email=%d slack=%d, want still 1 and 1", mail.count(), atomic.LoadInt32(slackHits))
	}
	said := mail.calls[0].subject + mail.calls[0].body
	for _, want := range []string{"release-with-approval", "approve-prod", "https://app.test/runs/" + run.ID} {
		if !strings.Contains(said, want) {
			t.Fatalf("email lacks %q: %q", want, said)
		}
	}
}

// The report that first shows a step waiting is what tells the notifier; a redelivery does not.
func TestAReportedSuspendStepReachesTheNotifierOnce(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemory()
	s := &Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: NewDispatcher()}
	connID, priv := enrolledOwnedConnector(t, mem, store.GlobalOwner)
	notifier := &recordingNotifier{}
	cs := NewConnectorService(mem, mem, s.Dispatcher, nil)
	cs.Notifier = notifier
	srv := httptest.NewServer(s.OuterHandler(cs))
	defer srv.Close()
	if _, err := mem.CreateRun(store.Run{
		ID: "run-x", OwnerID: store.GlobalOwner, ConnectorID: connID, CommandID: "cmd-x", Phase: "PENDING",
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	rs := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL).ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	waiting := &connectorv1.StatusUpdate{
		CommandId: "cmd-x",
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
		Nodes: []*connectorv1.NodeStatus{{Id: "n1", Name: "approve-prod", NodeType: "Suspend",
			Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING}},
	}
	for range 2 {
		if err := rs.Send(waiting); err != nil {
			t.Fatalf("Send: %v", err)
		}
	}
	if _, err := rs.CloseAndReceive(); err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	if len(notifier.awaiting) != 1 {
		t.Fatalf("notified %d times, want 1", len(notifier.awaiting))
	}
}
