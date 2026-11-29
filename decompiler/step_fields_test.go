// A step carries more than a template name and a fan-out. templateRef points at a
// foreign WorkflowTemplate, continueOn lets the workflow survive a failure, hooks
// and the deprecated onExit attach a cleanup template, and inline holds the whole
// template body instead of naming one. The flatten into DAG tasks copied none of
// them, so a steps: template came back out missing the parts that decide whether
// it still runs.

package decompiler

import (
	"os"
	"path/filepath"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"sigs.k8s.io/yaml"
)

// stepNamed finds a step by name anywhere in a steps template's groups.
func stepNamed(tmpl *wfv1.Template, name string) *wfv1.WorkflowStep {
	for i := range tmpl.Steps {
		for j := range tmpl.Steps[i].Steps {
			if tmpl.Steps[i].Steps[j].Name == name {
				return &tmpl.Steps[i].Steps[j]
			}
		}
	}
	return nil
}

// roundTripSource decompiles a manifest and compiles it straight back.
func roundTripSource(t *testing.T, src []byte) (*wfv1.Workflow, []byte) {
	t.Helper()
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
	return &w, out
}

// A step naming a foreign WorkflowTemplate must come back pointing at it.
func TestStepTemplateRefSurvivesRoundTrip(t *testing.T) {
	for _, c := range []struct {
		file, template, step, wantName, wantTmpl string
		wantCluster                              bool
	}{
		{"workflow-template-steps.yaml", "hello-hello-hello", "hello1", "workflow-template-print-message", "print-message", false},
		{"cluster-workflow-template-mixed-cluster-namespaced-wftmpl-steps.yaml", "hello-hello-hello", "hello2a", "cluster-workflow-template-inner-steps", "inner-steps", true},
	} {
		t.Run(c.file, func(t *testing.T) {
			_, w, out := roundTripCorpus(t, c.file)
			tmpl := templateNamed(w, c.template)
			if tmpl == nil || len(tmpl.Steps) == 0 {
				t.Fatalf("%s did not re-emit a steps template:\n%s", c.file, out)
			}
			step := stepNamed(tmpl, c.step)
			if step == nil {
				t.Fatalf("step %q missing from the output:\n%s", c.step, out)
			}
			if step.TemplateRef == nil {
				t.Fatalf("round-trip dropped step %q's templateRef:\n%s", c.step, out)
			}
			if step.TemplateRef.Name != c.wantName || step.TemplateRef.Template != c.wantTmpl {
				t.Errorf("templateRef = %+v, want name %q template %q:\n%s", step.TemplateRef, c.wantName, c.wantTmpl, out)
			}
			if step.TemplateRef.ClusterScope != c.wantCluster {
				t.Errorf("templateRef clusterScope = %v, want %v:\n%s", step.TemplateRef.ClusterScope, c.wantCluster, out)
			}
			if step.Template != "" {
				t.Errorf("a templateRef step also names a local template %q:\n%s", step.Template, out)
			}
		})
	}
}

// continueOn is what stops one failed step from failing the whole workflow.
func TestStepContinueOnSurvivesRoundTrip(t *testing.T) {
	_, w, out := roundTripCorpus(t, "continue-on-fail.yaml")
	tmpl := templateNamed(w, "workflow-ignore")
	if tmpl == nil || len(tmpl.Steps) == 0 {
		t.Fatalf("continue-on-fail did not re-emit a steps template:\n%s", out)
	}
	step := stepNamed(tmpl, "C")
	if step == nil {
		t.Fatalf("step C missing from the output:\n%s", out)
	}
	if step.ContinueOn == nil {
		t.Fatalf("round-trip dropped step C's continueOn, so a failure now fails the workflow:\n%s", out)
	}
	if !step.ContinueOn.Failed {
		t.Errorf("continueOn = %+v, want failed: true:\n%s", step.ContinueOn, out)
	}
}

// A step hook names a cleanup template, which must also stay in the manifest.
func TestStepHooksSurviveRoundTrip(t *testing.T) {
	_, w, out := roundTripCorpus(t, "exit-handler-step-level.yaml")
	tmpl := templateNamed(w, "main")
	if tmpl == nil || len(tmpl.Steps) == 0 {
		t.Fatalf("exit-handler-step-level did not re-emit a steps template:\n%s", out)
	}
	for _, name := range []string{"hello1", "hello2a", "hello2b"} {
		step := stepNamed(tmpl, name)
		if step == nil {
			t.Fatalf("step %q missing from the output:\n%s", name, out)
		}
		hook, ok := step.Hooks["exit"]
		if !ok {
			t.Fatalf("round-trip dropped step %q's exit hook:\n%s", name, out)
		}
		if hook.Template != "exit" {
			t.Errorf("step %q exit hook template = %q, want %q:\n%s", name, hook.Template, "exit", out)
		}
	}
	if templateNamed(w, "exit") == nil {
		t.Errorf("the hook's target template was swept out, leaving a dangling reference:\n%s", out)
	}
}

