package registry

import (
	"encoding/json"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// TestApprovalManualGate: an approval node with no duration compiles to a plain
// suspend template (a manual gate) with no duration parameter.
func TestApprovalManualGate(t *testing.T) {
	b := approval{}
	config := json.RawMessage(`{}`)

	tmpl := b.Template(config)
	if tmpl.Name != "approval" {
		t.Fatalf("template name = %q, want approval", tmpl.Name)
	}
	out, err := yaml.Marshal(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "suspend:") {
		t.Errorf("expected suspend template, got:\n%s", s)
	}
	if strings.Contains(s, "duration") {
		t.Errorf("manual gate must have no duration, got:\n%s", s)
	}

	args, err := b.ConfigArguments(config)
	if err != nil {
		t.Fatal(err)
	}
	if len(args.Parameters) != 0 {
		t.Errorf("manual gate must have no arguments, got %+v", args.Parameters)
	}

	// Config round-trips: the manual variant reconstructs an empty-duration config.
	got, err := b.ConfigFromArguments(wfv1.Template{Name: "approval"}, args)
	if err != nil {
		t.Fatal(err)
	}
	var c approvalConfig
	if err := json.Unmarshal(got, &c); err != nil {
		t.Fatal(err)
	}
	if c.Duration != "" {
		t.Errorf("duration = %q, want empty", c.Duration)
	}
}

// TestApprovalTimedGate: an approval node with a duration compiles to the
// approval-timed variant carrying the duration, and its config round-trips.
func TestApprovalTimedGate(t *testing.T) {
	b := approval{}
	config := json.RawMessage(`{"duration":"1h"}`)

	tmpl := b.Template(config)
	if tmpl.Name != "approval-timed" {
		t.Fatalf("template name = %q, want approval-timed", tmpl.Name)
	}
	out, err := yaml.Marshal(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "suspend:") {
		t.Errorf("expected suspend template, got:\n%s", s)
	}
	if !strings.Contains(s, "duration") {
		t.Errorf("timed gate must reference duration, got:\n%s", s)
	}

	args, err := b.ConfigArguments(config)
	if err != nil {
		t.Fatal(err)
	}
	v, ok := paramValue(args, "duration")
	if !ok || v != "1h" {
		t.Errorf("duration argument = %q (ok=%v), want 1h", v, ok)
	}

	// Config round-trips: the timed variant recovers the duration from the args.
	got, err := b.ConfigFromArguments(tmpl, args)
	if err != nil {
		t.Fatal(err)
	}
	var c approvalConfig
	if err := json.Unmarshal(got, &c); err != nil {
		t.Fatal(err)
	}
	if c.Duration != "1h" {
		t.Errorf("duration = %q, want 1h", c.Duration)
	}
}
