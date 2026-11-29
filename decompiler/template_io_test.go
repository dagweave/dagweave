// A template that declares inputs and outputs is a contract: the caller passes
// the declared parameters in and reads the declared outputs back. The round-trip
// kept the body and dropped the declaration in three separate places, the
// entrypoint wrapper was re-synthesized without its I/O, the suspend blueprint
// stored neither block, and the emit-time pruner stripped the empty bodies that
// `valueFrom: {supplied: {}}` and `archive: {none: {}}` are made of. Each one
// leaves a template nothing can call correctly, so these tests check the whole
// contract survives rather than checking that some key is present.

package decompiler

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// The entrypoint wrapper is synthesized fresh, so its declared inputs must be carried.
func TestEntrypointInputsSurviveRoundTrip(t *testing.T) {
	for _, c := range []struct {
		file, template string
		want           []string
	}{
		{"conditionals.yaml", "conditional-example", []string{"should-print"}},
		{"ci.yaml", "ci-example", []string{"revision"}},
		{"parallelism-nested.yaml", "parallel-worker", []string{"seq-list", "parallel-list"}},
	} {
		t.Run(c.file, func(t *testing.T) {
			_, w, out := roundTripCorpus(t, c.file)
			tmpl := templateNamed(w, c.template)
			if tmpl == nil {
				t.Fatalf("no template %q in:\n%s", c.template, out)
			}
			var got []string
			for _, p := range tmpl.Inputs.Parameters {
				got = append(got, p.Name)
			}
			if len(got) != len(c.want) {
				t.Fatalf("%s inputs.parameters = %v, want %v:\n%s", c.template, got, c.want, out)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("inputs.parameters[%d] = %q, want %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

// An output parameter whose value comes from an expression is what these examples exercise.
func TestEntrypointOutputParametersSurviveRoundTrip(t *testing.T) {
	for _, c := range []struct {
		file, template, param, wantExpr string
	}{
		{
			"conditional-parameters.yaml", "main", "stepresult",
			"steps['flip-coin'].outputs.result == 'heads' ? steps.heads.outputs.result : steps.tails.outputs.result",
		},
		{
			"dag-conditional-parameters.yaml", "main", "stepresult",
			"tasks['flip-coin'].outputs.result == 'heads' ? tasks.heads.outputs.result : tasks.tails.outputs.result",
		},
	} {
		t.Run(c.file, func(t *testing.T) {
			_, w, out := roundTripCorpus(t, c.file)
			tmpl := templateNamed(w, c.template)
			if tmpl == nil {
				t.Fatalf("no template %q in:\n%s", c.template, out)
			}
			if len(tmpl.Outputs.Parameters) != 1 {
				t.Fatalf("%s outputs.parameters = %d, want 1:\n%s", c.template, len(tmpl.Outputs.Parameters), out)
			}
			p := tmpl.Outputs.Parameters[0]
			if p.Name != c.param {
				t.Errorf("output parameter name = %q, want %q", p.Name, c.param)
			}
			if p.ValueFrom == nil {
				t.Fatalf("output parameter %q has no valueFrom, so the template claims an output it never produces:\n%s", p.Name, out)
			}
			if p.ValueFrom.Expression != c.wantExpr {
				t.Errorf("valueFrom.expression = %q, want %q", p.ValueFrom.Expression, c.wantExpr)
			}
		})
	}
}

// Same for an output artifact chosen by expression.
func TestEntrypointOutputArtifactsSurviveRoundTrip(t *testing.T) {
	for _, c := range []struct {
		file, template, artifact, wantExpr string
	}{
		{
			"conditional-artifacts.yaml", "main", "result",
			"steps['flip-coin'].outputs.result == 'heads' ? steps.heads.outputs.artifacts.result : steps.tails.outputs.artifacts.result",
		},
		{
			"dag-conditional-artifacts.yaml", "main", "result",
			"tasks['flip-coin'].outputs.result == 'heads' ? tasks.heads.outputs.artifacts.result : tasks.tails.outputs.artifacts.result",
		},
	} {
		t.Run(c.file, func(t *testing.T) {
			_, w, out := roundTripCorpus(t, c.file)
			tmpl := templateNamed(w, c.template)
			if tmpl == nil {
				t.Fatalf("no template %q in:\n%s", c.template, out)
			}
			if len(tmpl.Outputs.Artifacts) != 1 {
				t.Fatalf("%s outputs.artifacts = %d, want 1:\n%s", c.template, len(tmpl.Outputs.Artifacts), out)
			}
			a := tmpl.Outputs.Artifacts[0]
			if a.Name != c.artifact {
				t.Errorf("output artifact name = %q, want %q", a.Name, c.artifact)
			}
			if a.FromExpression != c.wantExpr {
				t.Errorf("fromExpression = %q, want %q", a.FromExpression, c.wantExpr)
			}
		})
	}
}

// A suspend gate whose declared parameter is gone has nothing to prompt for.
func TestSuspendGateDeclarationsSurviveRoundTrip(t *testing.T) {
	_, w, out := roundTripCorpus(t, "intermediate-parameters.yaml")

	var gate *wfv1.Template
	for i := range w.Spec.Templates {
		if w.Spec.Templates[i].Suspend != nil {
			gate = &w.Spec.Templates[i]
		}
	}
	if gate == nil {
		t.Fatalf("no suspend template survived:\n%s", out)
	}

	if len(gate.Inputs.Parameters) != 1 {
		t.Fatalf("gate inputs.parameters = %d, want 1:\n%s", len(gate.Inputs.Parameters), out)
	}
	in := gate.Inputs.Parameters[0]
	if in.Name != "approve" {
		t.Errorf("input parameter name = %q, want approve", in.Name)
	}
	if in.Default == nil || in.Default.String() != "NO" {
		t.Errorf("input parameter default = %v, want NO", in.Default)
	}
	if in.Description == nil || in.Description.String() == "" {
		t.Errorf("input parameter lost its description")
	}
	var enum []string
	for _, e := range in.Enum {
		enum = append(enum, e.String())
	}
	if len(enum) != 2 || enum[0] != "YES" || enum[1] != "NO" {
		t.Errorf("input parameter enum = %v, want [YES NO]", enum)
	}

	if len(gate.Outputs.Parameters) != 1 {
		t.Fatalf("gate outputs.parameters = %d, want 1:\n%s", len(gate.Outputs.Parameters), out)
	}
	o := gate.Outputs.Parameters[0]
	if o.Name != "approve" {
		t.Errorf("output parameter name = %q, want approve", o.Name)
	}
	if o.ValueFrom == nil || o.ValueFrom.Supplied == nil {
		t.Fatalf("output parameter %q lost valueFrom.supplied, so nothing can set it at resume time:\n%s", o.Name, out)
	}

	// The gate is still what the later step reads its answer from.
	if !hasStepReading(w, "approve") {
		t.Errorf("no step reads the gate's approve output any more:\n%s", out)
	}
}

// hasStepReading reports whether any step or task references an output parameter by that name.
func hasStepReading(w *wfv1.Workflow, param string) bool {
	b, err := json.Marshal(w.Spec.Templates)
	if err != nil {
		return false
	}
	return strings.Contains(string(b), "outputs.parameters."+param)
}

// The other supplied-output example goes through raw passthrough, not the blueprint.
func TestSuppliedOutputSurvivesRawPassthrough(t *testing.T) {
	_, w, out := roundTripCorpus(t, "suspend-template-outputs.yaml")
	tmpl := templateNamed(w, "approve")
	if tmpl == nil {
		t.Fatalf("no approve template in:\n%s", out)
	}
	if len(tmpl.Outputs.Parameters) != 1 {
		t.Fatalf("approve outputs.parameters = %d, want 1:\n%s", len(tmpl.Outputs.Parameters), out)
	}
	p := tmpl.Outputs.Parameters[0]
	if p.ValueFrom == nil || p.ValueFrom.Supplied == nil {
		t.Fatalf("approve.%s lost valueFrom.supplied:\n%s", p.Name, out)
	}
}

// An exit handler's declared input artifact is what the hook binds its argument to.
func TestExitHandlerInputArtifactsSurviveRoundTrip(t *testing.T) {
	_, w, out := roundTripCorpus(t, "exit-handler-with-artifacts.yaml")
	tmpl := templateNamed(w, "exit")
	if tmpl == nil {
		t.Fatalf("no exit template in:\n%s", out)
	}
	if len(tmpl.Inputs.Artifacts) != 1 {
		t.Fatalf("exit inputs.artifacts = %d, want 1:\n%s", len(tmpl.Inputs.Artifacts), out)
	}
	a := tmpl.Inputs.Artifacts[0]
	if a.Name != "message" || a.Path != "/tmp/message" {
		t.Errorf("exit input artifact = %q at %q, want message at /tmp/message", a.Name, a.Path)
	}
}

// An output artifact asking not to be archived comes back tarballed if the empty body is pruned.
func TestDisabledArchiveSurvivesRoundTrip(t *testing.T) {
	_, w, out := roundTripCorpus(t, "artifact-disable-archive.yaml")
	tmpl := templateNamed(w, "hello-world-to-file")
	if tmpl == nil {
		t.Fatalf("no hello-world-to-file template in:\n%s", out)
	}
	want := map[string]bool{"etc": true, "hello-txt": true}
	for _, a := range tmpl.Outputs.Artifacts {
		if !want[a.Name] {
			continue
		}
		if a.Archive == nil || a.Archive.None == nil {
			t.Errorf("output artifact %q lost archive.none, so it comes back tarballed:\n%s", a.Name, out)
		}
		delete(want, a.Name)
	}
	if len(want) != 0 {
		t.Errorf("output artifacts missing from the round-trip: %v", want)
	}
}

// declaredContracts collects every template's declared inputs/outputs block as canonical JSON.
func declaredContracts(data []byte) (map[string]bool, error) {
	j, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(j, &doc); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			_, named := t["name"]
			_, calls := t["template"]
			if named && !calls {
				for _, key := range []string{"inputs", "outputs"} {
					if blk, ok := t[key].(map[string]any); ok && len(blk) > 0 {
						b, err := json.Marshal(blk)
						if err == nil {
							out[key+":"+string(b)] = true
						}
					}
				}
			}
			for _, child := range t {
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}
	walk(doc)
	return out, nil
}

// The corpus-wide gate: every declared contract in a source manifest must still be declared somewhere in the round-trip.
func TestDeclaredContractsSurviveCorpusRoundTrip(t *testing.T) {
	for _, d := range corpusDocs(t) {
		wf, err := Decompile(d.data)
		if err != nil {
			t.Fatalf("%s: decompile: %v", d.label, err)
		}
		got, err := compiler.Compile(mustJSON(t, wf))
		if err != nil {
			t.Fatalf("%s: compile: %v", d.label, err)
		}
		orig, err := declaredContracts(d.data)
		if err != nil {
			t.Fatalf("%s: parse original: %v", d.label, err)
		}
		rt, err := declaredContracts(got)
		if err != nil {
			t.Fatalf("%s: parse round-trip: %v", d.label, err)
		}
		var lost []string
		for c := range orig {
			if !rt[c] {
				lost = append(lost, c)
			}
		}
		sort.Strings(lost)
		for _, c := range lost {
			t.Errorf("%s: round-trip no longer declares %s", d.label, c)
		}
	}
}

// Two gates differing only in what they declare are two contracts, so dedup must not fold them together.
func TestSuspendGatesDifferingOnlyInDeclarationsAreNotDeduped(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: two-gates
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: plain
        template: plain-gate
    - - name: answered
        template: answering-gate
  - name: plain-gate
    suspend: {}
  - name: answering-gate
    suspend: {}
    outputs:
      parameters:
      - name: approve
        valueFrom:
          supplied: {}
`
	w, out := roundTripSource(t, []byte(src))

	names := map[string]bool{}
	var plain, answering int
	for _, tmpl := range w.Spec.Templates {
		if tmpl.Suspend == nil {
			continue
		}
		names[tmpl.Name] = true
		if len(tmpl.Outputs.Parameters) == 0 {
			plain++
			continue
		}
		answering++
		p := tmpl.Outputs.Parameters[0]
		if p.Name != "approve" {
			t.Errorf("gate output parameter = %q, want approve", p.Name)
		}
		if p.ValueFrom == nil || p.ValueFrom.Supplied == nil {
			t.Errorf("gate output %q lost valueFrom.supplied:\n%s", p.Name, out)
		}
	}
	if plain != 1 || answering != 1 {
		t.Fatalf("want one plain gate and one answering gate, got %d and %d:\n%s", plain, answering, out)
	}
	if len(names) != 2 {
		t.Errorf("the two gates share a template name %v, so one contract overwrote the other:\n%s", names, out)
	}
}

// The same guard for the leaf blueprints, whose content-hash names have to take the declarations in.
func TestLeavesDifferingOnlyInDeclarationsAreNotDeduped(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: two-leaves
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: bare
        template: bare-leaf
      - name: declaring
        template: declaring-leaf
  - name: bare-leaf
    container:
      image: busybox
      command: [sh, -c]
      args: ["echo hi > /tmp/out"]
  - name: declaring-leaf
    container:
      image: busybox
      command: [sh, -c]
      args: ["echo hi > /tmp/out"]
    outputs:
      parameters:
      - name: sha
        valueFrom:
          path: /tmp/out
`
	w, out := roundTripSource(t, []byte(src))

	var bare, declaring int
	for _, tmpl := range w.Spec.Templates {
		if tmpl.Container == nil {
			continue
		}
		if len(tmpl.Outputs.Parameters) == 0 {
			bare++
			continue
		}
		declaring++
		if tmpl.Outputs.Parameters[0].Name != "sha" {
			t.Errorf("leaf output parameter = %q, want sha", tmpl.Outputs.Parameters[0].Name)
		}
	}
	if bare != 1 || declaring != 1 {
		t.Fatalf("want one bare leaf and one declaring leaf, got %d and %d:\n%s", bare, declaring, out)
	}
}
