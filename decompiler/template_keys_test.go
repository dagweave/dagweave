// modelledTemplateKeys is a claim about what a name-matched leaf writes back, and
// a wrong claim drops a key in silence. The corpus cannot check it: no upstream
// example names a template the way dagweave does, so every corpus manifest takes
// one of the two paths that re-marshal the source template, and both stay green
// whatever this list says. These fixtures are the proof instead. Each is a
// dagweave-named leaf carrying nothing but modelled keys, read back out of the
// emitted TEXT rather than a second decode through the types that lost the field.

package decompiler

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/registry"
)

// leafFixture is one template whose name resolves to a blueprint, so the round
// trip takes the name match. body is the template's keys, indented four spaces.
type leafFixture struct {
	leaf string
	body string
	want []string
}

// Argo allows a template only one body, so each body gets its own leaf. The
// container leaf carries everything that can sit alongside one.
var modelledTemplateKeyFixtures = []leafFixture{
	{
		leaf: "container-modelled",
		body: `    inputs:
      parameters:
      - name: msg
        value: hello
    outputs:
      parameters:
      - name: out
        valueFrom:
          path: /tmp/out
    metadata:
      labels:
        team: platform
    nodeSelector:
      disktype: ssd
    retryStrategy:
      limit: "3"
      retryPolicy: Always
    memoize:
      key: memo-key
      maxAge: 1h
      cache:
        configMap:
          name: memo-cm
    synchronization:
      mutexes:
      - name: one-builder-at-a-time
    activeDeadlineSeconds: 300
    timeout: 5m
    pendingTimeout: 30s
    podSpecPatch: '{"terminationGracePeriodSeconds":10}'
    podResources:
      requests:
        memory: 100Mi
    resourceClaims:
    - name: accelerator
      resourceClaimTemplateName: example-device-claim-template
    daemon: true
    sidecars:
    - name: sc
      image: nginx
    initContainers:
    - name: ic
      image: busybox
    priorityClassName: high
    schedulerName: custom-scheduler
    tolerations:
    - key: gpu
      operator: Exists
    affinity:
      nodeAffinity:
        requiredDuringSchedulingIgnoredDuringExecution:
          nodeSelectorTerms:
          - matchExpressions:
            - key: kubernetes.io/os
              operator: In
              values: [linux]
    serviceAccountName: runner
    securityContext:
      runAsUser: 1000
    metrics:
      prometheus:
      - name: duration
        help: how long it took
        gauge:
          value: "1"
          realtime: false
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`,
		want: []string{
			"name: container-",
			"value: hello",
			"path: /tmp/out",
			"team: platform",
			"disktype: ssd",
			"retryPolicy: Always",
			"name: memo-cm",
			"name: one-builder-at-a-time",
			"activeDeadlineSeconds: 300",
			"timeout: 5m",
			"pendingTimeout: 30s",
			"terminationGracePeriodSeconds",
			"memory: 100Mi",
			"resourceClaimTemplateName: example-device-claim-template",
			"daemon: true",
			"name: sc",
			"name: ic",
			"priorityClassName: high",
			"schedulerName: custom-scheduler",
			"key: gpu",
			"kubernetes.io/os",
			"serviceAccountName: runner",
			"runAsUser: 1000",
			"help: how long it took",
			"image: busybox",
		},
	},
	{
		leaf: "script-modelled",
		body: `    script:
      image: busybox
      command: [sh]
      source: echo hi
`,
		want: []string{"source: echo hi"},
	},
	{
		leaf: "resource-modelled",
		body: `    resource:
      action: create
      manifest: |
        apiVersion: v1
        kind: ConfigMap
`,
		want: []string{"action: create", "kind: ConfigMap"},
	},
	{
		leaf: "http-modelled",
		body: `    http:
      url: https://example.com/ping
`,
		want: []string{"url: https://example.com/ping"},
	},
	{
		leaf: "data-modelled",
		body: `    data:
      source:
        artifactPaths:
          name: in
          s3:
            bucket: my-bucket
            key: prefix
      transformation:
      - expression: data
`,
		want: []string{"bucket: my-bucket"},
	},
	{
		leaf: "container-set-plain-modelled",
		body: `    containerSet:
      containers:
      - name: only
        image: busybox
        command: [echo]
`,
		want: []string{"containerSet:", "name: only"},
	},
	{
		leaf: "approval-modelled",
		body: `    suspend:
      duration: "60"
`,
		want: []string{"suspend:", "duration:"},
	},
	{
		leaf: "plugin-modelled",
		body: `    plugin:
      hello: {}
`,
		want: []string{"plugin:", "hello:"},
	},
}

