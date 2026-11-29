package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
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
)

// recordingMailer is a mailer.Mailer that records SendRunFailed calls (and can be
// forced to fail) so a test can assert the run-failure email fired exactly once and
// that a send error is swallowed best-effort.
type recordingMailer struct {
	mu      sync.Mutex
	calls   []mailCall
	failErr error
}

type mailCall struct{ to, subject, body string }

func (m *recordingMailer) SendVerification(context.Context, string, string) error  { return nil }
func (m *recordingMailer) SendPasswordReset(context.Context, string, string) error { return nil }
func (m *recordingMailer) SendInvite(context.Context, string, string, string, string) error {
	return nil
}
func (m *recordingMailer) SendDuplicateSignup(context.Context, string, string) error {
	return nil
}
func (m *recordingMailer) SendMFALockout(context.Context, string, int) error {
	return nil
}
func (m *recordingMailer) SendOperatorNotice(context.Context, string, string, string, string) error {
	return nil
}
func (m *recordingMailer) SendSignInLink(context.Context, string, string) error {
	return nil
}
func (m *recordingMailer) SendRunFailed(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	m.calls = append(m.calls, mailCall{to, subject, body})
	m.mu.Unlock()
	return m.failErr
}

func (m *recordingMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

// fakeSlack is an httptest server standing in for a Slack incoming webhook. It
// counts POSTs and replies with the configured status (200 unless overridden).
func fakeSlack(status int) (*httptest.Server, *int32) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(status)
	}))
	return srv, &hits
}

