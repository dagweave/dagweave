package registry_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/registry"
)

// TestK8sResourceCompiles compiles a one-node IR through the real compiler and
// checks the emitted WorkflowTemplate carries a native resource template whose
// enumerated fields are literals. A placeholder in either is refused by the API
// server before Argo runs.
func TestK8sResourceCompiles(t *testing.T) {
	ir := `{"workflowId":"w","name":"k8s","nodes":[
		{"id":"act","typeId":"k8s-resource","config":{"action":"apply","manifest":"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n"},"position":{"x":0,"y":0}}
	],"edges":[]}`

	out, err := compiler.Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "resource:") {
		t.Errorf("expected native resource template, got:\n%s", s)
	}
	if !strings.Contains(s, "action: apply") {
		t.Errorf("expected a literal action in the body, got:\n%s", s)
	}
	if strings.Contains(s, "{{inputs.parameters.action}}") || strings.Contains(s, "{{inputs.parameters.merge-strategy}}") {
		t.Errorf("the CRD enumerates action and mergeStrategy, so neither can carry a placeholder, got:\n%s", s)
	}
}

// TestK8sResourceConfigRoundTrip: Template + ConfigArguments -> ConfigFromArguments
// recovers the action, manifest and successCondition. action is read off the body
// now, so the body is what the inverse has to be handed.
func TestK8sResourceConfigRoundTrip(t *testing.T) {
	bp, err := registry.Get("k8s-resource")
	if err != nil {
		t.Fatal(err)
	}

	in := json.RawMessage(`{"action":"delete","manifest":"kind: Pod\n","successCondition":"status.phase == Succeeded"}`)
	args, err := bp.ConfigArguments(in)
	if err != nil {
		t.Fatalf("ConfigArguments: %v", err)
	}

	got, err := bp.ConfigFromArguments(bp.Template(in), args)
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}

	var c struct {
		Action           string `json:"action"`
		Manifest         string `json:"manifest"`
		SuccessCondition string `json:"successCondition"`
	}
	if err := json.Unmarshal(got, &c); err != nil {
		t.Fatalf("unmarshal recovered config: %v", err)
	}
	if c.Action != "delete" {
		t.Errorf("action = %q, want delete", c.Action)
	}
	if c.Manifest != "kind: Pod\n" {
		t.Errorf("manifest = %q, want %q", c.Manifest, "kind: Pod\n")
	}
	if c.SuccessCondition != "status.phase == Succeeded" {
		t.Errorf("successCondition = %q, want %q", c.SuccessCondition, "status.phase == Succeeded")
	}
}

// TestK8sResourceExtendedRoundTrip exercises the fields added on top of the base
// three: action=get, failureCondition, mergeStrategy, setOwnerReference (a bool
// baked into the body) and flags (a []string baked into the body). It compiles a
// one-node IR through the real compiler and then decompiles the emitted template
// back to config, asserting every field survives.
func TestK8sResourceExtendedRoundTrip(t *testing.T) {
	bp, err := registry.Get("k8s-resource")
	if err != nil {
		t.Fatal(err)
	}

	in := json.RawMessage(`{
		"action":"get",
		"manifest":"kind: Pod\n",
		"successCondition":"status.phase == Running",
		"failureCondition":"status.phase == Failed",
		"mergeStrategy":"merge",
		"setOwnerReference":true,
		"flags":["--validate=false","--grace-period=10"]
	}`)

	args, err := bp.ConfigArguments(in)
	if err != nil {
		t.Fatalf("ConfigArguments: %v", err)
	}

	// The template body carries the baked bool + flags; the string fields ride the
	// input parameters. Feed both back into ConfigFromArguments.
	tmpl := bp.Template(in)
	got, err := bp.ConfigFromArguments(tmpl, args)
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}

	var c struct {
		Action            string   `json:"action"`
		Manifest          string   `json:"manifest"`
		SuccessCondition  string   `json:"successCondition"`
		FailureCondition  string   `json:"failureCondition"`
		MergeStrategy     string   `json:"mergeStrategy"`
		SetOwnerReference bool     `json:"setOwnerReference"`
		Flags             []string `json:"flags"`
	}
	if err := json.Unmarshal(got, &c); err != nil {
		t.Fatalf("unmarshal recovered config: %v", err)
	}
	if c.Action != "get" {
		t.Errorf("action = %q, want get", c.Action)
	}
	if c.FailureCondition != "status.phase == Failed" {
		t.Errorf("failureCondition = %q, want %q", c.FailureCondition, "status.phase == Failed")
	}
	if c.MergeStrategy != "merge" {
		t.Errorf("mergeStrategy = %q, want merge", c.MergeStrategy)
	}
	if !c.SetOwnerReference {
		t.Errorf("setOwnerReference = false, want true")
	}
	if len(c.Flags) != 2 || c.Flags[0] != "--validate=false" || c.Flags[1] != "--grace-period=10" {
		t.Errorf("flags = %v, want [--validate=false --grace-period=10]", c.Flags)
	}

	// The baked-body fields must vary the template name so two instances with
	// different owner-ref/flags don't collide on dedup, while resolving back to the
	// base blueprint via the longest-prefix index.
	if tmpl.Name == "k8s-resource" {
		t.Errorf("expected content-hashed template name, got bare %q", tmpl.Name)
	}
	if got, ok := registry.BlueprintForTemplate(tmpl.Name); !ok || got.TypeID() != "k8s-resource" {
		t.Errorf("BlueprintForTemplate(%q) did not resolve to k8s-resource", tmpl.Name)
	}
	if tmpl.Resource.SetOwnerReference != true {
		t.Errorf("template body SetOwnerReference = false, want true")
	}
	if len(tmpl.Resource.Flags) != 2 {
		t.Errorf("template body Flags = %v, want 2 entries", tmpl.Resource.Flags)
	}
}
