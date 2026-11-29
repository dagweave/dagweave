package api

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/dagweave/dagweave/store"
)

// The connector's one stream lands on replica B. Both replicas, sharing only the
// store, must report that same session, and the same end of it.
func TestTwoReplicasReportTheSameConnectorSession(t *testing.T) {
	st := store.NewMemory()
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	a := newAPIInstance(t, st)
	b := newAPIInstance(t, st)
	a.health.holder, b.health.holder = "replica-a", "replica-b"
	clock := &fakeClock{t: time.Date(2026, 10, 18, 9, 0, 0, 0, time.UTC)}
	a.health.now, b.health.now = clock.now, clock.now

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	openCommands(t, ctx, b, connID, mintAssertion(t, priv, connID, time.Now().Add(time.Minute)))

	// Twenty minutes on, with the holder's flush loop having stamped its stream on the way.
	clock.t = clock.t.Add(20 * time.Minute)
	if err := b.health.flush(); err != nil {
		t.Fatal(err)
	}
	fromA := snapshotOf(t, a.health, connID)
	fromB := snapshotOf(t, b.health, connID)
	if !reflect.DeepEqual(fromA, fromB) {
		t.Fatalf("replicas disagree:\n A: %+v\n B: %+v", fromA, fromB)
	}
	if !fromA.StreamOpen || fromA.SessionSeconds != 20*60 || fromA.Opens1h != 1 {
		t.Fatalf("session = %+v, want one stream open for 20 minutes", fromA)
	}

	// The stream ends on B; A must read the ending too.
	cancel()
	waitFor(t, "replica A to read the stream end", func() bool {
		return snapshotOf(t, a.health, connID).StreamEnds["client_gone"] == 1
	})
	fromA, fromB = snapshotOf(t, a.health, connID), snapshotOf(t, b.health, connID)
	if !reflect.DeepEqual(fromA, fromB) || fromA.StreamOpen {
		t.Fatalf("after the end:\n A: %+v\n B: %+v", fromA, fromB)
	}
}

// A replica that dies stops stamping its streams, so the other stops counting them.
func TestAStreamOnADeadReplicaStopsCountingAsOpen(t *testing.T) {
	st := store.NewMemory()
	clock := &fakeClock{t: time.Date(2026, 10, 18, 9, 0, 0, 0, time.UTC)}
	a, b := newSharedConnectorHealth(st, "a"), newSharedConnectorHealth(st, "b")
	a.now, b.now = clock.now, clock.now

	a.streamOpened("c1")
	if !snapshotOf(t, b, "c1").StreamOpen {
		t.Fatal("B does not see A's fresh stream")
	}
	clock.t = clock.t.Add(store.ConnectorStreamLive + time.Second)
	if snapshotOf(t, b, "c1").StreamOpen {
		t.Fatal("B still counts a stream A stopped stamping")
	}
}

// Both replicas run the watcher and see the same problem, but it is mailed once.
func TestTwoWatchersMailAnAlertOnce(t *testing.T) {
	st := store.NewMemory()
	clock := &fakeClock{t: time.Date(2026, 10, 18, 9, 0, 0, 0, time.UTC)}
	a, b := newSharedConnectorHealth(st, "a"), newSharedConnectorHealth(st, "b")
	a.now, b.now = clock.now, clock.now
	for i := 0; i < 8; i++ {
		end := a.streamOpened("c1")
		clock.t = clock.t.Add(time.Minute)
		end(context.Background(), nil)
	}
	var subjects []string
	send := func(_ context.Context, subj, _ string) error { subjects = append(subjects, subj); return nil }
	wa := &ConnectorHealthWatcher{Health: a, Send: send}
	wb := &ConnectorHealthWatcher{Health: b, Send: send}
	wa.tick(context.Background())
	wb.tick(context.Background())
	wa.tick(context.Background())
	if len(subjects) != 1 || !strings.Contains(subjects[0], "c1") {
		t.Fatalf("subjects = %v, want one mail naming c1", subjects)
	}
}

// A mail that failed to send must not use up the alert.
func TestAFailedAlertMailIsClaimableAgain(t *testing.T) {
	st := store.NewMemory()
	clock := &fakeClock{t: time.Date(2026, 10, 18, 9, 0, 0, 0, time.UTC)}
	a, b := newSharedConnectorHealth(st, "a"), newSharedConnectorHealth(st, "b")
	a.now, b.now = clock.now, clock.now
	for i := 0; i < 8; i++ {
		end := a.streamOpened("c1")
		clock.t = clock.t.Add(time.Minute)
		end(context.Background(), connect.NewError(connect.CodeUnavailable, errors.New("x")))
	}
	(&ConnectorHealthWatcher{Health: a, Send: func(context.Context, string, string) error { return errors.New("smtp down") }}).tick(context.Background())
	var sent int
	(&ConnectorHealthWatcher{Health: b, Send: func(context.Context, string, string) error { sent++; return nil }}).tick(context.Background())
	if sent != 1 {
		t.Fatalf("mails after a failed first send = %d, want 1", sent)
	}
}

func snapshotOf(t *testing.T, h *ConnectorHealth, id string) ConnectorHealthSnapshot {
	t.Helper()
	all, err := h.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.ConnectorID == id {
			return s
		}
	}
	t.Fatalf("no snapshot for %s", id)
	return ConnectorHealthSnapshot{}
}