// TestRunNotifierChannelsAndGating exercises the notifier orchestration directly:
// both channels fire when configured, an unset channel is skipped, the master
// toggle and a missing team make it a no-op, and a send error is swallowed.
func TestRunNotifierChannelsAndGating(t *testing.T) {
	ctx := context.Background()
	as := auth.NewMemoryStore()
	st := store.NewMemory()
	wfID, _ := st.Create([]byte(`{}`), "nightly-etl", "", store.GlobalOwner)
	run := store.Run{ID: "run-1", OwnerID: store.GlobalOwner, WorkflowID: wfID, Phase: "FAILED",
		RootCauseNode: "build", RootCauseMessage: "exit 137"}

	if err := as.CreateTeam(ctx, auth.Team{ID: store.GlobalOwner, Name: "t"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}

	slackSrv, slackHits := fakeSlack(http.StatusOK)
	defer slackSrv.Close()
	slack := &notify.SlackNotifier{HTTP: slackSrv.Client()}

	// Both channels on.
	if err := as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{
		NotifyOnFailure: true, NotifyEmail: "ops@test", SlackWebhookURL: slackSrv.URL,
	}); err != nil {
		t.Fatalf("SetNotificationSettings: %v", err)
	}
	mm := &recordingMailer{}
	n := NewRunNotifier(as, as, st, mm, slack, "https://app.test")
	n.NotifyRunFailed(ctx, run)
	if mm.count() != 1 {
		t.Fatalf("both-on: email count = %d, want 1", mm.count())
	}
	if got := atomic.LoadInt32(slackHits); got != 1 {
		t.Fatalf("both-on: slack hits = %d, want 1", got)
	}
	// The email carries the workflow name, failing node and the run link.
	c := mm.calls[0]
	if c.to != "ops@test" {
		t.Fatalf("email to = %q, want ops@test", c.to)
	}
	for _, want := range []string{"nightly-etl", "build", "exit 137", "https://app.test/runs/run-1"} {
		if !strings.Contains(c.subject+c.body, want) {
			t.Fatalf("email missing %q; subject=%q body=%q", want, c.subject, c.body)
		}
	}

	// Toggle off: nothing fires.
	_ = as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{NotifyOnFailure: false, NotifyEmail: "ops@test"})
	mm2 := &recordingMailer{}
	before := atomic.LoadInt32(slackHits)
	NewRunNotifier(as, as, st, mm2, slack, "").NotifyRunFailed(ctx, run)
	if mm2.count() != 0 || atomic.LoadInt32(slackHits) != before {
		t.Fatalf("toggle-off: fired something (email=%d slackΔ=%d)", mm2.count(), atomic.LoadInt32(slackHits)-before)
	}

	// Unknown team (no settings row): no-op.
	other := store.Run{ID: "r2", OwnerID: "no-such-team", WorkflowID: wfID, Phase: "FAILED"}
	mm3 := &recordingMailer{}
	NewRunNotifier(as, as, st, mm3, slack, "").NotifyRunFailed(ctx, other)
	if mm3.count() != 0 {
		t.Fatalf("unknown-team: email count = %d, want 0", mm3.count())
	}

	// A run on somebody's own machine: the team's channels would tell the team about it.
	_ = as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{
		NotifyOnFailure: true, NotifyEmail: "ops@test", SlackWebhookURL: slackSrv.URL,
	})
	local := run
	local.LocalOwnerUserID = "alice"
	mmLocal := &recordingMailer{}
	before = atomic.LoadInt32(slackHits)
	localNotifier := NewRunNotifier(as, as, st, mmLocal, slack, "")
	localNotifier.NotifyRunFailed(ctx, local)
	localNotifier.NotifyRunCorrected(ctx, local)
	if mmLocal.count() != 0 || atomic.LoadInt32(slackHits) != before {
		t.Fatalf("local run: fired something (email=%d slackΔ=%d)", mmLocal.count(), atomic.LoadInt32(slackHits)-before)
	}

	// Email only (no Slack webhook configured): Slack skipped.
	_ = as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{NotifyOnFailure: true, NotifyEmail: "ops@test"})
	mm4 := &recordingMailer{}
	before = atomic.LoadInt32(slackHits)
	NewRunNotifier(as, as, st, mm4, slack, "").NotifyRunFailed(ctx, run)
	if mm4.count() != 1 || atomic.LoadInt32(slackHits) != before {
		t.Fatalf("email-only: email=%d (want 1), slackΔ=%d (want 0)", mm4.count(), atomic.LoadInt32(slackHits)-before)
	}

	// Best-effort: a failing mailer and a 500 Slack must not panic or propagate.
	errSlack, _ := fakeSlack(http.StatusInternalServerError)
	defer errSlack.Close()
	_ = as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{
		NotifyOnFailure: true, NotifyEmail: "ops@test", SlackWebhookURL: errSlack.URL,
	})
	failMailer := &recordingMailer{failErr: context.DeadlineExceeded}
	NewRunNotifier(as, as, st, failMailer, &notify.SlackNotifier{HTTP: errSlack.Client()}, "").NotifyRunFailed(ctx, run)
	// No assertion beyond "did not panic / returned": both channels were attempted.
	if failMailer.count() != 1 {
		t.Fatalf("best-effort: mailer should still be attempted once, got %d", failMailer.count())
	}
}

