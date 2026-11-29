package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func init() { register(dataSource{}) }

//go:embed schemas/data.config.json
var dataSchema []byte

//go:embed changelogs/data.md
var dataChangelog []byte

// dataSource is the faithful, editable import of a plain Argo `data:` template.
// A data template sources external data (today: a list of artifact paths) and
// then applies a chain of expr transformations. dataSource stores the whole
// source wfv1.Data verbatim and reproduces it byte-for-byte, so a foreign data
// leaf types by construction (its bare template equals the source) instead of
// falling through to an opaque raw-template passthrough. The verbatim body is the
// source of truth; the transformation expression chain is projected on top as an
// editable list, so edits take effect while the source (artifactPaths, its S3/GCS
// location, …) is preserved unchanged.
type dataSource struct{}

type dataConfig struct {
	// Transformation is the editable list of expr expressions the data template
	// applies, projected off the verbatim body. Absent when the source declares
	// none; on an unedited import it equals the stored transformation, so the body
	// reproduces exactly. The source location itself is a full Artifact (S3/GCS/…),
	// not a simple scalar, so it is kept verbatim rather than projected.
	Transformation []string `json:"transformation,omitempty"`
	// Data is the whole source wfv1.Data stored verbatim. It backs the faithful
	// round-trip: Template unmarshals it as the base body, then overlays the
	// editable transformation above.
	Data json.RawMessage `json:"data,omitempty"`
	// Inputs/Outputs preserve the template's I/O declarations verbatim so the
	// reconstructed template equals the source. Absent when the source has none.
	Inputs  json.RawMessage `json:"inputs,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

func (dataSource) TypeID() string { return "data" }

func (dataSource) Label() string { return "Data source" }

func (dataSource) Version() string { return "1.0.0" }

func (dataSource) Description() string {
	return "A plain data template imported verbatim, with the transformation expressions editable."
}

func (dataSource) Changelog() []byte { return dataChangelog }

func (dataSource) ConfigSchema() []byte { return dataSchema }

// Ports declares no dynamic data ports this increment: the body is baked into the
// template, not wired from other tasks. A data template whose outputs another task
// consumes fails outputsCovered and safely stays a raw passthrough (out of scope).
func (dataSource) Ports() Ports { return Ports{} }

// dataTemplateName content-hashes the fully-rendered template body (post-overlay,
// name blanked) so identical bodies share one emitted template (DRY) and any
// distinct body, including one whose editable transformation was changed, gets a
// distinct name.
func dataTemplateName(tmpl wfv1.Template) string {
	tmpl.Name = ""
	b, _ := json.Marshal(tmpl)
	sum := sha256.Sum256(b)
	return "data-" + hex.EncodeToString(sum[:])[:12]
}

func (dataSource) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, we only read fields that shape the template body.
	var c dataConfig
	_ = json.Unmarshal(config, &c)

	d := &wfv1.Data{}
	if len(c.Data) > 0 {
		_ = json.Unmarshal(c.Data, d)
	}
	// Overlay the editable projection on top of the verbatim base. On an unedited
	// import this equals the stored transformation (no-op), so the body reproduces
	// exactly; after an edit it takes effect. An empty projection leaves the
	// verbatim transformation untouched.
	if len(c.Transformation) > 0 {
		steps := make(wfv1.Transformation, len(c.Transformation))
		for i, expr := range c.Transformation {
			steps[i] = wfv1.TransformationStep{Expression: expr}
		}
		d.Transformation = steps
	}

	tmpl := wfv1.Template{Data: d}
	if len(c.Inputs) > 0 {
		_ = json.Unmarshal(c.Inputs, &tmpl.Inputs)
	}
	if len(c.Outputs) > 0 {
		_ = json.Unmarshal(c.Outputs, &tmpl.Outputs)
	}
	tmpl.Name = dataTemplateName(tmpl)
	return tmpl
}

// ConfigArguments carries no parameters: the body is baked into the template, so
// there is nothing to parameterize (data-edge bindings are appended by the
// compiler). Mirrors run-script.
func (dataSource) ConfigArguments(json.RawMessage) (wfv1.Arguments, error) {
	return wfv1.Arguments{}, nil
}

func (dataSource) TemplateNames() []string { return []string{"data"} }

// Matches recognizes a plain data template. No other blueprint claims a `data:`
// template structurally, so a plain score suffices, there is no contest.
//
// It declines any data template that declares template inputs. This node has no config
// arguments or data ports, so it could not carry the per-task argument values and
// would drop them. Those stay raw passthrough, which keeps the arguments.
func (dataSource) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Data == nil {
		return 0, false
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return 0, false
	}
	return scorePlainData, true
}

// ConfigFromArguments is the inverse of Template: it stores the source data body
// verbatim and projects the editable transformation off it. args is ignored, the
// body is baked, not parameterized.
func (dataSource) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	// The template names "data" / "data-<hash>" are generic enough that the
	// decompiler's name index (tier-1, which does not consult Matches) can route a
	// foreign template that merely shares the name here. Decline anything that is
	// not a plain data leaf so tier-1 falls through to the structural fallback (and
	// then raw). This mirrors the Matches guard, keeping the same fidelity boundary
	// on both paths: a wrong-shape or input-declaring template must not type as data.
	if tmpl.Data == nil {
		return nil, fmt.Errorf("data: template %q has no data body", tmpl.Name)
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return nil, fmt.Errorf("data: template %q declares inputs", tmpl.Name)
	}
	d := tmpl.Data
	verbatim, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	c := dataConfig{Data: verbatim}
	if len(d.Transformation) > 0 {
		c.Transformation = make([]string, len(d.Transformation))
		for i, step := range d.Transformation {
			c.Transformation[i] = step.Expression
		}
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
