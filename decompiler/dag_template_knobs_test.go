// Argo spells fail-fast twice. spec.templates[].failFast fails a template once
// one of its expanded children has failed and nothing is still running, and
// defaults to off. spec.templates[].dag.failFast stops the DAG scheduling new
// tasks after a branch fails, and defaults to on. The IR carried only the first,
// under a name and an Inspector label describing the second, so dag.failFast and
// dag.target both vanished on import.

package decompiler

import (
	"os"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"sigs.k8s.io/yaml"
)

// compiledEntrypoint returns the compiled manifest's entrypoint template.
func compiledEntrypoint(t *testing.T, out []byte) wfv1.Template {
	t.Helper()
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	for _, tmpl := range w.Spec.Templates {
		if tmpl.Name == w.Spec.Entrypoint {
			return tmpl
		}
	}
	t.Fatalf("compiled manifest has no template named %q:\n%s", w.Spec.Entrypoint, out)
	return wfv1.Template{}
}

func TestDagTargetSurvivesRoundTrip(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/dag-targets.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	const want = "{{workflow.parameters.target}}"
	if wf.Settings == nil || wf.Settings.DagTarget != want {
		t.Fatalf("import dropped dag.target: settings = %+v", wf.Settings)
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	tmpl := compiledEntrypoint(t, out)
	if tmpl.DAG == nil {
		t.Fatalf("entrypoint came back without a dag:\n%s", out)
	}
	if tmpl.DAG.Target != want {
		t.Errorf("emitted dag.target = %q, want %q:\n%s", tmpl.DAG.Target, want, out)
	}
}

func TestDagSchedulingFailFastSurvivesRoundTrip(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/dag-disable-failFast.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || wf.Settings.DagSchedulingFailFast == nil {
		t.Fatalf("import dropped dag.failFast: settings = %+v", wf.Settings)
	}
	if *wf.Settings.DagSchedulingFailFast {
		t.Errorf("dagSchedulingFailFast = true, want false")
	}
	// The manifest sets no template-level failFast, so nothing may invent one.
	if wf.Settings.DagFailFast != nil {
		t.Errorf("dag.failFast leaked onto dagFailFast (spec.templates[].failFast): %v", *wf.Settings.DagFailFast)
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	tmpl := compiledEntrypoint(t, out)
	if tmpl.DAG == nil {
		t.Fatalf("entrypoint came back without a dag:\n%s", out)
	}
	if tmpl.DAG.FailFast == nil || *tmpl.DAG.FailFast {
		t.Errorf("emitted dag.failFast = %v, want false:\n%s", tmpl.DAG.FailFast, out)
	}
	if tmpl.FailFast != nil {
		t.Errorf("emitted a template-level failFast the source never had: %v:\n%s", *tmpl.FailFast, out)
	}
}

// One spelling standing in for the other silently changes what the workflow does.
func TestBothFailFastsStayApart(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: both-failfasts
spec:
  entrypoint: main
  templates:
  - name: main
    failFast: true
    dag:
      target: b
      failFast: false
      tasks:
      - name: a
        template: work
      - name: b
        depends: a
        template: work
  - name: work
    container:
      image: busybox
      command: [echo]
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	s := wf.Settings
	if s == nil {
		t.Fatal("import produced no settings at all")
	}
	if s.DagFailFast == nil || !*s.DagFailFast {
		t.Errorf("dagFailFast (spec.templates[].failFast) = %v, want true", s.DagFailFast)
	}
	if s.DagSchedulingFailFast == nil || *s.DagSchedulingFailFast {
		t.Errorf("dagSchedulingFailFast (dag.failFast) = %v, want false", s.DagSchedulingFailFast)
	}
	if s.DagTarget != "b" {
		t.Errorf("dagTarget = %q, want %q", s.DagTarget, "b")
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	tmpl := compiledEntrypoint(t, out)
	if tmpl.FailFast == nil || !*tmpl.FailFast {
		t.Errorf("emitted spec.templates[].failFast = %v, want true:\n%s", tmpl.FailFast, out)
	}
	if tmpl.DAG == nil {
		t.Fatalf("entrypoint came back without a dag:\n%s", out)
	}
	if tmpl.DAG.FailFast == nil || *tmpl.DAG.FailFast {
		t.Errorf("emitted dag.failFast = %v, want false:\n%s", tmpl.DAG.FailFast, out)
	}
	if tmpl.DAG.Target != "b" {
		t.Errorf("emitted dag.target = %q, want %q:\n%s", tmpl.DAG.Target, "b", out)
	}
}