// TestNotifyConnectorOfflineChannelsAndGating exercises the offline notifier
// orchestration: both channels fire when configured with the offline copy + a
// connectors deep-link, the NotifyOnFailure toggle does not silence it, and the one
// switch that does is MuteConnectorOffline, which is off until somebody sets it.
func TestNotifyConnectorOfflineChannelsAndGating(t *testing.T) {
	ctx := context.Background()
	as := auth.NewMemoryStore()
	st := store.NewMemory()
	at := time.Date(2026, 7, 20, 15, 4, 5, 0, time.UTC)
	conn := store.Connector{ID: "conn-1", OwnerID: store.GlobalOwner, Name: "prod-cluster"}

	if err := as.CreateTeam(ctx, auth.Team{ID: store.GlobalOwner, Name: "t"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	// A personal team's id is its owner's, which is what ownerEmail resolves through.
	if err := as.CreateUser(ctx, auth.User{ID: store.GlobalOwner, Email: "owner@test"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	slackSrv, slackHits := fakeSlack(http.StatusOK)
	defer slackSrv.Close()
	slack := &notify.SlackNotifier{HTTP: slackSrv.Client()}

	// Both channels on: one email, one Slack post, carrying the offline copy + link.
	if err := as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{
		NotifyOnFailure: true, NotifyEmail: "ops@test", SlackWebhookURL: slackSrv.URL,
	}); err != nil {
		t.Fatalf("SetNotificationSettings: %v", err)
	}
	mm := &recordingMailer{}
	n := NewRunNotifier(as, as, st, mm, slack, "https://app.test")
	n.NotifyConnectorOffline(ctx, conn, at)
	if mm.count() != 1 {
		t.Fatalf("both-on: email count = %d, want 1", mm.count())
	}
	if got := atomic.LoadInt32(slackHits); got != 1 {
		t.Fatalf("both-on: slack hits = %d, want 1", got)
	}
	c := mm.calls[0]
	if c.to != "ops@test" {
		t.Fatalf("email to = %q, want ops@test", c.to)
	}
	for _, want := range []string{"prod-cluster", "cluster offline", "went offline", "https://app.test/settings/clusters"} {
		if !strings.Contains(c.subject+c.body, want) {
			t.Fatalf("email missing %q; subject=%q body=%q", want, c.subject, c.body)
		}
	}

	// Toggle off, both channels still configured: the run-failure gate does not apply.
	_ = as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{
		NotifyOnFailure: false, NotifyEmail: "ops@test", SlackWebhookURL: slackSrv.URL,
	})
	mm2 := &recordingMailer{}
	before := atomic.LoadInt32(slackHits)
	NewRunNotifier(as, as, st, mm2, slack, "").NotifyConnectorOffline(ctx, conn, at)
	if mm2.count() != 1 || atomic.LoadInt32(slackHits) != before+1 {
		t.Fatalf("toggle-off: email=%d slackΔ=%d, want 1 and 1", mm2.count(), atomic.LoadInt32(slackHits)-before)
	}

	// A deployment with nothing configured: the owner's address is used. Also the default-on case, MuteConnectorOffline being zero here.
	_ = as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{})
	mm3 := &recordingMailer{}
	NewRunNotifier(as, as, st, mm3, slack, "").NotifyConnectorOffline(ctx, conn, at)
	if mm3.count() != 1 {
		t.Fatalf("unconfigured: email count = %d, want 1", mm3.count())
	}
	if to := mm3.calls[0].to; to != "owner@test" {
		t.Fatalf("unconfigured: email to = %q, want owner@test", to)
	}

	// Muted silences both channels, off the same settings that sent two above.
	_ = as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{
		NotifyOnFailure: true, NotifyEmail: "ops@test", SlackWebhookURL: slackSrv.URL,
		MuteConnectorOffline: true,
	})
	mm4 := &recordingMailer{}
	before = atomic.LoadInt32(slackHits)
	NewRunNotifier(as, as, st, mm4, slack, "https://app.test").NotifyConnectorOffline(ctx, conn, at)
	if mm4.count() != 0 || atomic.LoadInt32(slackHits) != before {
		t.Fatalf("muted: email=%d slackΔ=%d, want 0 and 0", mm4.count(), atomic.LoadInt32(slackHits)-before)
	}

	// The mute is this alert's alone: a muted team still hears about failed runs.
	mm5 := &recordingMailer{}
	NewRunNotifier(as, as, st, mm5, slack, "https://app.test").
		NotifyRunFailed(ctx, store.Run{ID: "run-1", OwnerID: store.GlobalOwner, WorkflowID: "wf-1"})
	if mm5.count() != 1 {
		t.Fatalf("muted: run-failure email count = %d, want 1", mm5.count())
	}
}

