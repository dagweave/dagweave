// The entrypoint's dag or steps template is the one nothing re-marshals and
// nothing name-matches: its body flattens into canvas nodes on the way in and the
// compiler builds a fresh wrapper from them on the way out. A full typed decode of
// it says nothing about what comes back, so modelledEntrypointKeys is the claim
// and these fixtures are what hold it, read out of the emitted TEXT rather than a
// second decode through the types that lost the field.

package decompiler

import (
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/registry"
)

// entrypointFixture is one orchestration template, given as the keys under it,
// indented four spaces. want is what the round trip has to put back.
type entrypointFixture struct {
	name string
	body string
	want []string
}

// A template gets one body, so dag and steps need a fixture each.
var modelledEntrypointKeyFixtures = []entrypointFixture{
	{
		name: "dag",
		body: `    inputs:
      parameters:
      - name: msg
        value: hello
    outputs:
      parameters:
      - name: out
        valueFrom:
          parameter: '{{tasks.a.outputs.result}}'
    metadata:
      labels:
        team: platform
    parallelism: 2
    failFast: true
    metrics:
      prometheus:
      - name: duration
        help: how long it took
        gauge:
          value: "1"
          realtime: false
    dag:
      target: a
      failFast: false
      tasks:
      - name: a
        template: work
`,
		want: []string{
			"name: main",
			"value: hello",
			"{{tasks.a.outputs.result}}",
			"team: platform",
			"parallelism: 2",
			"failFast: true",
			"help: how long it took",
			"target: a",
			"failFast: false",
			"name: a",
		},
	},
	{
		name: "steps",
		body: `    steps:
    - - name: a
        template: work
`,
		want: []string{"name: main", "steps:", "name: a"},
	},
}

// entrypointManifest wraps a fixture around one foreign leaf.
func entrypointManifest(f entrypointFixture) string {
	return `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: entrypoint-keys
spec:
  entrypoint: main
  templates:
  - name: main
` + f.body + `  - name: work
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`
}

// The empty rescue is half the assertion: a key the rescue carried would come back
// whatever the wrapper did with it, and prove nothing about the wrapper.
func TestModelledEntrypointKeysSurviveTheGraphRebuild(t *testing.T) {
	for _, f := range modelledEntrypointKeyFixtures {
		t.Run(f.name, func(t *testing.T) {
			if _, ok := registry.BlueprintForTemplate("main"); ok {
				t.Fatal(`"main" resolves to a blueprint, so this takes the name match and proves nothing`)
			}
			src := entrypointManifest(f)
			wf, err := Decompile([]byte(src))
			if err != nil {
				t.Fatalf("decompile: %v", err)
			}
			if ex := wf.TemplateExtras["main"]; len(ex) > 0 {
				t.Errorf("the rescue picked up %s, so those keys are not modelled after all", ex)
			}
			out := roundTrip(t, src)
			for _, w := range f.want {
				if !strings.Contains(out, w) {
					t.Errorf("round-trip lost %q, which modelledEntrypointKeys promised the wrapper writes back:\n%s", w, out)
				}
			}
		})
	}
}

// Listing a key in modelledEntrypointKeys takes it off the rescue and trusts the
// synthesized wrapper to write it back instead. The corpus cannot stand in for
// that: it was clean on every manifest while retryStrategy went missing, because a
// key nothing writes and nothing rescues leaves no trace to score.
func TestEveryModelledEntrypointKeyIsExercised(t *testing.T) {
	exercised := map[string]bool{}
	for _, f := range modelledEntrypointKeyFixtures {
		for _, k := range fixtureEntrypointKeys(t, f) {
			exercised[k] = true
		}
	}
	for k := range modelledEntrypointKeys {
		if !exercised[k] {
			t.Errorf("modelledEntrypointKeys claims %q, but no fixture puts it on an orchestration template.\n"+
				"Listing a key here removes it from the extras rescue, so if the wrapper the compiler synthesizes "+
				"does not write it back the round-trip drops it in silence. Add it to a fixture in "+
				"modelledEntrypointKeyFixtures with something to look for in the emitted text.", k)
		}
	}
	for k := range exercised {
		if !modelledEntrypointKeys[k] {
			t.Errorf("a fixture writes %q, which modelledEntrypointKeys does not list, so the rescue is carrying it "+
				"and the fixture proves nothing about the wrapper; drop it from the fixture or add it to the set", k)
		}
	}
}

