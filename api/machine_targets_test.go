package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A client picks a target from the run targets, so the caller's own machines are
// there with the namespace and instance a run on one names. Nobody else's are.
func TestRunTargetsOfferTheCallersOwnMachines(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	other, _ := f.user(t, "other@test")
	wf := f.workflow(t, uid, "hello")
	mine, _, err := f.store.CreateMachine(uid, uid, "my-laptop")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.CreateMachine(uid, other, "their-laptop"); err != nil {
		t.Fatal(err)
	}
	tok := f.mint(t, sess, scopeRunsWrite)

	w := f.get("/api/v1/workflows/"+wf+"/clusters", tok.Token)
	if w.Code != http.StatusOK {
		t.Fatalf("run targets = %d: %s", w.Code, w.Body.String())
	}
	var view runClustersView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Machines) != 1 {
		t.Fatalf("machines = %+v, want only my-laptop", view.Machines)
	}
	want := runMachineOption{ConnectorID: mine, Name: "my-laptop", Status: view.Machines[0].Status, Namespace: "argo", ArgoInstanceID: "local"}
	if view.Machines[0] != want {
		t.Fatalf("machines = %+v, want only %+v", view.Machines, want)
	}
	for _, c := range view.Clusters {
		if c.ConnectorID == mine {
			t.Fatalf("a machine is in the ranked clusters: %+v", c)
		}
	}
}

// A run from dagweave run is adopted, so the tools that take one have to say where it's listed.
func TestMachineRunToolsSayWhereTheRunIsListed(t *testing.T) {
	share, _ := mcpToolByName("dagweave_share_run")
	if !strings.Contains(share.desc+share.pathArgs[0].desc, "dagweave_list_adopted_runs") {
		t.Errorf("dagweave_share_run doesn't point at dagweave_list_adopted_runs: %q", share.desc)
	}
	adopted, _ := mcpToolByName("dagweave_list_adopted_runs")
	if !strings.Contains(adopted.desc, "dagweave run") {
		t.Errorf("dagweave_list_adopted_runs doesn't say it lists runs from dagweave run: %q", adopted.desc)
	}
	run, _ := mcpToolByName("dagweave_run_workflow")
	for _, want := range []string{"namespace argo", "argoInstanceId local"} {
		if !strings.Contains(run.desc, want) {
			t.Errorf("dagweave_run_workflow doesn't say a machine takes %s", want)
		}
	}
}
