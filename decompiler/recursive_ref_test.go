package decompiler

import (
	"os"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"sigs.k8s.io/yaml"
)

// TestRecursiveTemplateRefsResolve guards recursive templateRefs: a typed leaf is
// re-emitted under a content-hash name, and references that live outside the DAG
// graph (a verbatim/recursive template body, spec.onExit, spec.hooks) must be
// rewritten to the new name or Argo rejects the workflow with "template name
// undefined". coinflip-recursive keeps its steps template verbatim (it is
// self-recursive) while its flip-coin/heads leaves are typed and renamed, so
// those step refs would dangle without the rewrite. The corpus round-trip test
// only asserts compile succeeds, which does not catch a dangling ref; this test
// checks referential integrity of the emitted manifest.
func TestRecursiveTemplateRefsResolve(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/coinflip-recursive.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}

	emitted := map[string]bool{}
	for _, tm := range w.Spec.Templates {
		emitted[tm.Name] = true
	}
	if len(emitted) == 0 {
		t.Fatal("no templates emitted")
	}
	check := func(where, ref string) {
		if ref == "" || emitted[ref] {
			return
		}
		t.Errorf("dangling template reference %q (%s): not among emitted templates %v", ref, where, keysOf(emitted))
	}

	check("spec.onExit", w.Spec.OnExit)
	for _, h := range w.Spec.Hooks {
		check("spec.hooks", h.Template)
	}
	for _, tm := range w.Spec.Templates {
		if tm.DAG != nil {
			for _, tk := range tm.DAG.Tasks {
				if tk.TemplateRef == nil {
					check("dag task in "+tm.Name, tk.Template)
				}
			}
		}
		for _, ps := range tm.Steps {
			for _, st := range ps.Steps {
				if st.TemplateRef == nil {
					check("step in "+tm.Name, st.Template)
				}
			}
		}
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
