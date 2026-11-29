package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func init() { register(resource{}) }

//go:embed schemas/resource.config.json
var resourceSchema []byte

//go:embed changelogs/resource.md
var resourceChangelog []byte

// resource is the faithful, editable import of a plain Argo `resource:` template.
// Unlike k8s-resource, which parameterizes action/manifest/conditions into a
// shared DRY template driven by input parameters, resource stores the whole
// source ResourceTemplate verbatim and reproduces it byte-for-byte, so a foreign
// resource leaf types by construction (its bare template equals the source)
// instead of falling through to an opaque raw-template passthrough. The verbatim
// body is the source of truth; action and manifest are projected on top as
// editable fields, so edits take effect while everything else (successCondition,
// failureCondition, flags, setOwnerReference, mergeStrategy, …) is preserved
// unchanged.
type resource struct{}

type resourceConfig struct {
	Action   string `json:"action,omitempty"`
	Manifest string `json:"manifest,omitempty"`
	// Resource is the whole source wfv1.ResourceTemplate stored verbatim. It backs
	// the faithful round-trip: Template unmarshals it as the base body, then
	// overlays the editable fields above.
	Resource json.RawMessage `json:"resource,omitempty"`
	// Inputs/Outputs preserve the template's I/O declarations verbatim so the
	// reconstructed template equals the source. Absent when the source has none.
	Inputs  json.RawMessage `json:"inputs,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

func (resource) TypeID() string { return "resource" }

func (resource) Label() string { return "Plain resource" }

func (resource) Version() string { return "1.0.0" }

func (resource) Description() string {
	return "A plain resource template imported verbatim, with action/manifest editable."
}

func (resource) Changelog() []byte { return resourceChangelog }

func (resource) ConfigSchema() []byte { return resourceSchema }

// Ports declares no dynamic data ports this increment: the body is baked into the
// template, not wired from other tasks. A resource whose outputs another task
// consumes fails outputsCovered and safely stays a raw passthrough (out of scope).
func (resource) Ports() Ports { return Ports{} }

// templateName content-hashes the fully-rendered template body (post-overlay, name
// blanked) so identical bodies share one emitted template (DRY) and any distinct
// body, including one whose editable action/manifest were changed, gets a
// distinct name.
func resourceTemplateName(tmpl wfv1.Template) string {
	tmpl.Name = ""
	b, _ := json.Marshal(tmpl)
	sum := sha256.Sum256(b)
	return "resource-" + hex.EncodeToString(sum[:])[:12]
}

func (resource) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, we only read fields that shape the template body.
	var c resourceConfig
	_ = json.Unmarshal(config, &c)

	res := &wfv1.ResourceTemplate{}
	if len(c.Resource) > 0 {
		_ = json.Unmarshal(c.Resource, res)
	}
	// Overlay the editable projection on top of the verbatim base. On an unedited
	// import these equal the stored values (no-op), so the body reproduces exactly;
	// after an edit they take effect.
	res.Action = c.Action
	res.Manifest = c.Manifest

	tmpl := wfv1.Template{Resource: res}
	if len(c.Inputs) > 0 {
		_ = json.Unmarshal(c.Inputs, &tmpl.Inputs)
	}
	if len(c.Outputs) > 0 {
		_ = json.Unmarshal(c.Outputs, &tmpl.Outputs)
	}
	tmpl.Name = resourceTemplateName(tmpl)
	return tmpl
}

// ConfigArguments carries no parameters: the body is baked into the template, so
// there is nothing to parameterize (data-edge bindings are appended by the
// compiler). Mirrors run-script.
func (resource) ConfigArguments(json.RawMessage) (wfv1.Arguments, error) {
	return wfv1.Arguments{}, nil
}

func (resource) TemplateNames() []string { return []string{"resource"} }

// Matches recognizes a plain resource template, scoring above the parameterized
// k8s-resource so a foreign resource imports as a faithful editable node rather
// than being force-fed through k8s-resource's placeholder-injecting template
// (which fails the faithfulness gate and would otherwise leave the leaf raw).
// dagweave's own k8s-resource templates are recovered by name (tier-1), never
// reaching this structural fallback, so this does not disturb them.
//
// It declines any resource that declares template inputs. This node has no config
// arguments or data ports, so it could not carry the per-task argument values and
// would drop them. Those stay raw passthrough, which keeps the arguments.
func (resource) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Resource == nil {
		return 0, false
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return 0, false
	}
	return scorePlainResource, true
}

// ConfigFromArguments is the inverse of Template: it stores the source resource
// verbatim and projects the editable fields off it. args is ignored, the body is
// baked, not parameterized.
func (resource) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	// The template names "resource" / "resource-<hash>" are generic enough that the
	// decompiler's name index (tier-1, which does not consult Matches) can route a
	// foreign template that merely shares the name, e.g. a steps template named
	// "resource-validate-example", here. Decline anything that is not a plain
	// resource leaf so tier-1 falls through to the structural fallback (and then
	// raw). This mirrors the Matches guard, keeping the same fidelity boundary on
	// both paths: a wrong-shape or input-declaring template must not type as
	// resource.
	if tmpl.Resource == nil {
		return nil, fmt.Errorf("resource: template %q has no resource body", tmpl.Name)
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return nil, fmt.Errorf("resource: template %q declares inputs", tmpl.Name)
	}
	res := tmpl.Resource
	verbatim, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	c := resourceConfig{
		Action:   res.Action,
		Manifest: res.Manifest,
		Resource: verbatim,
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
