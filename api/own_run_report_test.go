package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/store"
)

// A connector can report a Workflow Dagweave submitted before it has tied it to the command that did: its watch
// beats the dispatch report, it restarted, or a second install watches the same cluster. None of those is a new run.
func TestReportStatusNeverAdoptsADispatchedRun(t *testing.T) {
	const runID = "7cb4aefb701937966e4100d6e56e5064"
	const name = "hello-" + runID
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	conn, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	other, otherPriv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	if _, err := st.CreateRun(store.Run{ID: runID, OwnerID: store.GlobalOwner, ConnectorID: conn,
		CommandID: "cmd-1", ArgoNamespace: "argo", Phase: "PENDING"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, dispatcher, nil)))
	defer srv.Close()
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)

	send := func(authHeader, command, uid, namespace string, phase connectorv1.WorkflowPhase) {
		t.Helper()
		rs := client.ReportStatus(context.Background())
		rs.RequestHeader().Set("Authorization", authHeader)
		if err := rs.Send(&connectorv1.StatusUpdate{CommandId: command, Phase: phase,
			WorkflowRef: &connectorv1.WorkflowRef{Uid: uid, Name: name, Namespace: namespace}}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := rs.CloseAndReceive(); err != nil {
			t.Fatalf("CloseAndReceive: %v", err)
		}
	}
	adopted := func() int {
		t.Helper()
		runs, err := st.ListAdoptedRuns(store.GlobalOwner, "", []string{conn, other}, 0, 0, store.RunFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return len(runs)
	}
	running, done := connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING, connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED

	// The other install first, before the run has a uid.
	send(bearerFor(t, otherPriv, other), "", "uid-1", "argo", running)
	// A copy of the name in another namespace, while the run has no uid to tell them apart.
	send(bearerFor(t, priv, conn), "", "uid-0", "elsewhere", running)
	if n := adopted(); n != 1 {
		t.Fatalf("adopted copies = %d, want 1", n)
	}
	// The watch beats the dispatch report.
	send(bearerFor(t, priv, conn), "", "uid-1", "argo", running)
	if n := adopted(); n != 1 {
		t.Fatalf("adopted runs = %d, want only the copy", n)
	}
	got, err := st.GetRun(runID, store.GlobalOwner)
	if err != nil || got.ArgoUID != "uid-1" || got.Phase != "RUNNING" {
		t.Fatalf("own run = %+v, %v; want uid-1 RUNNING", got, err)
	}
	// Restarted connector, and the other install again once the uid is known.
	send(bearerFor(t, priv, conn), "", "uid-1", "argo", done)
	send(bearerFor(t, otherPriv, other), "", "uid-1", "argo", done)
	if n := adopted(); n != 1 {
		t.Fatalf("adopted runs = %d, want only the copy", n)
	}

	// A different Workflow that only copies the name (the YAML submitted again, or elsewhere) is not ours.
	send(bearerFor(t, otherPriv, other), "", "uid-2", "argo", done)
	send(bearerFor(t, priv, conn), "", "uid-3", "argo", done)
	send(bearerFor(t, priv, conn), "", "uid-4", "elsewhere", done)
	if n := adopted(); n != 4 {
		t.Fatalf("adopted copies = %d, want 4", n)
	}
}
