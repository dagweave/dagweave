// A laptop between runs is not an outage, and a connector that stops without a
// word still is. These go through the real enrolment and heartbeat RPCs, the
// reaper and the notifier, with only the mailer faked.
package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

type quietConnector struct {
	t        *testing.T
	st       *store.Memory
	srv      *Server
	id       string
	priv     ed25519.PrivateKey
	client   connectorv1connect.ConnectorServiceClient
	notifier ConnectorOfflineNotifier
	mail     *recordingMailer
}

func newQuietConnector(t *testing.T) *quietConnector {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemory()
	as := auth.NewMemoryStore()
	if err := as.CreateTeam(ctx, auth.Team{ID: store.GlobalOwner, Name: "t"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	// No settings at all, so the owner's own address gets it, which is how the first one arrived.
	if err := as.CreateUser(ctx, auth.User{ID: store.GlobalOwner, Email: "owner@test"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	httpSrv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, dispatcher, nil)))
	t.Cleanup(httpSrv.Close)

	// Enrolled through the RPC, as dagweave connect and a helm install both do, with no heartbeat yet.
	_, token, err := st.CreateConnector(store.GlobalOwner, "c")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := connectorv1connect.NewEnrollmentServiceClient(http.DefaultClient, httpSrv.URL).Enroll(ctx, enrollReq(token, pub))
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	mail := &recordingMailer{}
	return &quietConnector{
		t: t, st: st, srv: s, id: enrolled.Msg.GetConnectorId(), priv: priv,
		client:   connectorv1connect.NewConnectorServiceClient(http.DefaultClient, httpSrv.URL),
		notifier: NewRunNotifier(as, as, st, mail, nil, "https://app.test"),
		mail:     mail,
	}
}

func (q *quietConnector) beat(disconnecting bool) {
	q.t.Helper()
	q.beatIn("", disconnecting)
}

func (q *quietConnector) beatIn(session string, disconnecting bool) {
	q.t.Helper()
	req := connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorId:      q.id,
		ConnectorVersion: "v0.1.0",
		ServedInstances:  []*connectorv1.ServedInstance{{ArgoInstanceId: "local", Namespace: "argo", Healthy: true}},
		Disconnecting:    disconnecting,
		SessionId:        session,
	})
	req.Header().Set("Authorization", bearerFor(q.t, q.priv, q.id))
	if _, err := q.client.Heartbeat(context.Background(), req); err != nil {
		q.t.Fatalf("Heartbeat: %v", err)
	}
}

// sweepLater runs the reaper as if the threshold had passed since the last beat.
func (q *quietConnector) sweepLater() {
	q.t.Helper()
	r := q.srv.NewConnectorReaper(time.Minute)
	r.Notifier = q.notifier
	// The memory store stamps last_seen_at off the real clock, so the sweep moves instead.
	r.Now = func() time.Time { return time.Now().Add(connectorOfflineThreshold + time.Minute) }
	r.tick(context.Background())
}

func (q *quietConnector) readsAs() string {
	q.t.Helper()
	c, err := q.st.GetConnectorByID(q.id)
	if err != nil {
		q.t.Fatalf("GetConnectorByID: %v", err)
	}
	return connectorStatus(c, time.Now())
}

func TestALocalRunThatEndsCleanlySendsNoOfflineMail(t *testing.T) {
	q := newQuietConnector(t)
	q.beat(false)
	q.beat(true)

	// Gone is still gone: the badge and dispatch both have to see it that way straight away.
	if got := q.readsAs(); got != store.ConnectorStatusOffline {
		t.Errorf("a connector that just said goodbye reads %q, want offline", got)
	}
	q.sweepLater()
	if n := q.mail.count(); n != 0 {
		t.Fatalf("a connector that said it was stopping got %d offline emails, want 0: %+v", n, q.mail.calls)
	}
}

func TestAClusterConnectorThatGoesSilentIsStillMailed(t *testing.T) {
	q := newQuietConnector(t)
	q.beat(false)
	q.sweepLater()
	if n := q.mail.count(); n != 1 {
		t.Fatalf("a connector that stopped heart-beating got %d offline emails, want 1", n)
	}
	if to := q.mail.calls[0].to; to != "owner@test" {
		t.Errorf("the offline email went to %q, want owner@test", to)
	}
}

// dagweave connect enrols, says goodbye and exits, so nothing should be mailed before its first run.
func TestAFreshLocalEnrolmentIsNotMailed(t *testing.T) {
	q := newQuietConnector(t)
	q.beat(true)
	q.sweepLater()
	if n := q.mail.count(); n != 0 {
		t.Fatalf("a machine that enrolled and said it was stopping got %d offline emails, want 0: %+v", n, q.mail.calls)
	}
}

