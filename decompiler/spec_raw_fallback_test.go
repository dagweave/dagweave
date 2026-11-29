// The other half of the extras rescue. decompiler/extras.go carries the spec keys
// the vendored wfv1 types cannot HOLD; these cover the keys wfv1 holds perfectly
// well and the IR then never re-emits, spec.nodeSelector, spec.tolerations,
// spec.securityContext and a dozen more, which decode fine and would then
// evaporate because nothing downstream has anywhere to put them.

package decompiler

import (
	"encoding/json"
	"reflect"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// unmodelledSrc uses eleven spec keys the IR has no field for, alongside two it does.
const unmodelledSrc = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: unmodelled
spec:
  entrypoint: main
  serviceAccountName: runner
  priority: 7
  hostNetwork: true
  dnsPolicy: ClusterFirstWithHostNet
  schedulerName: stork
  podPriorityClassName: high
  shutdown: Stop
  nodeSelector:
    kubernetes.io/arch: amd64
  tolerations:
  - key: dedicated
    operator: Equal
    value: builds
    effect: NoSchedule
  securityContext:
    runAsUser: 8737
    runAsNonRoot: true
  volumeClaimGC:
    strategy: OnWorkflowCompletion
  retryStrategy:
    limit: 3
  hostAliases:
  - ip: 10.0.0.1
    hostnames: [example.internal]
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`

func TestUnmodelledSpecKeysSurviveRoundTrip(t *testing.T) {
	wf, err := Decompile([]byte(unmodelledSrc))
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
	spec := w.Spec

	if got := spec.NodeSelector["kubernetes.io/arch"]; got != "amd64" {
		t.Errorf("spec.nodeSelector = %v, want kubernetes.io/arch: amd64:\n%s", spec.NodeSelector, out)
	}
	if len(spec.Tolerations) != 1 || spec.Tolerations[0].Key != "dedicated" || spec.Tolerations[0].Value != "builds" {
		t.Errorf("spec.tolerations = %+v, want the dedicated=builds toleration:\n%s", spec.Tolerations, out)
	}
	if spec.SecurityContext == nil || spec.SecurityContext.RunAsUser == nil || *spec.SecurityContext.RunAsUser != 8737 {
		t.Errorf("spec.securityContext = %+v, want runAsUser 8737:\n%s", spec.SecurityContext, out)
	}
	if spec.HostNetwork == nil || !*spec.HostNetwork {
		t.Errorf("round-trip dropped spec.hostNetwork: true, so the pods lose the host network:\n%s", out)
	}
	if spec.DNSPolicy == nil || *spec.DNSPolicy != "ClusterFirstWithHostNet" {
		t.Errorf("spec.dnsPolicy = %v, want ClusterFirstWithHostNet:\n%s", spec.DNSPolicy, out)
	}
	if spec.SchedulerName != "stork" {
		t.Errorf("spec.schedulerName = %q, want stork:\n%s", spec.SchedulerName, out)
	}
	if spec.PodPriorityClassName != "high" {
		t.Errorf("spec.podPriorityClassName = %q, want high:\n%s", spec.PodPriorityClassName, out)
	}
	if spec.Shutdown != "Stop" {
		t.Errorf("spec.shutdown = %q, want Stop:\n%s", spec.Shutdown, out)
	}
	if spec.VolumeClaimGC == nil || spec.VolumeClaimGC.Strategy != "OnWorkflowCompletion" {
		t.Errorf("spec.volumeClaimGC = %+v, want OnWorkflowCompletion:\n%s", spec.VolumeClaimGC, out)
	}
	if spec.RetryStrategy == nil || spec.RetryStrategy.Limit == nil || spec.RetryStrategy.Limit.IntValue() != 3 {
		t.Errorf("spec.retryStrategy = %+v, want limit 3:\n%s", spec.RetryStrategy, out)
	}
	if len(spec.HostAliases) != 1 || spec.HostAliases[0].IP != "10.0.0.1" {
		t.Errorf("spec.hostAliases = %+v, want 10.0.0.1:\n%s", spec.HostAliases, out)
	}

	// The typed path still owns what it models, so nothing is written twice.
	var extras map[string]any
	if err := json.Unmarshal(wf.SpecExtras, &extras); err != nil {
		t.Fatalf("unmarshal specExtras: %v", err)
	}
	for _, k := range []string{"entrypoint", "serviceAccountName", "priority", "templates"} {
		if _, dup := extras[k]; dup {
			t.Errorf("specExtras carries %q, which the IR already models: it would be emitted twice", k)
		}
	}
	if spec.ServiceAccountName != "runner" || spec.Priority == nil || *spec.Priority != 7 {
		t.Errorf("the typed emit lost a modelled key: serviceAccountName=%q priority=%v:\n%s", spec.ServiceAccountName, spec.Priority, out)
	}
}

// A CronWorkflow keeps its workflow spec one level down, where the rescue has to follow it.
func TestUnmodelledSpecKeysSurviveInCronWorkflow(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: CronWorkflow
metadata:
  name: nightly
spec:
  schedule: "0 3 * * *"
  workflowSpec:
    entrypoint: main
    nodeSelector:
      disktype: ssd
    templates:
    - name: main
      container:
        image: busybox
        command: [echo]
`
	wf, err := Decompile([]byte(src))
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
	if got := c.Spec.WorkflowSpec.NodeSelector["disktype"]; got != "ssd" {
		t.Errorf("spec.workflowSpec.nodeSelector = %v, want disktype: ssd:\n%s", c.Spec.WorkflowSpec.NodeSelector, out)
	}
}

