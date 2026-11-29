package compiler

import (
	"strings"
	"testing"
)

// A script with nothing wired into its repo input is accepted: the compiler emits
// the input optional and Argo takes it. TestUnsuppliedArtifactCompilesOptional
// asserts that shape.
func TestValidateRunnableUnwiredArtifactRuns(t *testing.T) {
	if err := ValidateRunnable([]byte(unwiredScript)); err != nil {
		t.Fatalf("a script that needs no working tree should run, got: %v", err)
	}
}

// A plain container node with no image is rejected before dispatch with a message
// naming the step. Without this the workflow compiles to a container template
// Argo dispatches and then fails on the cluster with a bare "FAILED 0/0".
func TestValidateRunnableMissingContainerImage(t *testing.T) {
	raw := `{"workflowId":"w","name":"x","nodes":[
		{"id":"n1","typeId":"container","name":"build","config":{"command":["make"]},"position":{"x":0,"y":0}}
	],"edges":[]}`
	err := ValidateRunnable([]byte(raw))
	if err == nil {
		t.Fatal("expected an error for a container node with no image")
	}
	if !strings.Contains(err.Error(), "build") || !strings.Contains(err.Error(), "image") {
		t.Fatalf("error should name the step and mention the missing image, got: %v", err)
	}
}

// A plain container node WITH an image validates: the image check only rejects an
// empty one.
func TestValidateRunnableContainerImagePresent(t *testing.T) {
	raw := `{"workflowId":"w","name":"x","nodes":[
		{"id":"n1","typeId":"container","name":"build","config":{"image":"alpine:3","command":["make"]},"position":{"x":0,"y":0}}
	],"edges":[]}`
	if err := ValidateRunnable([]byte(raw)); err != nil {
		t.Fatalf("container with an image should validate, got: %v", err)
	}
}

// The two-node CI workflow the unwired-artifact error steers an author towards:
// a Git Checkout feeding a run-container. This is the shape that was unbuildable
// while git-checkout sat in paletteHidden: the catalog copies that replaced it
// declare no ports, so no catalog item can satisfy a repo input.
func TestValidateRunnableGitCheckoutIntoRunContainer(t *testing.T) {
	raw := `{"workflowId":"w","name":"x","nodes":[
		{"id":"n1","typeId":"git-checkout","name":"Checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
		{"id":"n2","typeId":"run-container","name":"Tests","config":{"image":"busybox:1.36","command":"sh","args":["-c","make test"]},"position":{"x":0,"y":0}}
	],"edges":[
		{"id":"e1","kind":"data","from":{"nodeId":"n1","port":"repo"},"to":{"nodeId":"n2","port":"repo"}}
	]}`
	if err := ValidateRunnable([]byte(raw)); err != nil {
		t.Fatalf("git-checkout feeding run-container should validate, got: %v", err)
	}
}

// What the picker hands the run path once an author picks Git Checkout and then
// Container off its "+". Both shapes reach the cluster, the wired one with a
// working tree and the other without, so the assertion is that Argo takes either.
func TestValidateRunnablePickerWiredCheckoutIntoContainer(t *testing.T) {
	const nodes = `"nodes":[
		{"id":"n1","typeId":"git-checkout","name":"Checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
		{"id":"n2","typeId":"run-container","name":"Tests","config":{"image":"busybox:1.36","command":"sh","args":["-c","make test"]},"position":{"x":0,"y":0}}
	]`
	const control = `{"id":"e1","kind":"control","from":{"nodeId":"n1","port":"run-after"},"to":{"nodeId":"n2","port":"run-after"}}`
	const data = `{"id":"e2","kind":"data","from":{"nodeId":"n1","port":"repo"},"to":{"nodeId":"n2","port":"repo"}}`

	for _, edges := range []string{control, control + "," + data} {
		raw := []byte(`{"workflowId":"w","name":"x",` + nodes + `,"edges":[` + edges + `]}`)
		if err := ValidateRunnable(raw); err != nil {
			t.Fatalf("edges %s: %v", edges, err)
		}
		out, err := Compile(raw)
		if err != nil {
			t.Fatalf("edges %s: compile: %v", edges, err)
		}
		if err := ValidateArgoAccepts(out); err != nil {
			t.Fatalf("edges %s: Argo would refuse this: %v", edges, err)
		}
	}
}

// git-checkout -> run-script with the repo artifact wired is valid.
func TestValidateRunnableWired(t *testing.T) {
	raw := `{"workflowId":"w","name":"x","nodes":[
		{"id":"n1","typeId":"git-checkout","name":"Checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
		{"id":"n2","typeId":"run-script","name":"Do Thing","config":{"language":"bash","source":"echo hi"},"position":{"x":0,"y":0}}
	],"edges":[
		{"id":"e1","kind":"data","from":{"nodeId":"n1","port":"repo"},"to":{"nodeId":"n2","port":"repo"}}
	]}`
	if err := ValidateRunnable([]byte(raw)); err != nil {
		t.Fatalf("wired workflow should validate, got: %v", err)
	}
}
