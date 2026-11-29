package api

import (
	"context"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

// The source-read correlators mirror AwaitList/ResolveList: a registered waiter
// receives exactly the result its command_id is resolved with, an unmatched id is
// dropped, and a reply that lands after release is a no-op.

func TestDispatcherAwaitSourceItemsRoundTrip(t *testing.T) {
	d := NewDispatcher()
	ch, release := d.AwaitSourceItems("conn", "cmd-si")
	defer release()

	want := &connectorv1.ListSourceItemsResult{
		Items: []*connectorv1.ListSourceItemsResult_Item{{Id: "1", Preview: map[string]string{"name": "ada"}}},
	}
	d.ResolveSourceItems("conn", "cmd-si", want)

	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("resolved with wrong result: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("AwaitSourceItems channel never received the resolved result")
	}
}

func TestDispatcherResolveSourceItemsWithoutWaiterIsDropped(t *testing.T) {
	d := NewDispatcher()
	// No AwaitSourceItems for this id: resolving must not panic or block.
	d.ResolveSourceItems("conn", "unknown", &connectorv1.ListSourceItemsResult{})
}

func TestDispatcherResolveSourceItemsAfterReleaseIsDropped(t *testing.T) {
	d := NewDispatcher()
	_, release := d.AwaitSourceItems("conn", "cmd-si2")
	release()
	// A reply that lands after the caller timed out and released is a no-op.
	d.ResolveSourceItems("conn", "cmd-si2", &connectorv1.ListSourceItemsResult{})
}

func TestDispatcherAwaitSourceItemRoundTrip(t *testing.T) {
	d := NewDispatcher()
	ch, release := d.AwaitSourceItem("conn", "cmd-gi")
	defer release()

	want := &connectorv1.GetSourceItemResult{ItemJson: []byte(`{"id":"1"}`)}
	d.ResolveSourceItem("conn", "cmd-gi", want)

	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("resolved with wrong result: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("AwaitSourceItem channel never received the resolved result")
	}
}

func TestDispatcherResolveSourceItemWithoutWaiterIsDropped(t *testing.T) {
	d := NewDispatcher()
	d.ResolveSourceItem("conn", "unknown", &connectorv1.GetSourceItemResult{})
}

func TestDispatcherResolveSourceItemAfterReleaseIsDropped(t *testing.T) {
	d := NewDispatcher()
	_, release := d.AwaitSourceItem("conn", "cmd-gi2")
	release()
	d.ResolveSourceItem("conn", "cmd-gi2", &connectorv1.GetSourceItemResult{})
}

// playSourceConnector stands in for a live connector: it polls the dispatcher for
// the enqueued source-read command and answers it with the matching canned result,
// correlated by the command_id dagweave generated. It stops once it has answered
// one command of the requested kind or the deadline passes. Mirrors playConnector.
func playSourceConnector(d *Dispatcher, connectorID string, items *connectorv1.ListSourceItemsResult, item *connectorv1.GetSourceItemResult) {
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, cmd := range d.drain(connectorID) {
				if cmd.GetListSourceItems() != nil && items != nil {
					d.ResolveSourceItems(connectorID, cmd.GetCommandId(), items)
					return
				}
				if cmd.GetGetSourceItem() != nil && item != nil {
					d.ResolveSourceItem(connectorID, cmd.GetCommandId(), item)
					return
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
}

func TestListSourceItemsRoundTripsToConnector(t *testing.T) {
	d := NewDispatcher()
	s := &Server{Dispatcher: d}
	connID := "conn-1"

	playSourceConnector(d, connID, &connectorv1.ListSourceItemsResult{
		Items: []*connectorv1.ListSourceItemsResult_Item{
			{Id: "1", Preview: map[string]string{"name": "ada"}},
			{Id: "2", Preview: map[string]string{"name": "grace"}},
		},
		NextCursor: "page-2",
	}, nil)

	ref := &connectorv1.SourceRef{SourceId: "src-1", SourceType: "postgres"}
	res, err := s.listSourceItems(context.Background(), connID, ref, "")
	if err != nil {
		t.Fatalf("listSourceItems: %v", err)
	}
	if res.GetError() != "" {
		t.Fatalf("unexpected result error: %s", res.GetError())
	}
	if len(res.GetItems()) != 2 || res.GetItems()[0].GetId() != "1" || res.GetItems()[1].GetPreview()["name"] != "grace" {
		t.Fatalf("unexpected items: %+v", res.GetItems())
	}
	if res.GetNextCursor() != "page-2" {
		t.Fatalf("next cursor = %q, want page-2", res.GetNextCursor())
	}
}

func TestGetSourceItemRoundTripsToConnector(t *testing.T) {
	d := NewDispatcher()
	s := &Server{Dispatcher: d}
	connID := "conn-1"

	playSourceConnector(d, connID, nil, &connectorv1.GetSourceItemResult{
		ItemJson: []byte(`{"id":"1","name":"ada"}`),
	})

	ref := &connectorv1.SourceRef{SourceId: "src-1", SourceType: "postgres"}
	res, err := s.getSourceItem(context.Background(), connID, ref, "1")
	if err != nil {
		t.Fatalf("getSourceItem: %v", err)
	}
	if res.GetError() != "" {
		t.Fatalf("unexpected result error: %s", res.GetError())
	}
	if string(res.GetItemJson()) != `{"id":"1","name":"ada"}` {
		t.Fatalf("unexpected item json: %s", res.GetItemJson())
	}
}

// With no connector draining the command (offline), the helper must not hang: it
// returns cleanly once its bounded wait is up. We drive the same bounded-select via
// a short context deadline (the ctx.Done() arm) rather than waiting out the 20s
// timer, exercising the identical no-reply-returns-an-error behaviour.
func TestListSourceItemsNoReplyReturnsCleanly(t *testing.T) {
	d := NewDispatcher()
	s := &Server{Dispatcher: d}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	ref := &connectorv1.SourceRef{SourceId: "src-1", SourceType: "postgres"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := s.listSourceItems(ctx, "offline-conn", ref, ""); err == nil {
			t.Errorf("expected an error when no connector replies, got nil")
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("listSourceItems hung on a no-reply command")
	}
}
