// A command id is unguessable, but it is not an authorisation: a reply may only be
// taken from the connector the command was actually sent to. Both routes are covered,
// the local one and the parked one another replica collects.
package api

import (
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// listReply is the smallest StatusUpdate that counts as an answer to a read.
func listReply(commandID string, res *connectorv1.ListResourcesResult) *connectorv1.StatusUpdate {
	return &connectorv1.StatusUpdate{CommandId: commandID, ListResult: res}
}

func TestResolversRefuseAnotherConnectorsReply(t *testing.T) {
	cases := map[string]func(d *Dispatcher) (taken func() bool, wrong, right func()){
		"list": func(d *Dispatcher) (func() bool, func(), func()) {
			ch, _ := d.AwaitList("conn-a", "cmd")
			res := &connectorv1.ListResourcesResult{}
			return func() bool { return len(ch) > 0 },
				func() { d.ResolveList("conn-b", "cmd", res) },
				func() { d.ResolveList("conn-a", "cmd", res) }
		},
		"apply": func(d *Dispatcher) (func() bool, func(), func()) {
			ch, _ := d.AwaitApply("conn-a", "cmd")
			res := &connectorv1.ApplyResourceResult{}
			return func() bool { return len(ch) > 0 },
				func() { d.ResolveApply("conn-b", "cmd", res) },
				func() { d.ResolveApply("conn-a", "cmd", res) }
		},
		"sourceItems": func(d *Dispatcher) (func() bool, func(), func()) {
			ch, _ := d.AwaitSourceItems("conn-a", "cmd")
			res := &connectorv1.ListSourceItemsResult{}
			return func() bool { return len(ch) > 0 },
				func() { d.ResolveSourceItems("conn-b", "cmd", res) },
				func() { d.ResolveSourceItems("conn-a", "cmd", res) }
		},
		"sourceItem": func(d *Dispatcher) (func() bool, func(), func()) {
			ch, _ := d.AwaitSourceItem("conn-a", "cmd")
			res := &connectorv1.GetSourceItemResult{}
			return func() bool { return len(ch) > 0 },
				func() { d.ResolveSourceItem("conn-b", "cmd", res) },
				func() { d.ResolveSourceItem("conn-a", "cmd", res) }
		},
	}

	for name, setup := range cases {
		taken, wrong, right := setup(NewDispatcher())
		wrong()
		if taken() {
			t.Fatalf("%s: the waiter took a reply from a connector the command never went to", name)
		}
		right()
		if !taken() {
			t.Fatalf("%s: the connector the command went to could not answer it", name)
		}
	}
}

func TestRouteReplyRefusesAnotherConnectorsReply(t *testing.T) {
	d := NewDispatcher()
	ch, release := d.AwaitList("conn-a", "cmd-1")
	defer release()

	if !d.RouteReply("conn-b", listReply("cmd-1", &connectorv1.ListResourcesResult{})) {
		t.Fatal("a reply is still a reply, whoever sent it: it must never patch a run")
	}
	if len(ch) > 0 {
		t.Fatal("the waiter took a reply from a connector the command never went to")
	}

	d.RouteReply("conn-a", listReply("cmd-1", &connectorv1.ListResourcesResult{}))
	if len(ch) == 0 {
		t.Fatal("the connector the command went to could not answer it")
	}
}

// A reply parked for another replica carries its connector, so the collecting replica can check it too.
func TestParkedReplyFromTheWrongConnectorIsNotCollected(t *testing.T) {
	st := store.NewMemory()
	waiting := NewDispatcher()
	waiting.Store = st
	reporting := NewDispatcher()
	reporting.Store = st

	ch, release := waiting.AwaitList("conn-a", "cmd-1")
	defer release()

	// The stream lands on the reporting replica, which has no waiter, so the reply parks.
	reporting.RouteReply("conn-b", listReply("cmd-1", &connectorv1.ListResourcesResult{}))
	waiting.collectReplies()
	if len(ch) > 0 {
		t.Fatal("a parked reply from another connector reached the waiter")
	}

	reporting.RouteReply("conn-a", listReply("cmd-1", &connectorv1.ListResourcesResult{}))
	waiting.collectReplies()
	if len(ch) == 0 {
		t.Fatal("the connector the command went to could not answer it across replicas")
	}
}
