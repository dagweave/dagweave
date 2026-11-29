package decompiler

import (
	"reflect"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// A parameter's enum is what the launch form renders as a dropdown, so it has to
// survive import and export.
func TestParameterEnumSurvivesRoundTrip(t *testing.T) {
	src := []byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  generateName: e-\nspec:\n  entrypoint: main\n  arguments:\n    parameters:\n      - name: env\n        value: dev\n        enum: [dev, staging, prod]\n  templates:\n    - name: main\n      container:\n        image: alpine\n        command: [echo]\n")
	wf, err := Decompile(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := wf.Params[0].Enum; !reflect.DeepEqual(got, []string{"dev", "staging", "prod"}) {
		t.Fatalf("decompiled enum = %v", got)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatal(err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range w.Spec.Arguments.Parameters[0].Enum {
		got = append(got, e.String())
	}
	if !reflect.DeepEqual(got, []string{"dev", "staging", "prod"}) {
		t.Fatalf("compiled enum = %v\n%s", got, out)
	}
}