// No vendored example uses the deprecated onExit on a step, so pin it from source.
func TestStepOnExitSurvivesRoundTrip(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: step-on-exit
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: a
        template: hello
        onExit: cleanup
  - name: hello
    container:
      image: busybox
      command: [echo]
      args: ["hello"]
  - name: cleanup
    container:
      image: busybox
      command: [echo]
      args: ["cleanup"]
`
	w, out := roundTripSource(t, []byte(src))
	tmpl := templateNamed(w, "main")
	if tmpl == nil || len(tmpl.Steps) == 0 {
		t.Fatalf("did not re-emit a steps template:\n%s", out)
	}
	step := stepNamed(tmpl, "a")
	if step == nil {
		t.Fatalf("step a missing from the output:\n%s", out)
	}
	if step.OnExit != "cleanup" {
		t.Errorf("round-trip dropped step a's onExit: got %q, want %q:\n%s", step.OnExit, "cleanup", out)
	}
	if templateNamed(w, "cleanup") == nil {
		t.Errorf("the onExit target template was swept out of the manifest:\n%s", out)
	}
}

// Losing the inline body left a step pointing at an empty template that cannot run.
func TestStepInlineSurvivesRoundTrip(t *testing.T) {
	_, w, out := roundTripCorpus(t, "steps-inline-workflow.yaml")
	tmpl := templateNamed(w, "main")
	if tmpl == nil || len(tmpl.Steps) == 0 {
		t.Fatalf("steps-inline did not re-emit a steps template:\n%s", out)
	}
	step := stepNamed(tmpl, "a")
	if step == nil {
		t.Fatalf("step a missing from the output:\n%s", out)
	}
	if step.Inline == nil {
		t.Fatalf("round-trip dropped step a's inline template body:\n%s", out)
	}
	if step.Inline.Container == nil {
		t.Fatalf("the inline body came back without its container:\n%s", out)
	}
	if got := step.Inline.Container.Image; got != "argoproj/argosay:v2" {
		t.Errorf("inline container image = %q, want %q:\n%s", got, "argoproj/argosay:v2", out)
	}
	if step.Template != "" {
		t.Errorf("an inline step also names a template %q:\n%s", step.Template, out)
	}
	if templateNamed(w, "a") != nil {
		t.Errorf("an inline body was also emitted as a named template stub:\n%s", out)
	}
}

// A shallow copy is not enough: the body is a whole template, nested knobs and all.
func TestInlineTemplateBodySurvivesIntact(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: steps-inline-rich
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: a
        arguments:
          parameters:
          - name: message
            value: hello
        inline:
          inputs:
            parameters:
            - name: message
          outputs:
            parameters:
            - name: out
              valueFrom:
                path: /tmp/out
          retryStrategy:
            limit: "3"
          activeDeadlineSeconds: 90
          metadata:
            labels:
              lane: inline
          container:
            image: busybox
            command: [sh, -c]
            args: ["echo {{inputs.parameters.message}} > /tmp/out"]
`
	w, out := roundTripSource(t, []byte(src))
	tmpl := templateNamed(w, "main")
	if tmpl == nil || len(tmpl.Steps) == 0 {
		t.Fatalf("did not re-emit a steps template:\n%s", out)
	}
	step := stepNamed(tmpl, "a")
	if step == nil || step.Inline == nil {
		t.Fatalf("round-trip dropped the inline body:\n%s", out)
	}
	in := step.Inline
	if len(in.Inputs.Parameters) != 1 || in.Inputs.Parameters[0].Name != "message" {
		t.Errorf("inline inputs = %+v, want one parameter named message:\n%s", in.Inputs.Parameters, out)
	}
	if len(in.Outputs.Parameters) != 1 || in.Outputs.Parameters[0].Name != "out" {
		t.Errorf("inline outputs = %+v, want one parameter named out:\n%s", in.Outputs.Parameters, out)
	}
	if in.RetryStrategy == nil || in.RetryStrategy.Limit == nil || in.RetryStrategy.Limit.String() != "3" {
		t.Errorf("inline retryStrategy = %+v, want limit 3:\n%s", in.RetryStrategy, out)
	}
	if in.ActiveDeadlineSeconds == nil || in.ActiveDeadlineSeconds.String() != "90" {
		t.Errorf("inline activeDeadlineSeconds = %v, want 90:\n%s", in.ActiveDeadlineSeconds, out)
	}
	if in.Metadata.Labels["lane"] != "inline" {
		t.Errorf("inline metadata labels = %v, want lane=inline:\n%s", in.Metadata.Labels, out)
	}
	if in.Container == nil || in.Container.Image != "busybox" {
		t.Fatalf("inline container = %+v, want busybox:\n%s", in.Container, out)
	}
	if len(in.Container.Args) != 1 || in.Container.Args[0] != "echo {{inputs.parameters.message}} > /tmp/out" {
		t.Errorf("inline container args = %v, want the {{inputs.} reference intact:\n%s", in.Container.Args, out)
	}
}

// The flatten produces dag tasks, so the dag path has to hold the same fields.
func TestDagTaskInlineSurvivesRoundTrip(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "corpus", "upstream", "dag-inline-workflow.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	w, out := roundTripSource(t, data)
	tmpl := templateNamed(w, "main")
	if tmpl == nil || tmpl.DAG == nil {
		t.Fatalf("dag-inline did not re-emit a dag template:\n%s", out)
	}
	task := tmpl.DAG.Tasks[0]
	if task.Inline == nil || task.Inline.Container == nil {
		t.Fatalf("round-trip dropped the dag task's inline body:\n%s", out)
	}
	if got := task.Inline.Container.Image; got != "argoproj/argosay:v2" {
		t.Errorf("inline container image = %q, want %q:\n%s", got, "argoproj/argosay:v2", out)
	}
	if task.Template != "" {
		t.Errorf("an inline task also names a template %q:\n%s", task.Template, out)
	}
}
