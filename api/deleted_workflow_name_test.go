package api

import (
	"context"
	"errors"
	"testing"

	"github.com/dagweave/dagweave/store"
)

type noDeletedNames struct{ store.Store }

func (noDeletedNames) DeletedWorkflowNames(context.Context, string) (map[string]string, error) {
	return nil, errors.New("down")
}

// A deleted workflow's runs still say what it was called, apart from workflowName,
// which stays empty because the web app reads it as the workflow existing.
func TestADeletedWorkflowsNameIsShown(t *testing.T) {
	h := newQueueHarness(t, 5)
	id, err := h.store.CreateRun(store.Run{OwnerID: store.GlobalOwner, WorkflowID: h.wfID, Phase: "SUCCEEDED"})
	if err != nil {
		t.Fatal(err)
	}
	// A run of a schedule dagweave deployed, which the cluster started.
	if _, err := h.store.CreateRun(store.Run{OwnerID: store.GlobalOwner, WorkflowID: h.wfID, ConnectorID: h.connID, Adopted: true, Phase: "SUCCEEDED"}); err != nil {
		t.Fatal(err)
	}
	var live []runSummary
	getJSON(t, h.http.URL+"/api/runs", &live)
	if len(live) != 1 || live[0].WorkflowName != "hello-world" || live[0].DeletedWorkflowName != "" {
		t.Fatalf("live row = %+v", live)
	}
	if err := h.store.Delete(h.wfID, store.GlobalOwner); err != nil {
		t.Fatal(err)
	}

	check := func(want string) {
		t.Helper()
		var list []runSummary
		getJSON(t, h.http.URL+"/api/runs", &list)
		var adopted []runSummary
		getJSON(t, h.http.URL+"/api/runs/adopted", &adopted)
		var tree struct {
			Runs []runSummary `json:"runs"`
		}
		getJSON(t, h.http.URL+"/api/runs/"+id+"/tree", &tree)
		var detail runDetail
		getJSON(t, h.http.URL+"/api/runs/"+id, &detail)
		var health workflowsHealthResponse
		getJSON(t, h.http.URL+"/api/metrics/workflows", &health)
		if len(list) != 1 || len(adopted) != 1 || len(tree.Runs) != 1 || len(health.Workflows) != 1 {
			t.Fatalf("list %+v adopted %+v tree %+v health %+v", list, adopted, tree.Runs, health.Workflows)
		}
		for where, got := range map[string][2]string{
			"list":    {list[0].WorkflowName, list[0].DeletedWorkflowName},
			"adopted": {adopted[0].WorkflowName, adopted[0].DeletedWorkflowName},
			"tree":    {tree.Runs[0].WorkflowName, tree.Runs[0].DeletedWorkflowName},
			"detail":  {detail.WorkflowName, detail.DeletedWorkflowName},
			"health":  {health.Workflows[0].WorkflowName, health.Workflows[0].DeletedWorkflowName},
		} {
			if got != [2]string{"", want} {
				t.Errorf("%s: names = %q, want an empty workflowName and %q", where, got, want)
			}
		}
	}
	check("hello-world")
	h.srv.Store = noDeletedNames{h.store}
	check("")
}