// leafManifest wraps a fixture in a one-task workflow.
func leafManifest(f leafFixture) string {
	return `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: template-keys
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: ` + f.leaf + `
  - name: ` + f.leaf + `
` + f.body
}

// A fixture that fell through to a raw passthrough would keep its keys the boring
// way and prove nothing, so the typed node and the empty rescue are the real
// assertions here.
func TestModelledTemplateKeysSurviveOnADagweaveNamedLeaf(t *testing.T) {
	for _, f := range modelledTemplateKeyFixtures {
		t.Run(f.leaf, func(t *testing.T) {
			if _, ok := registry.BlueprintForTemplate(f.leaf); !ok {
				t.Fatalf("%q resolves to no blueprint, so this takes the structural path and proves nothing", f.leaf)
			}
			src := leafManifest(f)
			wf, err := Decompile([]byte(src))
			if err != nil {
				t.Fatalf("decompile: %v", err)
			}
			if len(wf.Nodes) != 1 {
				t.Fatalf("got %d nodes, want the one leaf", len(wf.Nodes))
			}
			if wf.Nodes[0].TypeID == registry.RawTemplateTypeID {
				t.Fatalf("the leaf imported as a raw passthrough, which carries every key verbatim and proves nothing")
			}
			if ex := wf.TemplateExtras[f.leaf]; len(ex) > 0 {
				t.Errorf("the rescue picked up %s, so those keys are not modelled after all", ex)
			}
			out := roundTrip(t, src)
			for _, w := range f.want {
				if !strings.Contains(out, w) {
					t.Errorf("round-trip lost %q, which modelledTemplateKeys promised the typed emit writes back:\n%s", w, out)
				}
			}
		})
	}
}

// Listing a key in modelledTemplateKeys takes it off the rescue and trusts the
// typed emit to write it back instead. Nothing upstream can check that trust, so
// every entry has to be a key one of the fixtures puts on a dagweave-named leaf
// and gets back.
func TestEveryModelledTemplateKeyIsExercised(t *testing.T) {
	exercised := map[string]bool{}
	for _, f := range modelledTemplateKeyFixtures {
		for _, k := range fixtureTemplateKeys(t, f) {
			exercised[k] = true
		}
	}
	for k := range modelledTemplateKeys {
		if !exercised[k] {
			t.Errorf("modelledTemplateKeys claims %q, but no fixture writes it on a dagweave-named leaf.\n"+
				"Listing a key here removes it from the extras rescue, so if the blueprint body and the Advanced "+
				"block do not write it back the round-trip drops it and nothing notices. The corpus cannot stand in "+
				"for this, since no upstream manifest reaches the name match. Add the key to a fixture in "+
				"modelledTemplateKeyFixtures with something to look for in the emitted text.", k)
		}
	}
	for k := range exercised {
		if !modelledTemplateKeys[k] {
			t.Errorf("a fixture writes %q, which modelledTemplateKeys does not list, so the rescue is carrying it and "+
				"the fixture proves nothing about the typed emit; drop it from the fixture or add it to the set", k)
		}
	}
}

