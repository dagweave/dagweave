package registry_test

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"

	"github.com/dagweave/dagweave/registry"
)

// TestHTTPFaithfulRoundTrip is the make-or-break test: a representative foreign
// http (url + method + body + headers + successCondition) reconstructs
// byte-for-byte through Template(ConfigFromArguments(tmpl)), ignoring the name.
// This is exactly what makes a plain http import as a typed `http` node rather
// than raw.
func TestHTTPFaithfulRoundTrip(t *testing.T) {
	bp, err := registry.Get("http")
	if err != nil {
		t.Fatal(err)
	}

	src := wfv1.Template{
		Name: "call",
		HTTP: &wfv1.HTTP{
			URL:    "https://example.com/api",
			Method: "POST",
			Body:   `{"hello":"world"}`,
			Headers: wfv1.HTTPHeaders{
				{Name: "Content-Type", Value: "application/json"},
			},
			SuccessCondition: "response.statusCode == 200",
		},
	}

	config, err := bp.ConfigFromArguments(src, wfv1.Arguments{})
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}
	if _, err := bp.ConfigArguments(config); err != nil {
		t.Fatalf("ConfigArguments: %v", err)
	}
	got := bp.Template(config)

	if !templatesEqualIgnoringName(t, got, src) {
		gb, _ := json.MarshalIndent(got, "", "  ")
		sb, _ := json.MarshalIndent(src, "", "  ")
		t.Errorf("template did not round-trip faithfully:\n--- got ---\n%s\n--- want ---\n%s", gb, sb)
	}
	if got.Name == src.Name {
		t.Errorf("expected a content-hashed name distinct from the source, got %q", got.Name)
	}

	// The editable projection surfaces url, method and body.
	var cfg struct {
		URL    string `json:"url"`
		Method string `json:"method"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.URL != src.HTTP.URL {
		t.Errorf("config url = %q, want %q", cfg.URL, src.HTTP.URL)
	}
	if cfg.Method != "POST" {
		t.Errorf("config method = %q, want %q", cfg.Method, "POST")
	}
	if cfg.Body != src.HTTP.Body {
		t.Errorf("config body = %q, want %q", cfg.Body, src.HTTP.Body)
	}
}

// TestHTTPBodyFromStaysVerbatim: an http whose body is sourced via bodyFrom (which
// can't be projected into the editable body field) still reproduces faithfully off
// the verbatim body, so the leaf types rather than staying raw.
func TestHTTPBodyFromStaysVerbatim(t *testing.T) {
	bp, err := registry.Get("http")
	if err != nil {
		t.Fatal(err)
	}
	src := wfv1.Template{
		Name: "call",
		HTTP: &wfv1.HTTP{
			URL:    "https://example.com/api",
			Method: "POST",
			BodyFrom: &wfv1.HTTPBodySource{
				Bytes: []byte("hello"),
			},
		},
	}
	config, err := bp.ConfigFromArguments(src, wfv1.Arguments{})
	if err != nil {
		t.Fatalf("ConfigFromArguments: %v", err)
	}
	if !templatesEqualIgnoringName(t, bp.Template(config), src) {
		t.Errorf("bodyFrom did not round-trip faithfully")
	}
}
