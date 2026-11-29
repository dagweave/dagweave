// An Argo controller configured templateReferencing: Strict or Secure refuses a
// submitted Workflow that sets any spec field outside a short allow-list when
// that Workflow carries a workflowTemplateRef. Nothing in dagweave knows the
// setting exists, so this measures the gap: each case
// runs the real dispatch mutators in dispatchRun's order and lists the top-level
// spec keys such a controller would refuse.

package api

import (
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// argoUserOverrideAllowlist is every top-level Workflow spec field a user may set
// on a workflow that references a template, when the controller runs
// templateReferencing: Strict or Secure. Copied from allowedUserOverrideFields in
// argo-workflows v4.1.0 workflow/util/merge.go (Go names there, the YAML names
// we emit here), which Argo's own docs/workflow-restrictions.md lists identically.
// An operator can widen it with WORKFLOW_USER_OVERRIDE_ALLOWLIST; the stock list
// is what dagweave has to assume.
var argoUserOverrideAllowlist = map[string]bool{
	"arguments":             true,
	"entrypoint":            true,
	"shutdown":              true,
	"suspend":               true,
	"activeDeadlineSeconds": true,
	"priority":              true,
	"ttlStrategy":           true,
	"podGC":                 true,
	"volumeClaimGC":         true,
	"archiveLogs":           true,
	"workflowMetadata":      true,
	"workflowTemplateRef":   true,
	"metrics":               true,
	"artifactGC":            true,
}

// dispatchManifest runs an IR through the same sequence dispatchRun does:
// forceWorkflowKind, Compile, nameRunManifest, injectRunPodLabels,
// mergeRunParameters, injectRunIdentity. An empty serviceAccount is a dispatch to
// a team that has approved no run identity, which is every dispatch until one does.
func dispatchManifest(t *testing.T, irJSON, serviceAccount string) []byte {
	t.Helper()
	runIR, err := forceWorkflowKind([]byte(irJSON))
	if err != nil {
		t.Fatalf("forceWorkflowKind: %v", err)
	}
	manifest, err := compiler.Compile(runIR)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	manifest, err = nameRunManifest(manifest, "run-1")
	if err != nil {
		t.Fatalf("nameRunManifest: %v", err)
	}
	manifest, err = injectRunPodLabels(manifest, "wf-abc", "owner-1")
	if err != nil {
		t.Fatalf("injectRunPodLabels: %v", err)
	}
	manifest, err = mergeRunParameters(manifest, map[string]string{"greeting": "hello"})
	if err != nil {
		t.Fatalf("mergeRunParameters: %v", err)
	}
	manifest, err = injectRunIdentity(manifest, serviceAccount, "run-1")
	if err != nil {
		t.Fatalf("injectRunIdentity: %v", err)
	}
	return manifest
}

// refusedSpecKeys returns the manifest's top-level spec keys that are not on
// Argo's allow-list, sorted. A manifest with no workflowTemplateRef fails the
// test, since the restriction only applies to one that has it.
func refusedSpecKeys(t *testing.T, manifest []byte) []string {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatalf("parse manifest: %v\n%s", err, manifest)
	}
	spec, _ := doc["spec"].(map[string]any)
	if spec == nil {
		t.Fatalf("manifest has no spec:\n%s", manifest)
	}
	if _, ok := spec["workflowTemplateRef"]; !ok {
		t.Fatalf("manifest carries no workflowTemplateRef, so the allow-list does not apply:\n%s", manifest)
	}
	var refused []string
	for k := range spec {
		if !argoUserOverrideAllowlist[k] {
			refused = append(refused, k)
		}
	}
	sort.Strings(refused)
	return refused
}

// refOnlyIR is a workflow whose whole body is a reference: no nodes, no local
// templates, no settings beyond the ref. Whatever this dispatch emits outside the
// allow-list, dagweave added on its own.
const refOnlyIR = `{
  "workflowId": "wf-abc",
  "name": "ref-only",
  "kind": "Workflow",
  "settings": {"workflowTemplateRef": {"name": "backing-template"}},
  "nodes": [],
  "edges": []
}`

// everySettingIR turns on every workflow setting the canvas can carry, alongside
// the ref, so applySettings' whole spec-writing surface shows up at once.
const everySettingIR = `{
  "workflowId": "wf-abc",
  "name": "every-setting",
  "kind": "Workflow",
  "params": [{"name": "greeting", "value": "hi"}],
  "settings": {
    "workflowTemplateRef": {"name": "backing-template"},
    "serviceAccountName": "builder",
    "parallelism": 4,
    "priority": 3,
    "podResources": {"cpuRequest": "1", "memoryRequest": "256Mi"},
    "semaphore": {"configMap": "locks", "key": "one-at-a-time"},
    "mutex": {"name": "single"},
    "ttlSecondsAfterCompletion": 600,
    "activeDeadlineSeconds": 3600,
    "podGC": {"strategy": "OnWorkflowCompletion"},
    "podSpecPatch": "{\"terminationGracePeriodSeconds\":10}",
    "onExit": "cleanup",
    "hooks": [{"event": "running", "template": "notify"}],
    "templateDefaults": "retryStrategy:\n  limit: 2\n",
    "metrics": "prometheus:\n- name: duration\n  gauge:\n    value: \"1\"\n    realtime: false\n",
    "imagePullSecrets": ["regcred"],
    "artifactRepositoryRef": {"configMap": "artifacts", "key": "default"},
    "artifactGCStrategy": "OnWorkflowDeletion",
    "archiveLogs": true,
    "dnsConfig": {"nameservers": ["1.1.1.1"]},
    "podDisruptionBudget": {"minAvailable": "1"},
    "podMetadata": {"labels": {"team": "blue"}},
    "workflowMetadata": {"labels": {"tier": "gold"}},
    "volumes": [{"name": "work", "source": {"emptyDir": {}}}],
    "volumeClaimTemplates": [{"name": "cache", "spec": {"accessModes": ["ReadWriteOnce"]}}]
  },
  "nodes": [],
  "edges": []
}`

