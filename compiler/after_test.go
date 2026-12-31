package compiler

import (
	"slices"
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
