package compiler

import (
	"strings"
	"testing"
)

// onExit names a template instead of carrying a templateRef, so the templateRef
// walk never saw it. The registry renames the handler to base-vN, the root keeps
// pointing at the source name, and Argo then finds no such template: the workflow
// applies, runs, fails as intended, and the exit handler silently does not run.
// That is worse than a broken apply, because nothing reports it.
func TestRenameRootRefsRebindsOnExit(t *testing.T) {
	root := []byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: exit-handlers-
spec:
  entrypoint: intentional-fail
  onExit: exit-handler
  templates:
  - name: intentional-fail
    dag:
      tasks:
      - name: run
        onExit: exit-handler
        templateRef:
          name: container-0033c045f29e
          template: container-0033c045f29e
`)
	rename := map[string]string{
		"exit-handler":           "exit-handler-v1",
		"container-0033c045f29e": "container-v1",
	}
	out, err := renameRootRefs(root, rename)
	if err != nil {
		t.Fatalf("renameRootRefs: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "onExit: exit-handler-v1") {
		t.Errorf("spec.onExit was not rebound:\n%s", got)
	}
	if strings.Contains(got, "onExit: exit-handler\n") {
		t.Errorf("an onExit still names the pre-registry template:\n%s", got)
	}
	if !strings.Contains(got, "container-v1") {
		t.Errorf("the templateRef rebinding regressed:\n%s", got)
	}
}
