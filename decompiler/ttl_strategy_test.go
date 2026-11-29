// Argo's ttlStrategy has three independent dials: secondsAfterCompletion is the
// catch-all, and secondsAfterSuccess / secondsAfterFailure override it per
// outcome. The IR modelled only the first, so importing gc-ttl.yaml kept the
// catch-all and dropped the two overrides, changing how long a failed
// run sticks around for debugging.

package decompiler

import (
	"os"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/compiler"
	"sigs.k8s.io/yaml"
)

func TestTTLStrategySurvivesRoundTrip(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/gc-ttl.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if wf.Settings == nil {
		t.Fatal("import produced no settings at all")
	}
	for _, c := range []struct {
		name string
		got  *int32
		want int32
	}{
		{"ttlSecondsAfterCompletion", wf.Settings.TTLSecondsAfterCompletion, 10},
		{"ttlSecondsAfterSuccess", wf.Settings.TTLSecondsAfterSuccess, 5},
		{"ttlSecondsAfterFailure", wf.Settings.TTLSecondsAfterFailure, 5},
	} {
		if c.got == nil {
			t.Errorf("import dropped %s", c.name)
			continue
		}
		if *c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, *c.got, c.want)
		}
	}

	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	ttl := w.Spec.TTLStrategy
	if ttl == nil {
		t.Fatalf("round-trip dropped ttlStrategy entirely:\n%s", out)
	}
	if ttl.SecondsAfterCompletion == nil || *ttl.SecondsAfterCompletion != 10 {
		t.Errorf("emitted secondsAfterCompletion = %v, want 10:\n%s", ttl.SecondsAfterCompletion, out)
	}
	if ttl.SecondsAfterSuccess == nil || *ttl.SecondsAfterSuccess != 5 {
		t.Errorf("emitted secondsAfterSuccess = %v, want 5:\n%s", ttl.SecondsAfterSuccess, out)
	}
	if ttl.SecondsAfterFailure == nil || *ttl.SecondsAfterFailure != 5 {
		t.Errorf("emitted secondsAfterFailure = %v, want 5:\n%s", ttl.SecondsAfterFailure, out)
	}
}

func TestTTLStrategyOverrideAloneStillEmitsTTL(t *testing.T) {
	const src = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: keep-failures
spec:
  entrypoint: main
  ttlStrategy:
    secondsAfterFailure: 3600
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
	if wf.Settings == nil || wf.Settings.TTLSecondsAfterFailure == nil {
		t.Fatalf("import dropped a lone secondsAfterFailure: settings = %+v", wf.Settings)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	if w.Spec.TTLStrategy == nil || w.Spec.TTLStrategy.SecondsAfterFailure == nil {
		t.Fatalf("a ttlStrategy with only secondsAfterFailure was not emitted:\n%s", out)
	}
}
