// The GC sweep's half of the black-hole socket. The same stream that swallows an
// apply swallows a DeleteResource, and the sweep is the only thing that ever looks
// at the object again: drop the install record on that silence and the
// WorkflowTemplate stays on the cluster with nothing left pointing at it. Every
// test here attaches a real Commands stream nobody reads, because the delivery is
// what would otherwise drop the record.
package api

import (
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// newDeleteAckFixture is newDeployFixture with the connector heartbeating the target the
// backing template is recorded installed on, which is what gcInstalledTemplates
// needs to route a delete anywhere.
func newDeleteAckFixture(t *testing.T) *deployFixture {
	t.Helper()
	f := newDeployFixture(t)
	if err := f.st.TouchHeartbeat(f.connID, "v1", []store.ServedInstance{
		{ArgoInstanceID: "argo-inst", Namespace: "argo-ns", Healthy: true},
	}, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	if err := f.st.RecordTemplateInstall(store.GlobalOwner, "argo-inst", "argo-ns", f.name, "hash1", false); err != nil {
		t.Fatalf("RecordTemplateInstall: %v", err)
	}
	return f
}

// sweep runs the GC pass a workflow save runs, for the fixture's owner.
func (f *deployFixture) sweep(t *testing.T) {
	t.Helper()
	if err := f.s.gcInstalledTemplates(store.GlobalOwner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}
}

// A reachable connector took the delete and said nothing back, which is
// indistinguishable from having swallowed it, so the record must stay: it is the
// only thing that names the object, and a sweep is the only thing that looks.
func TestASilentConnectorKeepsTheInstallRecord(t *testing.T) {
	shortenApplyAckTimeout(t)
	f := newDeleteAckFixture(t)
	defer f.attachDeafConnector(t)()

	f.sweep(t)

	waitFor(t, "the delete to be taken off the queue as delivered", func() bool { return f.queueLen(t) == 0 })
	if rows := f.installRows(t); len(rows) != 1 {
		t.Fatalf("the connector never acked the delete and dagweave dropped the install record for %s on argo-inst/argo-ns anyway; the WorkflowTemplate is still on the cluster and no later sweep can see it", f.name)
	}
}

// The next sweep has to actually ask again. A record that survives and is never
// revisited leaks the same object.
func TestTheSweepAfterASilentDeleteAsksAgain(t *testing.T) {
	shortenApplyAckTimeout(t)
	f := newDeleteAckFixture(t)

	detach := f.attachDeafConnector(t)
	f.sweep(t)
	detach()

	// The connector is back and answering, on a stream that is not a black hole.
	f.d.Subscribe(f.connID)
	deleted := playDeletingConnector(f.d, f.connID)

	f.sweep(t)

	select {
	case <-deleted:
	default:
		t.Fatalf("the second sweep asked the connector for nothing: the record dropped on the swallowed delete was the only thing naming %s, so the object outlives every sweep that follows", f.name)
	}
	if rows := f.installRows(t); len(rows) != 0 {
		t.Fatalf("%d install records after a delete the connector confirmed, want 0: a kept record has to be reclaimable once somebody answers", len(rows))
	}
}

// playDeletingConnector answers one DeleteResource with a success ack and reports
// on the returned channel that it was asked at all, which is the part the sweep's
// own return value cannot say.
func playDeletingConnector(d *Dispatcher, connectorID string) <-chan string {
	deleted := make(chan string, 1)
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, cmd := range d.drain(connectorID) {
				if cmd.GetDeleteResource() == nil {
					continue
				}
				deleted <- cmd.GetCommandId()
				d.ResolveApply(connectorID, cmd.GetCommandId(), &connectorv1.ApplyResourceResult{Ok: true, Kind: "WorkflowTemplate", Action: "deleted"})
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	return deleted
}

// The optimistic drop still applies when nobody was in a position to answer: the
// delete is durably queued for the reconnect, so the record goes.
func TestAConnectorNobodyCanReachStillDropsTheInstallRecord(t *testing.T) {
	f := newDeleteAckFixture(t)

	f.sweep(t)

	if rows := f.installRows(t); len(rows) != 0 {
		t.Fatalf("%d install records after a sweep against an unreachable connector, want 0: nobody was asked, and that has always been dropped optimistically", len(rows))
	}
	if n := f.queueLen(t); n != 1 {
		t.Fatalf("%d commands on the queue, want the delete waiting for the connector to reconnect", n)
	}
}