// TestReportStatusRunFailedNotifiesOnce is the end-to-end guarantee through the
// connector status path: the first transition into FAILED fires exactly one email
// and one Slack post, a redelivered FAILED for the same run fires nothing, and a
// Slack/email send error never breaks the status update (the ack still succeeds).
func TestReportStatusRunFailedNotifiesOnce(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	as := auth.NewMemoryStore()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	// Auth-off REST owner is GlobalOwner (""); own the connector, workflow, and the
	// team-settings row by "" so the whole path lines up.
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

	// Seed a running run keyed by a known command_id (bypasses REST dispatch).
	if _, err := st.CreateRun(store.Run{
		ID: "run-x", OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: wfID,
		CommandID: "cmd-x", Phase: "RUNNING",
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)

	failedUpdate := &connectorv1.StatusUpdate{
		CommandId: "cmd-x",
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED,
		Message:   "boom",
		Nodes: []*connectorv1.NodeStatus{
			{Id: "n1", Name: "migrate", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED, Message: "exit 1"},
		},
	}

	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	// Send FAILED, then a redelivered FAILED for the same run.
	if err := rs.Send(failedUpdate); err != nil {
		t.Fatalf("Send FAILED: %v", err)
	}
	if err := rs.Send(failedUpdate); err != nil {
		t.Fatalf("Send FAILED (redelivered): %v", err)
	}
	ack, err := rs.CloseAndReceive()
	if err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
	if ack.Msg.GetAccepted() != 2 {
		t.Fatalf("accepted = %d, want 2 (both status updates applied)", ack.Msg.GetAccepted())
	}

	// Exactly one email and one Slack post despite two FAILED updates.
	if mm.count() != 1 {
		t.Fatalf("email count = %d, want exactly 1 (fire once on first failure)", mm.count())
	}
	if got := atomic.LoadInt32(slackHits); got != 1 {
		t.Fatalf("slack hits = %d, want exactly 1", got)
	}

	// A subsequent SUCCEEDED run fires nothing further.
	if _, err := st.CreateRun(store.Run{
		ID: "run-ok", OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: wfID,
		CommandID: "cmd-ok", Phase: "RUNNING",
	}); err != nil {
		t.Fatalf("CreateRun ok: %v", err)
	}
	rs2 := client.ReportStatus(ctx)
	rs2.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs2.Send(&connectorv1.StatusUpdate{CommandId: "cmd-ok", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED}); err != nil {
		t.Fatalf("Send SUCCEEDED: %v", err)
	}
	if _, err := rs2.CloseAndReceive(); err != nil {
		t.Fatalf("CloseAndReceive ok: %v", err)
	}
	if mm.count() != 1 || atomic.LoadInt32(slackHits) != 1 {
		t.Fatalf("SUCCEEDED run re-fired: email=%d slack=%d", mm.count(), atomic.LoadInt32(slackHits))
	}
}

// TestReportStatusFailedNotifyErrorDoesNotBreakStatus proves best-effort: even when
// both channels error (a 500 Slack webhook and a failing mailer), the status update
// still applies and the connector's ack succeeds.
func TestReportStatusFailedNotifyErrorDoesNotBreakStatus(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	as := auth.NewMemoryStore()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}

	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	wfID, _ := st.Create([]byte(`{}`), "wf", "", store.GlobalOwner)
	_ = as.CreateTeam(ctx, auth.Team{ID: store.GlobalOwner, Name: "t"})

	errSlack, _ := fakeSlack(http.StatusInternalServerError)
	defer errSlack.Close()
	_ = as.SetNotificationSettings(ctx, store.GlobalOwner, auth.NotificationSettings{
		NotifyOnFailure: true, NotifyEmail: "ops@test", SlackWebhookURL: errSlack.URL,
	})

	cs := NewConnectorService(st, st, dispatcher, nil)
	cs.Notifier = NewRunNotifier(as, as, st, &recordingMailer{failErr: context.DeadlineExceeded},
		&notify.SlackNotifier{HTTP: errSlack.Client()}, "")
	srv := httptest.NewServer(s.OuterHandler(cs))
	defer srv.Close()

	if _, err := st.CreateRun(store.Run{ID: "r", OwnerID: store.GlobalOwner, ConnectorID: connID,
		WorkflowID: wfID, CommandID: "cmd", Phase: "RUNNING"}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)
	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs.Send(&connectorv1.StatusUpdate{CommandId: "cmd", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED, Message: "boom"}); err != nil {
		t.Fatalf("Send FAILED: %v", err)
	}
	ack, err := rs.CloseAndReceive()
	if err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
	if ack.Msg.GetAccepted() != 1 {
		t.Fatalf("accepted = %d, want 1 (notification error must not break the status update)", ack.Msg.GetAccepted())
	}
	got, err := st.GetRun("r", store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Phase != "FAILED" {
		t.Fatalf("run phase = %q, want FAILED (status update must still apply)", got.Phase)
	}
}

// TestNotifyNonPersonalTeamReachesItsOwners covers a team made with "Create a
// team": its id is no user's, so with the address box blank the alert has to
// resolve the owners. Every owner hears it, an editor does not, and Slack posts too.
func TestNotifyNonPersonalTeamReachesItsOwners(t *testing.T) {
	s, as := teamServer()
	st := store.NewMemory()
	ctx := context.Background()
	alice := mkTeamUser(t, as, "alice@test")
	bob := mkTeamUser(t, as, "bob@test")
	carol := mkTeamUser(t, as, "carol@test")
	tid := createTeamAs(t, s, alice, "Acme")
	addMemberDirect(t, as, tid, bob, auth.RoleOwner)
	addMemberDirect(t, as, tid, carol, auth.RoleEditor)

	slackSrv, slackHits := fakeSlack(http.StatusOK)
	defer slackSrv.Close()
	slack := &notify.SlackNotifier{HTTP: slackSrv.Client()}
	if err := as.SetNotificationSettings(ctx, tid, auth.NotificationSettings{
		NotifyOnFailure: true, SlackWebhookURL: slackSrv.URL,
	}); err != nil {
		t.Fatalf("SetNotificationSettings: %v", err)
	}

	sentTo := func(mm *recordingMailer) []string {
		var got []string
		for _, c := range mm.calls {
			got = append(got, c.to)
		}
		sort.Strings(got)
		return got
	}
	want := []string{"alice@test", "bob@test"}

	mm := &recordingMailer{}
	n := NewRunNotifier(as, as, st, mm, slack, "https://app.test")
	n.NotifyRunFailed(ctx, store.Run{ID: "run-1", OwnerID: tid, WorkflowID: "wf-1", Phase: "FAILED"})
	if got := sentTo(mm); !slices.Equal(got, want) {
		t.Fatalf("run failed: emailed %v, want %v", got, want)
	}
	if got := atomic.LoadInt32(slackHits); got != 1 {
		t.Fatalf("run failed: slack hits = %d, want 1", got)
	}

	mm2 := &recordingMailer{}
	NewRunNotifier(as, as, st, mm2, slack, "").NotifyConnectorOffline(ctx,
		store.Connector{ID: "c1", OwnerID: tid, Name: "prod"}, time.Now())
	if got := sentTo(mm2); !slices.Equal(got, want) {
		t.Fatalf("connector offline: emailed %v, want %v", got, want)
	}

	// The settings pane shows the same list, so what it says is who gets mail.
	r := reqAsUser(http.MethodGet, "", alice)
	r.SetPathValue("id", tid)
	w := httptest.NewRecorder()
	s.getNotificationSettings(w, r)
	var v struct {
		OwnerEmails []string `json:"ownerEmails"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != http.StatusOK {
		t.Fatalf("get notifications: %d %s (%v)", w.Code, w.Body, err)
	}
	sort.Strings(v.OwnerEmails)
	if !slices.Equal(v.OwnerEmails, want) {
		t.Fatalf("ownerEmails = %v, want %v", v.OwnerEmails, want)
	}

	// An address in the box replaces the owners rather than joining them.
	_ = as.SetNotificationSettings(ctx, tid, auth.NotificationSettings{NotifyOnFailure: true, NotifyEmail: "ops@test"})
	mm4 := &recordingMailer{}
	NewRunNotifier(as, as, st, mm4, slack, "").NotifyRunFailed(ctx, store.Run{ID: "run-2", OwnerID: tid, WorkflowID: "wf-1"})
	if got := sentTo(mm4); !slices.Equal(got, []string{"ops@test"}) {
		t.Fatalf("override: emailed %v, want [ops@test]", got)
	}
}
