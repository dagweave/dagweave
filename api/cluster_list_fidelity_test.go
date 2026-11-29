// What the picker is told about each definition before any of it is imported. Beyond the
// listing's carry bounds, this covers how much of what it carried is measured, and saying so
// when measuring stops.
package api

import (
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"

	"github.com/dagweave/dagweave/fidelity"
)

const editableLeaf = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: hello
spec:
  entrypoint: main
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`

// The same leaf with one declared input, which is what most of a real namespace
// looks like and what costs editability.
const readOnlyLeaf = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: greeter
spec:
  entrypoint: main
  templates:
  - name: main
    inputs:
      parameters:
      - name: greeting
        default: hello
    container:
      image: busybox
      command: [echo]
      args: ["{{inputs.parameters.greeting}}"]
`

func TestClusterListScoresEachDefinition(t *testing.T) {
	got := clusterListOver(t, &connectorv1.ListResourcesResult{
		Items: []*connectorv1.ListResourcesResult_Item{
			{Kind: "WorkflowTemplate", Name: "hello", Namespace: "argo", ManifestYaml: []byte(editableLeaf)},
			{Kind: "WorkflowTemplate", Name: "greeter", Namespace: "argo", ManifestYaml: []byte(readOnlyLeaf)},
		},
	})
	if len(got.Items) != 2 {
		t.Fatalf("listed %d definitions, want 2", len(got.Items))
	}
	if got.Items[0].Fidelity.Grade != fidelity.GradeFull {
		t.Errorf("hello graded %q, want %q", got.Items[0].Fidelity.Grade, fidelity.GradeFull)
	}
	if got.Items[1].Fidelity.Grade != fidelity.GradeReadOnly {
		t.Errorf("greeter graded %q, want %q", got.Items[1].Fidelity.Grade, fidelity.GradeReadOnly)
	}
	// The picker names the template, not just the count, or the user cannot go and look at it.
	ro := got.Items[1].Fidelity.ReadOnlyTemplates
	if len(ro) != 1 || ro[0] != "main" {
		t.Errorf("readOnlyTemplates = %v, want [main]", ro)
	}
	if len(got.Items[1].Fidelity.LostPaths) != 0 {
		t.Errorf("a read-only import lost %v; read-only and lossy are different answers and the picker shows them differently",
			got.Items[1].Fidelity.LostPaths)
	}
}

// Scoring is a decompile and a compile each, so a namespace big enough would hold the request
// open for minutes. The listing must not carry grades nobody waited for, or grades that read
// as "full" because nothing measured them.
func TestClusterListSaysWhenItStoppedScoring(t *testing.T) {
	old := clusterScoreBudget
	clusterScoreBudget = -time.Second // every item is already past the deadline
	defer func() { clusterScoreBudget = old }()

	got := clusterListOver(t, &connectorv1.ListResourcesResult{
		Items: []*connectorv1.ListResourcesResult_Item{
			{Kind: "WorkflowTemplate", Name: "hello", Namespace: "argo", ManifestYaml: []byte(editableLeaf)},
		},
	})
	if len(got.Items) != 1 {
		t.Fatalf("listed %d definitions, want 1", len(got.Items))
	}
	if g := got.Items[0].Fidelity.Grade; g != fidelity.GradeUnscored {
		t.Errorf("grade = %q, want %q.\n"+
			"An unmeasured definition has to say so. %q would be read as a promise nothing checked.", g, fidelity.GradeUnscored, g)
	}
}
