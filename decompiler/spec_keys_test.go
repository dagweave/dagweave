// Three spec keys that die in three different places. spec.entrypoint reaches the
// IR fine but the compiler blanks it whenever a spec.workflowTemplateRef is set,
// so the caller's override is replaced by the referenced template's own default.
// spec.synchronization.mutexes[].database decodes into the vendored Mutex but
// ir.Mutex is name-only, so the v3.7 database-backed flag is dropped on the way
// into the IR. A CronWorkflow's spec.when decodes too and is then ignored by
// cronConfig, which had no field to put it in.

package decompiler

import (
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// A caller may override which template of the referenced WorkflowTemplate runs.
func TestEntrypointSurvivesWorkflowTemplateRef(t *testing.T) {
	for _, name := range []string{
		"workflow-template-workflow-template-ref-with-entrypoint-arg-passing.yaml",
		"cluster-workflow-template-workflow-template-ref-with-entrypoint-arg-passing.yaml",
	} {
		name := name
		t.Run(name, func(t *testing.T) {
			spec := roundTripSpec(t, name)
			if spec.WorkflowTemplateRef == nil {
				t.Fatalf("round-trip dropped spec.workflowTemplateRef")
			}
			if spec.Entrypoint != "print-message" {
				t.Errorf("spec.entrypoint = %q, want print-message", spec.Entrypoint)
			}
		})
	}
}

// A ref-only workflow that never named an entrypoint must not gain a made-up one.
func TestRefOnlyWorkflowGainsNoEntrypoint(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: no-entrypoint-
spec:
  workflowTemplateRef:
    name: workflow-template-submittable
`
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}
	if w.Spec.Entrypoint != "" {
		t.Errorf("spec.entrypoint = %q, want empty:\n%s", w.Spec.Entrypoint, out)
	}
}

// The v3.7 database-backed mutex flag; the name-only typed control cannot hold it.
func TestDatabaseMutexSurvivesRoundTrip(t *testing.T) {
	spec := roundTripSpec(t, "synchronization-db-mutex-wf-level.yaml")
	if spec.Synchronization == nil || len(spec.Synchronization.Mutexes) != 1 {
		t.Fatalf("round-trip dropped the mutex: %+v", spec.Synchronization)
	}
	m := spec.Synchronization.Mutexes[0]
	if m.Name != "test" {
		t.Errorf("mutex name = %q, want test", m.Name)
	}
	if !m.Database {
		t.Errorf("mutex lost database: true, so the lock silently moves back to the controller")
	}
}

// A plain named mutex still uses the typed control, not the verbatim fallback.
func TestPlainMutexStillUsesTypedSetting(t *testing.T) {
	wf, err := Decompile(readCorpus(t, "synchronization-mutex-wf-level.yaml"))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil || wf.Settings.Mutex == nil || wf.Settings.Mutex.Name != "test" {
		t.Fatalf("settings.mutex = %+v, want the typed control", wf.Settings)
	}
	if wf.Settings.Synchronization != "" {
		t.Errorf("settings.synchronization = %q, want empty when the typed control covers it", wf.Settings.Synchronization)
	}
}

// spec.when gates whether a scheduled cron run actually starts.
func TestCronWhenSurvivesRoundTrip(t *testing.T) {
	wf, err := Decompile(readCorpus(t, "cron-when.yaml"))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Cron == nil || wf.Cron.When == "" {
		t.Fatalf("import dropped spec.when: cron = %+v", wf.Cron)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var c wfv1.CronWorkflow
	if err := yaml.Unmarshal(out, &c); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}
	if !strings.Contains(c.Spec.When, "cronworkflow.lastScheduledTime") {
		t.Errorf("spec.when = %q, want the lastScheduledTime expression:\n%s", c.Spec.When, out)
	}
}