// A cluster connector never says goodbye, so one that enrols and goes quiet died on startup and must still be mailed.
func TestAFreshClusterEnrolmentThatGoesQuietIsStillMailed(t *testing.T) {
	q := newQuietConnector(t)
	q.sweepLater()
	if n := q.mail.count(); n != 1 {
		t.Fatalf("a connector that enrolled and never heart-beat got %d offline emails, want 1", n)
	}
}

// A beat still in flight when Local closes can reach dagweave after the goodbye. It names the goodbye's session, so it must not bring the machine back online.
func TestABeatThatLandsAfterItsOwnGoodbyeIsIgnored(t *testing.T) {
	q := newQuietConnector(t)
	q.beatIn("run-1", false)
	q.beatIn("run-1", true)
	q.beatIn("run-1", false)

	if got := q.readsAs(); got != store.ConnectorStatusOffline {
		t.Errorf("a machine whose late beat landed after its goodbye reads %q, want offline", got)
	}
	q.sweepLater()
	if n := q.mail.count(); n != 0 {
		t.Fatalf("a beat that landed after its own goodbye brought %d offline emails, want 0", n)
	}
}

// Only the goodbye's own session is outranked: the next run's beats still count, and its silence still mails.
func TestANewRunAfterAGoodbyeIsStillMailedWhenItGoesQuiet(t *testing.T) {
	q := newQuietConnector(t)
	q.beatIn("run-1", true)
	q.beatIn("run-2", false)
	q.sweepLater()
	if n := q.mail.count(); n != 1 {
		t.Fatalf("a new run that stopped heart-beating after an earlier goodbye got %d offline emails, want 1", n)
	}
}

// One clean run does not buy silence for the next: a run that dies partway never says goodbye.
func TestALocalRunThatDiesAfterACleanOneIsStillMailed(t *testing.T) {
	q := newQuietConnector(t)
	q.beat(false)
	q.beat(true)
	q.beat(false)
	q.sweepLater()
	if n := q.mail.count(); n != 1 {
		t.Fatalf("a run that stopped heart-beating after a clean one got %d offline emails, want 1", n)
	}
}

// Two runs on one machine beat as one connector. The first run's goodbye must not hide the second run dying after it.
func TestASecondRunThatDiesAfterTheFirstSaysGoodbyeIsStillMailed(t *testing.T) {
	q := newQuietConnector(t)
	q.beatIn("run-a", false)
	q.beatIn("run-b", false)
	q.beatIn("run-a", true)
	q.sweepLater()
	if n := q.mail.count(); n != 1 {
		t.Fatalf("run-b stopped heart-beating after run-a said goodbye and got %d offline emails, want 1", n)
	}
}

// Both runs ending cleanly is still a machine between runs, and nobody is mailed.
func TestTwoRunsThatBothSayGoodbyeAreNotMailed(t *testing.T) {
	q := newQuietConnector(t)
	q.beatIn("run-a", false)
	q.beatIn("run-b", false)
	q.beatIn("run-a", true)
	q.beatIn("run-b", true)
	q.sweepLater()
	if n := q.mail.count(); n != 0 {
		t.Fatalf("two runs that both said goodbye got %d offline emails, want 0", n)
	}
}

// A beat from the first run that lands after its goodbye must not count as a run still going when the second one ends.
func TestALateBeatFromTheFirstRunDoesNotOutliveTheSecondRunsGoodbye(t *testing.T) {
	q := newQuietConnector(t)
	q.beatIn("run-a", false)
	q.beatIn("run-b", false)
	q.beatIn("run-a", true)
	q.beatIn("run-b", false)
	q.beatIn("run-a", false)
	q.beatIn("run-b", true)
	q.sweepLater()
	if n := q.mail.count(); n != 0 {
		t.Fatalf("run-a's late beat kept the machine online past run-b's goodbye: %d offline emails, want 0", n)
	}
}

// The reaper's email covers every run that went quiet, so the next clean run is not mailed for the same one again.
func TestTheRunThatDiedIsMailedOnce(t *testing.T) {
	q := newQuietConnector(t)
	q.beatIn("run-a", false)
	q.beatIn("run-b", false)
	q.beatIn("run-a", true)
	q.sweepLater()
	if n := q.mail.count(); n != 1 {
		t.Fatalf("run-b stopped heart-beating after run-a said goodbye and got %d offline emails, want 1", n)
	}
	q.beatIn("run-c", false)
	q.beatIn("run-c", true)
	q.sweepLater()
	if n := q.mail.count(); n != 1 {
		t.Fatalf("a clean run after run-b's email brought the total to %d, want 1", n)
	}
}
