// In Argo a spec.arguments.parameters entry with no `value` is required: the
// submitter must supply one. An entry with `value: ""` is optional and defaults
// to the empty string. Those are different contracts, so an import that turns
// the first into the second silently drops a check the author relied on. These
// tests pin both directions of that distinction across a round-trip.

package decompiler

import (
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"sigs.k8s.io/yaml"
)

func TestRequiredGlobalParamStaysRequired(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: required-param
spec:
  entrypoint: main
  arguments:
    parameters:
    - name: must-supply
    - name: has-default
      value: ""
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
      args: ["{{workflow.parameters.must-supply}}"]
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Params) != 2 {
		t.Fatalf("params = %v, want 2", wf.Params)
	}
	if wf.Params[0].Value != nil {
		t.Errorf("required param gained a default %q; the source has none", *wf.Params[0].Value)
	}
	if wf.Params[1].Value == nil || *wf.Params[1].Value != "" {
		t.Errorf("param with an explicit empty default lost it: %v", wf.Params[1].Value)
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	got := w.Spec.Arguments.Parameters
	if len(got) != 2 {
		t.Fatalf("emitted %d parameters, want 2:\n%s", len(got), out)
	}
	if got[0].Value != nil {
		t.Errorf("emitted a value for the required parameter (%q), making it optional:\n%s", got[0].Value.String(), out)
	}
	if got[1].Value == nil || got[1].Value.String() != "" {
		t.Errorf("emitted parameter with an explicit empty default lost it: %v\n%s", got[1].Value, out)
	}

	// Assert on the text too: pruning could drop the key rather than the meaning.
	block := string(out)
	i := strings.Index(block, "name: must-supply")
	j := strings.Index(block, "name: has-default")
	if i < 0 || j < i {
		t.Fatalf("expected both parameters in order:\n%s", block)
	}
	if strings.Contains(block[i:j], "value:") {
		t.Errorf("required parameter block still carries a value: key:\n%s", block)
	}
}