// fixtureEntrypointKeys reads back the keys a fixture actually writes.
func fixtureEntrypointKeys(t *testing.T, f entrypointFixture) []string {
	t.Helper()
	var doc struct {
		Spec struct {
			Templates []map[string]any `json:"templates"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal([]byte(entrypointManifest(f)), &doc); err != nil {
		t.Fatalf("%s: parse fixture: %v", f.name, err)
	}
	for _, tmpl := range doc.Spec.Templates {
		if tmpl["name"] != "main" {
			continue
		}
		keys := make([]string, 0, len(tmpl))
		for k := range tmpl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return keys
	}
	t.Fatalf("%s: fixture has no entrypoint template", f.name)
	return nil
}

// retryStrategy on a dag template retries the whole DAG. Upstream's
// test/e2e/testdata/retry-workflow-with-continueon.yaml at v4.1.0 is where this
// was found: it came back without one and nothing said so. The rest are knobs the
// IR has no field for either, on the one template the compiler rebuilds.
func TestUnmodelledEntrypointKeysSurviveTheGraphRebuild(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: retry-the-whole-dag
spec:
  entrypoint: dag
  templates:
  - name: dag
    retryStrategy:
      limit: 2
      retryPolicy: OnError
    timeout: 5m
    activeDeadlineSeconds: 300
    serviceAccountName: runner
    nodeSelector:
      disktype: ssd
    podSpecPatch: '{"terminationGracePeriodSeconds":10}'
    tolerations:
    - key: gpu
      operator: Exists
    dag:
      failFast: false
      tasks:
      - name: success
        template: node-to-exit
      - name: failure
        template: node-to-exit
        dependencies: [success]
  - name: node-to-exit
    container:
      image: argoproj/argosay:v2
      args: ["exit", "0"]
`)
	for _, w := range []string{
		"retryPolicy: OnError",
		"limit: 2",
		"timeout: 5m",
		"activeDeadlineSeconds: 300",
		"serviceAccountName: runner",
		"disktype: ssd",
		"terminationGracePeriodSeconds",
		"key: gpu",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("round-trip lost %q from the orchestration template, which changes what the workflow does:\n%s", w, out)
		}
	}
}

// An entrypoint whose name also resolves to a blueprint must take the entrypoint
// filter, not the leaf filter, which lists neither dag nor steps: otherwise the whole
// source body is rescued and merged back over the one the canvas just rebuilt.
func TestBlueprintNamedEntrypointTakesTheEntrypointFilter(t *testing.T) {
	src := `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: approval-named-entrypoint
spec:
  entrypoint: approval
  templates:
  - name: approval
    retryStrategy:
      limit: 2
    steps:
    - - name: a
        template: work
  - name: work
    container:
      image: busybox
      command: [echo]
`
	if _, ok := registry.BlueprintForTemplate("approval"); !ok {
		t.Fatal(`"approval" resolves to no blueprint, so this no longer reaches the collision`)
	}
	wf, err := Decompile([]byte(src))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	ex := string(wf.TemplateExtras["approval"])
	if strings.Contains(ex, `"steps"`) {
		t.Errorf("the rescue took a stale copy of the source steps: %s", ex)
	}
	if !strings.Contains(ex, `"retryStrategy"`) {
		t.Errorf("the rescue skipped retryStrategy, which the wrapper does not write back: %s", ex)
	}
}
