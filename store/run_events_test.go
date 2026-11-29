package store

import (
	"context"
	"testing"
	"time"
)

// Both listeners get it and neither consumes it, which a reply table cannot do.
func TestMemoryRunEventBusBroadcasts(t *testing.T) {
	m := NewMemory()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a, err := m.ListenRunEvents(ctx)
	if err != nil {
		t.Fatalf("ListenRunEvents a: %v", err)
	}
	b, err := m.ListenRunEvents(ctx)
	if err != nil {
		t.Fatalf("ListenRunEvents b: %v", err)
	}

	want := RunEventNotice{RunID: "run-1", WorkflowID: "wf-1", OwnerID: "alice", Origin: "replica-a"}
	if err := m.NotifyRunEvent(want); err != nil {
		t.Fatalf("NotifyRunEvent: %v", err)
	}

	for name, ch := range map[string]<-chan RunEventNotice{"a": a, "b": b} {
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("listener %s got %+v, want %+v", name, got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("listener %s received no notice", name)
		}
	}
}

// A disconnected browser must not leave a channel the publisher keeps filling.
func TestMemoryRunEventBusStopsOnCancel(t *testing.T) {
	m := NewMemory()
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := m.ListenRunEvents(ctx); err != nil {
		t.Fatalf("ListenRunEvents: %v", err)
	}
	cancel()

	deadline := time.Now().Add(5 * time.Second)
	for {
		m.runEventsMu.Lock()
		n := len(m.runEventListeners)
		m.runEventsMu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("cancelled listener still registered (%d listeners)", n)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
