package compiler

import (
	"slices"
	"strings"
	"testing"
)

func TestStepsAfter(t *testing.T) {
	manifest := `
spec:
  templates:
  - name: main
    dag:
      tasks:
      - {name: build}
      - {name: approve, depends: build}
      - {name: deploy, depends: approve.Succeeded}
      - {name: notify, dependencies: [deploy]}
      - {name: lint, depends: build}
`
	if got := StepsAfter(manifest, []string{"approve"}); !slices.Equal(got, []string{"deploy", "notify"}) {
		t.Fatalf("got %v", got)
	}
	if got := StepsAfter("", []string{"approve"}); got != nil {
		t.Fatalf("got %v", got)
	}
}

func TestStepDetails(t *testing.T) {
	manifest := `
spec:
  templates:
  - name: main
    dag:
      tasks:
      - {name: build, template: build}
      - {name: deploy, template: deploy}
      - {name: notify, template: notify}
      - {name: elsewhere, templateRef: {name: x, template: y}}
  - name: build
    script:
      image: golang:1
      command: [sh]
      source: |

        go build ./...
        go test ./...
  - name: deploy
    container:
      image: alpine:3.20
      command: [sh, -c]
      args: ["kubectl apply -f k8s/\necho done"]
  - name: notify
    container:
      image: curlimages/curl
      command: [curl]
      args: [-X, POST]
`
	got := StepDetails(manifest, []string{"deploy", "build", "notify", "elsewhere"}, nil)
	want := []Step{
		{Name: "deploy", Image: "alpine:3.20", Command: "kubectl apply -f k8s/"},
		{Name: "build", Image: "golang:1", Command: "go build ./..."},
		{Name: "notify", Image: "curlimages/curl", Command: "curl -X POST"},
		{Name: "elsewhere"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestPlannedSteps(t *testing.T) {
	const dag = `
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - {name: publish, depends: "approve.Succeeded", template: job}
      - {name: approve, depends: build, template: gate}
      - {name: build, template: job}
  - {name: gate, suspend: {}}
  - {name: job, container: {image: alpine}}
`
	steps, open := PlannedSteps(dag)
	want := []PlannedStep{{Name: "build"}, {Name: "approve", Pause: true}, {Name: "publish"}}
	if open || !slices.Equal(steps, want) {
		t.Fatalf("steps = %+v, open = %v", steps, open)
	}
	if _, open := PlannedSteps(strings.Replace(dag, "name: build, template: job", `name: build, template: job, when: "false"`, 1)); !open {
		t.Fatal("a condition leaves the total unknown")
	}
	for _, depends := range []string{"approve.Failed", "approve.Skipped", "!approve.Succeeded", "build && !approve"} {
		if _, open := PlannedSteps(strings.Replace(dag, "approve.Succeeded", depends, 1)); !open {
			t.Fatalf("depends %q may never be met, so it leaves the total unknown", depends)
		}
	}
	if _, open := PlannedSteps(strings.Replace(dag, "approve.Succeeded", "(approve || build.Succeeded) && build", 1)); open {
		t.Fatal("a step that waits only for successes is counted")
	}
	if steps, _ := PlannedSteps("spec: {entrypoint: job, templates: [{name: job, container: {image: alpine}}]}"); steps != nil {
		t.Fatalf("a single container names no steps, got %+v", steps)
	}
}