// provenBySpecTest names the modelled keys no corpus manifest happens to use,
// against the test that pins each one instead. Every other entry leans on the
// corpus: TestCoverageRoundTripLoss scores all 219 manifests clean, so a key the
// corpus exercises cannot be going missing without that test going red.
var provenBySpecTest = map[string]string{
	"priority": "TestUnmodelledSpecKeysSurviveRoundTrip",
}

// Naming a key in modelledSpecKeys takes it OFF the rescue path: the diff stops
// carrying it and the compiler is trusted to re-emit it instead. Nothing checked
// that trust, so a key listed but not actually emitted vanishes in silence, the
// exact shape of the 4.1 regression, and the shape the next Argo bump will retry.
func TestEveryModelledSpecKeyIsExercised(t *testing.T) {
	used := specKeysUsedByCorpus(t)
	for k := range modelledSpecKeys {
		by, claimed := provenBySpecTest[k]
		if used[k] {
			if claimed {
				t.Errorf("modelledSpecKeys %q is exercised by the corpus now, so the provenBySpecTest entry pointing at %s is stale; delete it and let the corpus carry the proof", k, by)
			}
			continue
		}
		if !claimed {
			t.Errorf("modelledSpecKeys claims %q, but no corpus manifest uses it and no test pins it.\n"+
				"Listing a key here removes it from the extras rescue, so if the compiler does not re-emit "+
				"it the round-trip drops it and nothing notices. Add an example that uses it, or a test that "+
				"asserts it survives and an entry in provenBySpecTest naming that test.", k)
		}
	}
}

// specKeysUsedByCorpus reports which spec keys the upstream corpus actually
// writes, reading a CronWorkflow's nested workflowSpec as spec keys too.
func specKeysUsedByCorpus(t *testing.T) map[string]bool {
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
		spec, _ := doc["spec"].(map[string]any)
		if spec == nil {
			continue
		}
		if nested, ok := spec["workflowSpec"].(map[string]any); ok {
			for k := range nested {
				used[k] = true
			}
		}
		for k := range spec {
			used[k] = true
		}
	}
	return used
}

// A typo in modelledSpecKeys would silently move a modelled key onto the verbatim path.
func TestModelledSpecKeysAreRealSpecFields(t *testing.T) {
	fields := map[string]bool{}
	rt := reflect.TypeOf(wfv1.WorkflowSpec{})
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("json")
		for j := 0; j < len(tag); j++ {
			if tag[j] == ',' {
				tag = tag[:j]
				break
			}
		}
		if tag != "" && tag != "-" {
			fields[tag] = true
		}
	}
	for k := range modelledSpecKeys {
		if !fields[k] {
			t.Errorf("modelledSpecKeys has %q, which is not a WorkflowSpec field; every key in the set must name one", k)
		}
	}
}
