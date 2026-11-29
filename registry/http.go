package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func init() { register(httpPlain{}) }

//go:embed schemas/http.config.json
var httpSchema []byte

//go:embed changelogs/http.md
var httpChangelog []byte

// httpPlain is the faithful, editable import of a plain Argo `http:` template.
// Unlike http-request, which parameterizes the URL into a shared DRY template
// driven by an input parameter, httpPlain stores the whole source HTTP body
// verbatim and reproduces it byte-for-byte, so a foreign http leaf types by
// construction (its bare template equals the source) instead of falling through
// to an opaque raw-template passthrough. The verbatim body is the source of
// truth; url, method and body are projected on top as editable fields, so edits
// take effect while everything else (headers, successCondition, timeoutSeconds,
// insecureSkipVerify, bodyFrom, …) is preserved unchanged.
type httpPlain struct{}

type httpConfig struct {
	URL    string `json:"url,omitempty"`
	Method string `json:"method,omitempty"`
	Body   string `json:"body,omitempty"`
	// HTTP is the whole source wfv1.HTTP stored verbatim. It backs the faithful
	// round-trip: Template unmarshals it as the base body, then overlays the
	// editable fields above.
	HTTP json.RawMessage `json:"http,omitempty"`
	// Inputs/Outputs preserve the template's I/O declarations verbatim so the
	// reconstructed template equals the source. Absent when the source has none.
	Inputs  json.RawMessage `json:"inputs,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

func (httpPlain) TypeID() string { return "http" }

func (httpPlain) Label() string { return "Plain HTTP" }

func (httpPlain) Version() string { return "1.0.0" }

func (httpPlain) Description() string {
	return "A plain HTTP template imported verbatim, with url/method/body editable."
}

func (httpPlain) Changelog() []byte { return httpChangelog }

func (httpPlain) ConfigSchema() []byte { return httpSchema }

// Ports declares no dynamic data ports this increment: the body is baked into the
// template, not wired from other tasks. An http whose outputs another task
// consumes fails outputsCovered and safely stays a raw passthrough (out of scope).
func (httpPlain) Ports() Ports { return Ports{} }

// templateName content-hashes the fully-rendered template body (post-overlay, name
// blanked) so identical bodies share one emitted template (DRY) and any distinct
// body, including one whose editable url/method/body were changed, gets a
// distinct name.
func httpTemplateName(tmpl wfv1.Template) string {
	tmpl.Name = ""
	b, _ := json.Marshal(tmpl)
	sum := sha256.Sum256(b)
	return "http-" + hex.EncodeToString(sum[:])[:12]
}

func (httpPlain) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, we only read fields that shape the template body.
	var c httpConfig
	_ = json.Unmarshal(config, &c)

	h := &wfv1.HTTP{}
	if len(c.HTTP) > 0 {
		_ = json.Unmarshal(c.HTTP, h)
	}
	// Overlay the editable projection on top of the verbatim base. On an unedited
	// import these equal the stored values (no-op), so the body reproduces exactly;
	// after an edit they take effect.
	h.URL = c.URL
	h.Method = c.Method
	h.Body = c.Body

	tmpl := wfv1.Template{HTTP: h}
	if len(c.Inputs) > 0 {
		_ = json.Unmarshal(c.Inputs, &tmpl.Inputs)
	}
	if len(c.Outputs) > 0 {
		_ = json.Unmarshal(c.Outputs, &tmpl.Outputs)
	}
	tmpl.Name = httpTemplateName(tmpl)
	return tmpl
}

// ConfigArguments carries no parameters: the body is baked into the template, so
// there is nothing to parameterize (data-edge bindings are appended by the
// compiler). Mirrors run-script.
func (httpPlain) ConfigArguments(json.RawMessage) (wfv1.Arguments, error) {
	return wfv1.Arguments{}, nil
}

func (httpPlain) TemplateNames() []string { return []string{"http"} }

// Matches recognizes a plain http template, scoring above the parameterized
// http-request so a foreign http imports as a faithful editable node rather than
// being force-fed through http-request's placeholder-injecting template (which
// fails the faithfulness gate and would otherwise leave the leaf raw). dagweave's
// own http-request templates are recovered by name (tier-1), never reaching this
// structural fallback, so this does not disturb them.
//
// It declines any http that declares template inputs. This node has no config
// arguments or data ports, so it could not carry the per-task argument values and
// would drop them. Those stay raw passthrough, which keeps the arguments.
func (httpPlain) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.HTTP == nil {
		return 0, false
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return 0, false
	}
	return scorePlainHTTP, true
}

// ConfigFromArguments is the inverse of Template: it stores the source http body
// verbatim and projects the editable fields off it. args is ignored, the body is
// baked, not parameterized.
func (httpPlain) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	// The template names "http" / "http-<hash>" are generic enough that the
	// decompiler's name index (tier-1, which does not consult Matches) can route a
	// foreign template that merely shares the name, e.g. a container named
	// "http-artifact-example", here. Decline anything that is not a plain http
	// leaf so tier-1 falls through to the structural fallback (and then raw). This
	// mirrors the Matches guard, keeping the same fidelity boundary on both paths:
	// a wrong-shape or input-declaring template must not type as http.
	if tmpl.HTTP == nil {
		return nil, fmt.Errorf("http: template %q has no http body", tmpl.Name)
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return nil, fmt.Errorf("http: template %q declares inputs", tmpl.Name)
	}
	h := tmpl.HTTP
	verbatim, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	c := httpConfig{
		URL:    h.URL,
		Method: h.Method,
		Body:   h.Body,
		HTTP:   verbatim,
	}
	// Preserve non-empty I/O declarations verbatim so the template reconstructs
	// exactly; omit truly-empty ones to keep the config clean.
	if in, err := json.Marshal(tmpl.Inputs); err == nil && string(in) != "{}" {
		c.Inputs = in
	}
	if out, err := json.Marshal(tmpl.Outputs); err == nil && string(out) != "{}" {
		c.Outputs = out
	}
	return json.Marshal(c)
}
