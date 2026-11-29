package compiler

import (
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// A steps template's refs must be rebound to the vN names too. renameRootRefs once
// walked only DAG tasks, so a steps root kept its content-hash templateRefs while
// resolveRegistry emitted the children under vN names. The bundle then named
// templates nobody wrote, and applying it fails with "workflowtemplate ... not
// found". Steps are the common shape in upstream manifests.
func TestRenameRootRefsRebindsSteps(t *testing.T) {
	root := []byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: coinflip-
spec:
  entrypoint: coinflip
  templates:
  - name: coinflip
    steps:
    - - name: flip-coin
        templateRef:
          name: script-c6bbb9ec30ab
          template: script-c6bbb9ec30ab
    - - name: heads
        templateRef:
          name: container-0033c045f29e
          template: container-0033c045f29e
`)
	rename := map[string]string{
		"script-c6bbb9ec30ab":    "script-v1",
		"container-0033c045f29e": "container-v1",
	}
	out, err := renameRootRefs(root, rename)
	if err != nil {
		t.Fatalf("renameRootRefs: %v", err)
	}
	for old := range rename {
		if strings.Contains(string(out), old) {
			t.Errorf("root still references %q after rename:\n%s", old, out)
		}
	}
	var wf wfv1.Workflow
	if err := yaml.Unmarshal(out, &wf); err != nil {
		t.Fatalf("unmarshal rewritten root: %v", err)
	}
	var got []string
	for _, tmpl := range wf.Spec.Templates {
		for _, group := range tmpl.Steps {
			for _, s := range group.Steps {
				if s.TemplateRef != nil {
					got = append(got, s.TemplateRef.Name+"/"+s.TemplateRef.Template)
				}
			}
		}
	}
	want := []string{"script-v1/script-v1", "container-v1/container-v1"}
	if len(got) != len(want) {
		t.Fatalf("refs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ref %d = %q, want %q", i, got[i], want[i])
		}
	}
}
