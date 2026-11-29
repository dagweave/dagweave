// The CronWorkflow half of the extras rescue. The spec rescue descends into
// spec.workflowSpec, so the CronWorkflowSpec's OWN keys need a stash and a merge
// target of their own; ir.CronConfig models nine of them and drops the rest.
// No upstream corpus example writes workflowMetadata or stopStrategy, so the
// coverage harness cannot see any of this and the fixtures are inline.

package decompiler

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// unmodelledCronSrc carries the two v3.6 keys ir.CronConfig has no field for and
// one key no Argo version has, alongside four the IR does model.
const unmodelledCronSrc = `apiVersion: argoproj.io/v1alpha1
kind: CronWorkflow
metadata:
  name: nightly
spec:
  schedules: ["0 3 * * *"]
  timezone: Asia/Tokyo
  concurrencyPolicy: Forbid
  failedJobsHistoryLimit: 7
  workflowMetadata:
    labels:
      owner: platform
    annotations:
      team.example.com/pager: batch
  stopStrategy:
    expression: cronworkflow.failed >= 3
  aKeyArgoHasNotInventedYet: kept
  workflowSpec:
    entrypoint: main
    templates:
    - name: main
      container:
        image: busybox
        command: [echo]
`

func TestUnmodelledCronSpecKeysSurviveRoundTrip(t *testing.T) {
	wf, err := Decompile([]byte(unmodelledCronSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var c wfv1.CronWorkflow
	if err := yaml.Unmarshal(out, &c); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}

	if c.Spec.WorkflowMetadata == nil {
		t.Fatalf("round-trip dropped spec.workflowMetadata, so the scheduled workflows lose their labels:\n%s", out)
	}
	if got := c.Spec.WorkflowMetadata.Labels["owner"]; got != "platform" {
		t.Errorf("spec.workflowMetadata.labels.owner = %q, want platform:\n%s", got, out)
	}
	if got := c.Spec.WorkflowMetadata.Annotations["team.example.com/pager"]; got != "batch" {
		t.Errorf("spec.workflowMetadata.annotations = %v, want the pager annotation:\n%s", c.Spec.WorkflowMetadata.Annotations, out)
	}
	if c.Spec.StopStrategy == nil {
		t.Fatalf("round-trip dropped spec.stopStrategy, so the cron never stops scheduling:\n%s", out)
	}
	if got := c.Spec.StopStrategy.Expression; got != "cronworkflow.failed >= 3" {
		t.Errorf("spec.stopStrategy.expression = %q, want cronworkflow.failed >= 3:\n%s", got, out)
	}
	// The rescue has to be general, or the next key Argo adds is dropped again.
	if !strings.Contains(string(out), "aKeyArgoHasNotInventedYet: kept") {
		t.Errorf("round-trip dropped a cron spec key wfv1 cannot hold:\n%s", out)
	}

	// The typed path still owns what it models, so nothing is written twice.
	var extras map[string]any
	if err := json.Unmarshal(wf.CronExtras, &extras); err != nil {
		t.Fatalf("unmarshal cronExtras: %v", err)
	}
	for _, k := range []string{"schedules", "timezone", "concurrencyPolicy", "failedJobsHistoryLimit", "workflowSpec"} {
		if _, dup := extras[k]; dup {
			t.Errorf("cronExtras carries %q, which ir.CronConfig already models: it would be emitted twice", k)
		}
	}
	if len(c.Spec.Schedules) != 1 || c.Spec.Schedules[0] != "0 3 * * *" {
		t.Errorf("the typed emit lost spec.schedules: %v:\n%s", c.Spec.Schedules, out)
	}
	if c.Spec.Timezone != "Asia/Tokyo" || c.Spec.ConcurrencyPolicy != "Forbid" {
		t.Errorf("the typed emit lost a modelled cron key: timezone=%q concurrencyPolicy=%q:\n%s", c.Spec.Timezone, c.Spec.ConcurrencyPolicy, out)
	}
	if c.Spec.FailedJobsHistoryLimit == nil || *c.Spec.FailedJobsHistoryLimit != 7 {
		t.Errorf("the typed emit lost spec.failedJobsHistoryLimit:\n%s", out)
	}
}

// The cron rescue must not reach into the nested spec, which has its own stash.
func TestCronExtrasLeaveTheNestedWorkflowSpecAlone(t *testing.T) {
	wf, err := Decompile([]byte(unmodelledCronSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if strings.Contains(string(wf.CronExtras), "entrypoint") {
		t.Errorf("cronExtras swallowed the nested workflowSpec: %s", wf.CronExtras)
	}
	if wf.Kind != "CronWorkflow" {
		t.Fatalf("kind = %q, want CronWorkflow", wf.Kind)
	}
}

// Argo v4 dropped the singular spec.schedule, and ir.CronConfig.Schedule is only
// ever filled from a one-element schedules list, so a manifest still written the
// v3.5 way had its schedule decoded by nothing and emitted by nothing. It is an
// unmodelled cron key like any other and the general rescue picks it up.
func TestLegacySingularCronScheduleSurvivesRoundTrip(t *testing.T) {
	wf, err := Decompile([]byte(`apiVersion: argoproj.io/v1alpha1
kind: CronWorkflow
metadata:
  name: legacy
spec:
  schedule: "0 3 * * *"
  workflowSpec:
    entrypoint: main
    templates:
    - name: main
      container:
        image: busybox
        command: [echo]
`))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if !strings.Contains(string(out), "schedule: 0 3 * * *") {
		t.Errorf("round-trip dropped the v3.5 spec.schedule, so the cron has nothing to run on:\n%s", out)
	}
}

// A Workflow has no cron spec, so nothing may be stashed for one.
func TestNonCronManifestCarriesNoCronExtras(t *testing.T) {
	wf, err := Decompile([]byte(unmodelledSrc))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.CronExtras) != 0 {
		t.Errorf("a Workflow picked up cronExtras: %s", wf.CronExtras)
	}
}

// Both of these appear in the corpus written as their zero, which the coverage
// walk skips, so that gate would score the manifest clean with either one gone.
func TestCronSuspendAndDeadlineSurviveRoundTrip(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: CronWorkflow
metadata:
  name: paused
spec:
  schedules: ["0 3 * * *"]
  suspend: true
  startingDeadlineSeconds: 3600
  workflowSpec:
    entrypoint: main
    templates:
    - name: main
      container:
        image: busybox
        command: [echo]
`)
	for _, w := range []string{"suspend: true", "startingDeadlineSeconds: 3600"} {
		if !strings.Contains(out, w) {
			t.Errorf("round-trip lost %q, so the cron starts scheduling again on import:\n%s", w, out)
		}
	}
}

// provenByCronTest names the modelled cron keys the corpus cannot vouch for,
// against the test that pins each one instead.
var provenByCronTest = map[string]string{
	"suspend":                 "TestCronSuspendAndDeadlineSurviveRoundTrip",
	"startingDeadlineSeconds": "TestCronSuspendAndDeadlineSurviveRoundTrip",
}

// Naming a key in modelledCronKeys takes it OFF the rescue path: the stash stops
// carrying it and cronSpec is trusted to write it back instead. Nothing checked
// that trust here, so a key listed but never emitted vanishes in silence, which
// is what the spec side already guards against.
func TestEveryModelledCronKeyIsExercised(t *testing.T) {
	used := cronKeysUsedByCorpus(t)
	for k := range modelledCronKeys {
		by, claimed := provenByCronTest[k]
		if used[k] {
			if claimed {
				t.Errorf("modelledCronKeys %q is exercised by the corpus now, so the provenByCronTest entry pointing at %s is stale; delete it and let the corpus carry the proof", k, by)
			}
			continue
		}
		if !claimed {
			t.Errorf("modelledCronKeys claims %q, but no corpus manifest writes it with a value that could go missing and no test pins it.\n"+
				"Listing a key here removes it from the extras rescue, so if cronSpec does not write it back "+
				"the round-trip drops it and nothing notices. Add an example that uses it, or a test that "+
				"asserts it survives and an entry in provenByCronTest naming that test.", k)
		}
	}
}

// cronKeysUsedByCorpus reports which CronWorkflowSpec keys the corpus writes with
// a value the coverage walk would actually miss. A zero is no proof: that walk
// drops it from both sides, so the key can disappear and still score clean.
func cronKeysUsedByCorpus(t *testing.T) map[string]bool {
	t.Helper()
	used := map[string]bool{}
	for _, d := range corpusDocs(t) {
		j, err := yaml.YAMLToJSON(d.data)
		if err != nil {
			t.Fatalf("%s: %v", d.label, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(j, &doc); err != nil {
			t.Fatalf("%s: %v", d.label, err)
		}
		if doc["kind"] != "CronWorkflow" {
			continue
		}
		spec, _ := doc["spec"].(map[string]any)
		for k, v := range spec {
			if !isZero(v) || keptZero(k, v) {
				used[k] = true
			}
		}
	}
	return used
}

// A typo in modelledCronKeys would emit a modelled key twice, once each way.
func TestModelledCronKeysAreRealCronSpecFields(t *testing.T) {
	fields := map[string]bool{}
	rt := reflect.TypeOf(wfv1.CronWorkflowSpec{})
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("json")
		if i := strings.IndexByte(tag, ','); i >= 0 {
			tag = tag[:i]
		}
		if tag != "" && tag != "-" {
			fields[tag] = true
		}
	}
	for k := range modelledCronKeys {
		if !fields[k] {
			t.Errorf("modelledCronKeys has %q, which is not a CronWorkflowSpec field; every key in the set must name one", k)
		}
	}
}
