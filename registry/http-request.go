package registry

import (
	_ "embed"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func init() { register(httpRequest{}) }

//go:embed schemas/http-request.config.json
var httpRequestSchema []byte

//go:embed changelogs/http-request.md
var httpRequestChangelog []byte

// httpRequest issues an HTTP call via Argo's native http template. Argo runs the
// request in the workflow controller (no pod) and auto-exports the response body
// to outputs.result, which downstream nodes consume as a parameter.
type httpRequest struct{}

type httpRequestConfig struct {
	URL            string `json:"url"`
	Method         string `json:"method"`
	Body           string `json:"body"`
	TimeoutSeconds int64  `json:"timeoutSeconds"`
}

func (httpRequest) TypeID() string { return "http-request" }

func (httpRequest) Label() string { return "HTTP" }

func (httpRequest) Version() string { return "1.0.0" }

func (httpRequest) Description() string {
	return "Send an HTTP request and pass the response body to the steps after it."
}

func (httpRequest) Changelog() []byte { return httpRequestChangelog }

func (httpRequest) ConfigSchema() []byte { return httpRequestSchema }

func (httpRequest) Ports() Ports {
	return Ports{Outputs: []Port{{Name: "result", Type: PortParameter, AutoResult: true}}}
}

func (httpRequest) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, ConfigArguments validates strictly. Only timeoutSeconds is
	// baked into the template here; url/method/body flow in as parameters.
	var c httpRequestConfig
	_ = json.Unmarshal(config, &c)

	http := &wfv1.HTTP{
		URL:    "{{inputs.parameters.url}}",
		Method: "{{inputs.parameters.method}}",
		Body:   "{{inputs.parameters.body}}",
	}
	if c.TimeoutSeconds > 0 {
		t := c.TimeoutSeconds
		http.TimeoutSeconds = &t
	}

	return wfv1.Template{
		Name: "http-request",
		Inputs: wfv1.Inputs{
			Parameters: []wfv1.Parameter{
				inputParam("url"),
				inputParam("method"),
				inputParam("body"),
			},
		},
		HTTP: http,
	}
}

func (httpRequest) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c httpRequestConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("http-request config: %w", err)
	}
	if c.URL == "" {
		return wfv1.Arguments{}, fmt.Errorf("http-request: url is required")
	}
	method := c.Method
	if method == "" {
		method = "GET"
	}
	return wfv1.Arguments{Parameters: []wfv1.Parameter{
		param("url", c.URL),
		param("method", method),
		param("body", c.Body),
	}}, nil
}

func (httpRequest) TemplateNames() []string { return []string{"http-request"} }

// Matches recognizes any native Argo http template. It is unambiguous: no other
// blueprint uses tmpl.HTTP.
func (httpRequest) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.HTTP == nil {
		return 0, false
	}
	return scoreNativeSubtype, true
}

func (httpRequest) ConfigFromArguments(tmpl wfv1.Template, args wfv1.Arguments) (json.RawMessage, error) {
	// Foreign http templates carry url/method/body as literals in the body;
	// dagweave's own carry them as arguments (the body holds placeholders). Prefer
	// the body literal, fall back to the argument.
	url, ok := bodyHTTP(tmpl, func(h *wfv1.HTTP) string { return h.URL })
	if !ok {
		if url, ok = paramValue(args, "url"); !ok || url == "" {
			return nil, fmt.Errorf("http-request: missing url parameter")
		}
	}
	method, ok := bodyHTTP(tmpl, func(h *wfv1.HTTP) string { return h.Method })
	if !ok {
		method, _ = paramValue(args, "method")
	}
	if method == "" {
		method = "GET"
	}
	body, ok := bodyHTTP(tmpl, func(h *wfv1.HTTP) string { return h.Body })
	if !ok {
		body, _ = paramValue(args, "body")
	}
	c := httpRequestConfig{URL: url, Method: method, Body: body}
	if tmpl.HTTP != nil && tmpl.HTTP.TimeoutSeconds != nil {
		c.TimeoutSeconds = *tmpl.HTTP.TimeoutSeconds
	}
	return json.Marshal(c)
}

// bodyHTTP reads a literal field off the template's HTTP body, returning false
// when there is no HTTP body or the field is empty/a placeholder.
func bodyHTTP(tmpl wfv1.Template, get func(*wfv1.HTTP) string) (string, bool) {
	if tmpl.HTTP == nil {
		return "", false
	}
	return bodyLiteral(get(tmpl.HTTP))
}
