package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A step's image and command come out of the workflow, so only a caller who may read the workflow gets them.
func TestAfterApprovalStepsNeedWorkflowRead(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id, err := f.store.CreateRun(store.Run{OwnerID: uid, WorkflowID: "wf-1", ConnectorID: "c1", Phase: "RUNNING",
		AwaitingStep: "approve", Params: json.RawMessage(`{"env":"prod","api_token":"s3cret"}`), Manifest: `
metadata:
  annotations: {workflows.argoproj.io/description: Ships the build to production.}
spec:
  arguments:
    parameters:
    - {name: env, value: staging}
    - {name: tag, value: v7}
    - {name: api_token, value: unset}
  templates:
  - name: main
    dag:
      tasks:
      - {name: approve, template: gate}
      - {name: deploy, depends: approve, template: deploy}
  - name: deploy
    container: {image: "alpine:3.20", command: [sh, -c], args: ["./ship.sh {{workflow.parameters.env}} {{workflow.parameters.tag}} {{workflow.parameters.gone}} {{workflow.parameters.api_token}}"]}
`})
	if err != nil {
		t.Fatal(err)
	}
	detail := func(path, token string) runDetail {
		t.Helper()
		w := f.session(path, sess)
		if token != "" {
			w = f.get(path, token)
		}
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", path, w.Code, w.Body.String())
		}
		var d runDetail
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	const command = "./ship.sh prod v7 {{workflow.parameters.gone}} {{workflow.parameters.api_token}}"
	check := func(who string, d runDetail, image, command string) {
		t.Helper()
		if want := map[bool]string{true: "Ships the build to production."}[image != ""]; d.WorkflowDescription != want {
			t.Fatalf("%s: workflowDescription = %q, want %q", who, d.WorkflowDescription, want)
		}
		if len(d.AfterApproval) != 1 || d.AfterApproval[0] != "deploy" {
			t.Fatalf("%s: afterApproval = %v", who, d.AfterApproval)
		}
		if len(d.AfterApprovalSteps) != 1 || d.AfterApprovalSteps[0].Name != "deploy" ||
			d.AfterApprovalSteps[0].Image != image || d.AfterApprovalSteps[0].Command != command {
			t.Fatalf("%s: afterApprovalSteps = %+v, want image %q command %q", who, d.AfterApprovalSteps, image, command)
		}
	}
	check("session", detail("/api/runs/"+id, ""), "alpine:3.20", command)
	check("runs:read only", detail("/api/v1/runs/"+id, f.mint(t, sess, scopeRunsRead).Token), "", "")
	check("with workflows:read", detail("/api/v1/runs/"+id, f.mint(t, sess, scopeRunsRead, scopeWorkflowsRead).Token), "alpine:3.20", command)
}

func TestRunDetailNamesPlannedStepsWhileLive(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	for phase, want := range map[string]int{"RUNNING": 2, "SUCCEEDED": 0} {
		id, err := f.store.CreateRun(store.Run{OwnerID: uid, WorkflowID: "wf-1", ConnectorID: "c1", Phase: phase, Manifest: `
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - {name: build, template: job}
    - - {name: deploy, template: job}
  - {name: job, container: {image: alpine}}
`})
		if err != nil {
			t.Fatal(err)
		}
		var d runDetail
		if err := json.Unmarshal(f.session("/api/runs/"+id, sess).Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		if len(d.PlannedSteps) != want || d.StepsOpen {
			t.Fatalf("%s: plannedSteps = %+v, stepsOpen = %v", phase, d.PlannedSteps, d.StepsOpen)
		}
	}
}
