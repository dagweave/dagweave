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

// A Workflow created by a step of another Workflow reports its owner's uid, which
// is how the run viewer links parent and child.
func TestReportStatusLinksAChildToTheRunOfItsOwningWorkflow(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, dispatcher, nil)))
	defer srv.Close()

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)
	report := func(uid, name, parent string) {
		t.Helper()
		rs := client.ReportStatus(ctx)
		rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
		if err := rs.Send(&connectorv1.StatusUpdate{
			WorkflowRef:       &connectorv1.WorkflowRef{Uid: uid, Name: name, Namespace: "argo", ArgoInstanceId: "local"},
			Phase:             connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
			ParentWorkflowUid: parent,
		}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := rs.CloseAndReceive(); err != nil {
			t.Fatalf("CloseAndReceive: %v", err)
		}
	}
	report("uid-parent", "fan-out", "")
	report("uid-a", "fan-out-a", "uid-parent")
	report("uid-b", "fan-out-b", "uid-parent")
	report("uid-lone", "lone", "uid-nobody")

	runs, err := st.ListAdoptedRuns(store.GlobalOwner, "", []string{connID}, 0, 0, store.RunFilter{})
	if err != nil {
		t.Fatalf("ListAdoptedRuns: %v", err)
	}
	byName := map[string]store.Run{}
	for _, r := range runs {
		byName[r.ArgoName] = r
	}
	parent := byName["fan-out"].ID
	if parent == "" {
		t.Fatalf("no parent run among %d adopted runs", len(runs))
	}
	for _, child := range []string{"fan-out-a", "fan-out-b"} {
		if got := byName[child].ParentRunID; got != parent {
			t.Errorf("%s parent = %q, want the fan-out run %q", child, got, parent)
		}
	}
	if got := byName["lone"].ParentRunID; got != "" {
		t.Errorf("a run whose owner dagweave never saw got parent %q", got)
	}
	kids, err := st.ListChildRuns(store.GlobalOwner, "", parent)
	if err != nil || len(kids) != 2 {
		t.Fatalf("children of the fan-out run = %d (%v), want 2", len(kids), err)
	}
}