// localTemplatesIR is an imported Workflow that references a template and still
// carries local templates of its own, one of them named by spec.onExit. It never
// reaches a dispatch: the compiler refuses the pair, so the only thing left to
// measure is that refusal.
const localTemplatesIR = `{
  "workflowId": "wf-abc",
  "name": "ref-with-local",
  "kind": "Workflow",
  "settings": {"workflowTemplateRef": {"name": "backing-template"}, "onExit": "cleanup"},
  "rawTemplates": [
    {"name": "cleanup", "container": {"image": "alpine:latest", "command": ["echo", "bye"]}}
  ],
  "nodes": [],
  "edges": []
}`

// specExtrasIR carries spec keys the IR does not model. decompiler/extras.go
// rescues those verbatim at import and compiler/extras.go merges them straight
// back onto the emitted spec, so the emitted key set has no ceiling: anything the
// user's own manifest had rides through untouched.
const specExtrasIR = `{
  "workflowId": "wf-abc",
  "name": "rescued-keys",
  "kind": "Workflow",
  "settings": {"workflowTemplateRef": {"name": "backing-template"}},
  "specExtras": {"nodeSelector": {"disktype": "ssd"}, "hostNetwork": true},
  "nodes": [],
  "edges": []
}`

// The definitive list, per dispatch shape. A key here is one an Argo controller in
// Strict/Secure mode refuses outright, taking the whole run with it.
func TestDispatchedRefWorkflowSpecKeysOutsideAllowlist(t *testing.T) {
	cases := []struct {
		name           string
		ir             string
		serviceAccount string
		want           []string
	}{
		// injectRunPodLabels writes spec.podMetadata on every dispatch.
		{
			name: "reference only, no run identity",
			ir:   refOnlyIR,
			want: []string{"podMetadata"},
		},
		// injectRunIdentity adds spec.serviceAccountName once a team approves a spec.
		{
			name:           "reference only, run identity approved",
			ir:             refOnlyIR,
			serviceAccount: "dagweave-run-1",
			want:           []string{"podMetadata", "serviceAccountName"},
		},
		// applySettings' whole spec-writing surface at once.
		{
			name: "every workflow setting set",
			ir:   everySettingIR,
			want: []string{
				"artifactRepositoryRef",
				"dnsConfig",
				"hooks",
				"imagePullSecrets",
				"onExit",
				"parallelism",
				"podDisruptionBudget",
				"podMetadata",
				"podResources",
				"podSpecPatch",
				"serviceAccountName",
				"synchronization",
				"templateDefaults",
				"volumeClaimTemplates",
				"volumes",
			},
		},
		// mergeExtras merges rescued keys in verbatim, so this list has no ceiling.
		{
			name: "unmodelled keys rescued from the imported manifest",
			ir:   specExtrasIR,
			want: []string{"hostNetwork", "nodeSelector", "podMetadata"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := refusedSpecKeys(t, dispatchManifest(t, c.ir, c.serviceAccount))
			t.Logf("refused by a templateReferencing Strict/Secure controller: %s", strings.Join(got, " "))
			if strings.Join(got, " ") != strings.Join(c.want, " ") {
				t.Errorf("spec keys outside the allow-list =\n  %v\nwant\n  %v", got, c.want)
			}
		})
	}
}

// spec.templates alongside a workflowTemplateRef is not merely off the allow-list:
// argo-workflows v4.1.0 workflow/validate/validate.go WorkflowTemplateRefFields
// refuses it in every mode, with no templateReferencing setting involved, so no
// controller would take it. The compile stops at the same place the API server
// would, with a message that names the setting to clear.
func TestLocalTemplatesBehindRefNeverReachDispatch(t *testing.T) {
	runIR, err := forceWorkflowKind([]byte(localTemplatesIR))
	if err != nil {
		t.Fatalf("forceWorkflowKind: %v", err)
	}
	manifest, err := compiler.Compile(runIR)
	if err == nil {
		t.Fatalf("the dispatch compiled a manifest every controller refuses:\n%s", manifest)
	}
	t.Logf("%v", err)
	for _, want := range []string{"backing-template", "cleanup", "Advanced"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
}

// Both refusals reach the run's message with dagweave's half of the explanation
// attached, and nothing else is touched.
func TestExplainArgoRefusal(t *testing.T) {
	strict := "fields [PodMetadata ServiceAccountName] " + argoStrictOverrideRefusal
	got := explainArgoRefusal(strict)
	t.Logf("%s", got)
	if !strings.HasPrefix(got, strict) {
		t.Errorf("the controller's own words were altered:\n%s", got)
	}
	if !strings.Contains(got, "WORKFLOW_USER_OVERRIDE_ALLOWLIST") || !strings.Contains(got, "log correlation") {
		t.Errorf("the message does not say where the fields came from or what to do:\n%s", got)
	}

	got = explainArgoRefusal(argoRefTemplatesRefusal)
	t.Logf("%s", got)
	if !strings.Contains(got, "remove the reference") {
		t.Errorf("the templates refusal was left unexplained:\n%s", got)
	}

	plain := "pod deleted during operation"
	if explainArgoRefusal(plain) != plain {
		t.Errorf("an unrelated message was rewritten: %q", explainArgoRefusal(plain))
	}
}
