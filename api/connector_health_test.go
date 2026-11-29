package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestHealth() (*ConnectorHealth, *fakeClock) {
	c := &fakeClock{t: time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)}
	h := newConnectorHealth()
	h.now = c.now
	return h, c
}

func snapOf(t *testing.T, h *ConnectorHealth) ConnectorHealthSnapshot {
	t.Helper()
	s, err := h.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 1 {
		t.Fatalf("snapshots = %d, want 1", len(s))
	}
	return s[0]
}

// A healthy connector: one stream held for 20 minutes and a heartbeat every 30s.
func TestHealthyConnectorPassesTheGate(t *testing.T) {
	h, c := newTestHealth()
	h.streamOpened("c1")
	for i := 0; i < 40; i++ {
		c.t = c.t.Add(30 * time.Second)
		h.call("c1", false)
	}
	s := snapOf(t, h)
	if ok, why := s.GateVerdict(); !ok {
		t.Fatalf("gate refused a healthy connector: %s (%+v)", why, s)
	}
	if len(s.problems()) != 0 {
		t.Fatalf("healthy connector has problems: %v", s.problems())
	}
}

// A flapping connector: a stream cut every 51s.
func TestReconnectLoopAlertsAndFailsTheGate(t *testing.T) {
	h, c := newTestHealth()
	for i := 0; i < 20; i++ {
		end := h.streamOpened("c1")
		c.t = c.t.Add(51 * time.Second)
		end(context.Background(), connect.NewError(connect.CodeUnavailable, errors.New("504")))
	}
	s := snapOf(t, h)
	p := s.problems()
	if p["reconnects"] == "" || p["loop"] == "" {
		t.Fatalf("problems = %v, want reconnects and loop", p)
	}
	if ok, _ := s.GateVerdict(); ok {
		t.Fatal("gate passed a connector that reconnects every 51s")
	}
	if s.StreamEnds["unavailable"] != 20 || s.Errors1h != 20 {
		t.Fatalf("ends = %v errors = %d", s.StreamEnds, s.Errors1h)
	}
}

func TestShortSessionRunResetsOnALongOne(t *testing.T) {
	h, c := newTestHealth()
	for i := 0; i < 2; i++ {
		end := h.streamOpened("c1")
		c.t = c.t.Add(30 * time.Second)
		end(context.Background(), nil)
	}
	end := h.streamOpened("c1")
	c.t = c.t.Add(10 * time.Minute)
	end(context.Background(), connect.NewError(connect.CodeUnavailable, errors.New("x")))
	if got := snapOf(t, h).ShortSessionsInRow; got != 0 {
		t.Fatalf("short run = %d, want 0 after a long session", got)
	}
}

func TestChattyIdleConnectorAlerts(t *testing.T) {
	h, c := newTestHealth()
	h.streamOpened("c1")
	for i := 0; i < 20*10; i++ {
		c.t = c.t.Add(6 * time.Second)
		h.call("c1", false)
	}
	s := snapOf(t, h)
	if s.problems()["calls"] == "" {
		t.Fatalf("10 calls a minute not flagged: %+v", s)
	}
	if ok, _ := s.GateVerdict(); ok {
		t.Fatal("gate passed 10 idle calls a minute")
	}
}

func TestWatcherMailsOnceUntilCooldown(t *testing.T) {
	h, c := newTestHealth()
	for i := 0; i < 8; i++ {
		end := h.streamOpened("c1")
		c.t = c.t.Add(time.Minute)
		end(context.Background(), nil)
	}
	var subjects []string
	w := &ConnectorHealthWatcher{Health: h, Send: func(_ context.Context, subj, _ string) error {
		subjects = append(subjects, subj)
		return nil
	}}
	w.tick(context.Background())
	w.tick(context.Background())
	if len(subjects) != 1 || !strings.Contains(subjects[0], "c1") {
		t.Fatalf("subjects = %v, want one mail naming c1", subjects)
	}
	c.t = c.t.Add(alertCooldown + time.Minute)
	for i := 0; i < 8; i++ {
		end := h.streamOpened("c1")
		c.t = c.t.Add(time.Minute)
		end(context.Background(), nil)
	}
	w.tick(context.Background())
	if len(subjects) != 2 {
		t.Fatalf("after the cooldown subjects = %v, want a second mail", subjects)
	}
}

func TestTestAlertSaysItIsATest(t *testing.T) {
	var subject string
	s := &Server{ConnectorAlert: func(_ context.Context, subj, _ string) error { subject = subj; return nil }}
	rec := httptest.NewRecorder()
	s.adminConnectorTestAlert(rec, httptest.NewRequest("POST", "/api/admin/health/connectors/test-alert", nil))
	if rec.Code != 200 || !strings.HasPrefix(subject, "TEST:") {
		t.Fatalf("code %d subject %q", rec.Code, subject)
	}
	rec = httptest.NewRecorder()
	(&Server{}).adminConnectorTestAlert(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != 503 {
		t.Fatalf("no sender code = %d, want 503", rec.Code)
	}
}