// fixtureTemplateKeys reads back the keys a fixture actually writes on its leaf.
func fixtureTemplateKeys(t *testing.T, f leafFixture) []string {
	t.Helper()
	var doc struct {
		Spec struct {
			Templates []map[string]any `json:"templates"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal([]byte(leafManifest(f)), &doc); err != nil {
		t.Fatalf("%s: parse fixture: %v", f.leaf, err)
	}
	for _, tmpl := range doc.Spec.Templates {
		if tmpl["name"] != f.leaf {
			continue
		}
		keys := make([]string, 0, len(tmpl))
		for k := range tmpl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return keys
	}
	t.Fatalf("%s: fixture has no template by that name", f.leaf)
	return nil
}

// A name that is not a Template field takes nothing off the rescue, and looks
// from the set like it does.
func TestModelledTemplateKeysAreRealTemplateFields(t *testing.T) {
	fields := map[string]bool{}
	rt := reflect.TypeOf(wfv1.Template{})
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("json")
		if j := strings.IndexByte(tag, ','); j >= 0 {
			tag = tag[:j]
		}
		if tag != "" && tag != "-" {
			fields[tag] = true
		}
	}
	for k := range modelledTemplateKeys {
		if !fields[k] {
			t.Errorf("modelledTemplateKeys has %q, which is not a Template field; every key in the set must name one", k)
		}
	}
}

// hostAliases predates 4.1 by years and is nobody's idea of an exotic key. Under
// a foreign name it survives, because the faithfulness gate demotes that leaf to
// a raw passthrough. Under a name dagweave emits there is no gate to catch it.
func TestUnmodelledTemplateKeysSurviveOnADagweaveNamedLeaf(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: unmodelled-keys
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: container-unmodelled
  - name: container-unmodelled
    hostAliases:
    - ip: 10.0.0.1
      hostnames: [db.internal]
    automountServiceAccountToken: false
    parallelism: 2
    executor:
      serviceAccountName: executor-sa
    volumes:
    - name: scratch
      emptyDir: {}
    archiveLocation:
      archiveLogs: true
    synchronization:
      mutexes:
      - name: single-writer
    container:
      image: busybox
      command: [echo]
`)
	for _, w := range []string{
		"ip: 10.0.0.1",
		"db.internal",
		"automountServiceAccountToken: false",
		"parallelism: 2",
		"serviceAccountName: executor-sa",
		"name: scratch",
		"archiveLogs: true",
		"name: single-writer",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("round-trip lost %q from a leaf named the way dagweave names its own:\n%s", w, out)
		}
	}
}

// A leaf absorbed into a subflow is renamed inside a scope the extras merge has
// to be told about, so the same key one level down is its own question.
func TestUnmodelledTemplateKeysSurviveOnANestedNamedLeaf(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: nested-unmodelled
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: outer
        template: inner-dag
  - name: inner-dag
    dag:
      tasks:
      - name: a
        template: container-nested
  - name: container-nested
    hostAliases:
    - ip: 10.0.0.1
      hostnames: [db.internal]
    container:
      image: busybox
      command: [echo]
`)
	for _, w := range []string{"ip: 10.0.0.1", "db.internal"} {
		if !strings.Contains(out, w) {
			t.Errorf("round-trip lost %q from a dagweave-named leaf inside a subflow:\n%s", w, out)
		}
	}
}

// podResources is only PART modelled: ir.Resources holds cpu and memory and
// nothing else, so a device request has nowhere to go and the key falls back to
// the rescue, the way the spec side already does one level up.
func TestUnrepresentablePodResourcesSurviveOnADagweaveNamedLeaf(t *testing.T) {
	out := roundTrip(t, `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: gpu-budget
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: container-gpu
  - name: container-gpu
    podResources:
      requests:
        nvidia.com/gpu: "1"
        memory: 100Mi
    container:
      image: busybox
      command: [echo]
`)
	for _, w := range []string{"nvidia.com/gpu:", "memory: 100Mi"} {
		if !strings.Contains(out, w) {
			t.Errorf("round-trip lost %q, so the pod starts without its device:\n%s", w, out)
		}
	}
}
