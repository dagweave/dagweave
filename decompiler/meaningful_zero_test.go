// The extras rescue drops a zero because an omitempty round trip cannot tell one
// from unset, which is right until Argo defaults the key to something other than
// zero. Then the zero is the whole message and dropping it flips the behaviour.
// meaningfulZeroKeys (decompiler/extras.go) names those keys for both the rescue
// and the coverage walk. No upstream corpus example writes
// spec.automountServiceAccountToken, so the harness cannot reach this on its own
// and the fixture is inline.

package decompiler

import (
	"reflect"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// Argo mounts the service account token unless the manifest says otherwise, so
// the false is the entire instruction and there is no default to fall back on.
func TestFalseSurvivesWhereArgoDefaultsToTrue(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: no-token
spec:
  entrypoint: main
  automountServiceAccountToken: false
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

	// Absent is not the same answer: Argo would mount the token again.
	if !strings.Contains(string(out), "automountServiceAccountToken: false") {
		t.Errorf("round-trip dropped spec.automountServiceAccountToken: false, so the pods get the token back:\n%s", out)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("parse compiled output: %v\n%s", err, out)
	}
	if w.Spec.AutomountServiceAccountToken == nil {
		t.Fatalf("spec.automountServiceAccountToken is unset in the output:\n%s", out)
	}
	if *w.Spec.AutomountServiceAccountToken {
		t.Errorf("spec.automountServiceAccountToken came back true:\n%s", out)
	}
}

// A null really is unset, so it must not be dragged back out as an explicit null.
func TestNullIsStillTreatedAsUnset(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: null-token
spec:
  entrypoint: main
  automountServiceAccountToken: null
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
	if strings.Contains(string(wf.SpecExtras), "automountServiceAccountToken") {
		t.Errorf("a null was rescued as if it were a written zero: %s", wf.SpecExtras)
	}
}

// The rescue and the coverage walk have to agree, or a key can be dropped by one
// while the other reports the round trip clean.
func TestCoverageWalkReadsTheSameMeaningfulZeros(t *testing.T) {
	for key := range meaningfulZeroKeys {
		out := map[string]bool{}
		flattenPaths("spec", map[string]any{key: false}, out)
		if !out["spec."+key] {
			t.Errorf("the coverage walk skips a zero at %q that the rescue keeps", key)
		}
	}
	// And a key that is not on the list still gets the plain isZero treatment.
	out := map[string]bool{}
	flattenPaths("spec", map[string]any{"hostNetwork": false}, out)
	if out["spec.hostNetwork"] {
		t.Error("the coverage walk recorded hostNetwork: false, which is Argo's own default")
	}
}

// A typo would silently switch the key off, and nothing else would notice.
func TestMeaningfulZeroKeysAreRealArgoFields(t *testing.T) {
	fields := map[string]bool{}
	seen := map[reflect.Type]bool{}
	collectJSONNames(reflect.TypeOf(wfv1.Workflow{}), fields, seen)
	collectJSONNames(reflect.TypeOf(wfv1.CronWorkflow{}), fields, seen)
	for k := range meaningfulZeroKeys {
		if !fields[k] {
			t.Errorf("meaningfulZeroKeys has %q, which names no field in the Argo manifest types", k)
		}
	}
}

// collectJSONNames records every json field name reachable from t, at any depth.
func collectJSONNames(t reflect.Type, out map[string]bool, seen map[reflect.Type]bool) {
	for t.Kind() == reflect.Ptr || t.Kind() == reflect.Slice || t.Kind() == reflect.Map || t.Kind() == reflect.Array {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return
	}
	seen[t] = true
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		name := f.Tag.Get("json")
		if i := strings.IndexByte(name, ','); i >= 0 {
			name = name[:i]
		}
		if name != "" && name != "-" {
			out[name] = true
		}
		collectJSONNames(f.Type, out, seen)
	}
}
