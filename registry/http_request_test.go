package registry_test

import (
	"encoding/json"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/registry"
)

// TestHTTPRequestCompiles compiles a one-node IR through the real compiler and
// checks the emitted WorkflowTemplate carries a native http template with the
// parameterized url.
func TestHTTPRequestCompiles(t *testing.T) {
	ir := `{"workflowId":"w","name":"http","nodes":[
		{"id":"call","typeId":"http-request","config":{"url":"https://example.com/api","method":"POST","body":"hi"},"position":{"x":0,"y":0}}
	],"edges":[]}`

	out, err := compiler.Compile([]byte(ir))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "http:") {
		t.Errorf("expected native http template, got:\n%s", s)
	}
	if !strings.Contains(s, "{{inputs.parameters.url}}") {
		t.Errorf("expected parameterized url, got:\n%s", s)
	}
	if !strings.Contains(s, "https://example.com/api") {
		t.Errorf("expected url argument, got:\n%s", s)
	}
}

// TestHTTPRequestConfigRoundTrip: ConfigArguments -> ConfigFromArguments recovers
// the parameterized url/method/body.
func TestHTTPRequestConfigRoundTrip(t *testing.T) {
	bp, err := registry.Get("http-request")
	if err != nil {
		t.Fatal(err)
	}

	in := json.RawMessage(`{"url":"https://example.com/api","method":"PUT","body":"payload"}`)
	args, err := bp.ConfigArguments(in)
	if err != nil {
		t.Fatalf("ConfigArguments: %v", err)
	}

	got, err := bp.ConfigFromArguments(wfv1.Template{Name: "http-request"}, args)
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}

	var c struct {
		URL    string `json:"url"`
		Method string `json:"method"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(got, &c); err != nil {
		t.Fatalf("unmarshal recovered config: %v", err)
	}
	if c.URL != "https://example.com/api" {
		t.Errorf("url = %q, want %q", c.URL, "https://example.com/api")
	}
	if c.Method != "PUT" {
		t.Errorf("method = %q, want PUT", c.Method)
	}
	if c.Body != "payload" {
		t.Errorf("body = %q, want payload", c.Body)
	}
}
