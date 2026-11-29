package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func init() { register(containerSetPlain{}) }

//go:embed schemas/container-set-plain.config.json
var containerSetPlainSchema []byte

//go:embed changelogs/container-set-plain.md
var containerSetPlainChangelog []byte

// containerSetPlain is the faithful, editable import of a plain Argo
// `containerSet:` template. Unlike container-set, which projects a curated
// name/image/command/args/dependencies view and drops everything else, this
// blueprint stores the whole source wfv1.ContainerSetTemplate verbatim and
// reproduces it byte-for-byte, so a foreign containerSet leaf types by
// construction (its bare template equals the source) instead of falling through
// to an opaque raw-template passthrough. The verbatim body is the source of truth;
// each container's image is projected on top as an editable list, so an image edit
// takes effect while everything else (volumeMounts, retryStrategy, resources,
// env, dependencies, …) is preserved unchanged.
type containerSetPlain struct{}

type containerSetPlainConfig struct {
	// Images is the editable per-container image list, in container order,
	// projected off the verbatim body. On an unedited import it equals the stored
	// images (no-op), so the body reproduces exactly; after an edit it takes effect.
	Images []string `json:"images,omitempty"`
	// ContainerSet is the whole source wfv1.ContainerSetTemplate stored verbatim.
	// It backs the faithful round-trip: Template unmarshals it as the base body,
	// then overlays the editable images above.
	ContainerSet json.RawMessage `json:"containerSet,omitempty"`
	// Inputs/Outputs preserve the template's I/O declarations verbatim so the
	// reconstructed template equals the source. Absent when the source has none.
	Inputs  json.RawMessage `json:"inputs,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

func (containerSetPlain) TypeID() string { return "container-set-plain" }

func (containerSetPlain) Label() string { return "Plain container set" }

func (containerSetPlain) Version() string { return "1.0.0" }

func (containerSetPlain) Description() string {
	return "A plain containerSet template imported verbatim, with each container's image editable."
}

func (containerSetPlain) Changelog() []byte { return containerSetPlainChangelog }

func (containerSetPlain) ConfigSchema() []byte { return containerSetPlainSchema }

// Ports declares no dynamic data ports this increment: the body is baked into the
// template, not wired from other tasks. A containerSet whose outputs another task
// consumes fails outputsCovered and safely stays a raw passthrough (out of scope).
func (containerSetPlain) Ports() Ports { return Ports{} }

// containerSetPlainTemplateName content-hashes the fully-rendered template body
// (post-overlay, name blanked) so identical bodies share one emitted template
// (DRY) and any distinct body, including one whose editable images were changed,
// gets a distinct name.
func containerSetPlainTemplateName(tmpl wfv1.Template) string {
	tmpl.Name = ""
	b, _ := json.Marshal(tmpl)
	sum := sha256.Sum256(b)
	return "container-set-plain-" + hex.EncodeToString(sum[:])[:12]
}

func (containerSetPlain) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, we only read fields that shape the template body.
	var c containerSetPlainConfig
	_ = json.Unmarshal(config, &c)

	cs := &wfv1.ContainerSetTemplate{}
	if len(c.ContainerSet) > 0 {
		_ = json.Unmarshal(c.ContainerSet, cs)
	}
	// Overlay the editable projection on top of the verbatim base, in container
	// order. On an unedited import these equal the stored images (no-op), so the
	// body reproduces exactly; after an edit they take effect. Guarded by length so
	// a shorter/absent projection leaves the remaining containers untouched.
	for i, img := range c.Images {
		if i >= len(cs.Containers) {
			break
		}
		cs.Containers[i].Image = img
	}

	tmpl := wfv1.Template{ContainerSet: cs}
	if len(c.Inputs) > 0 {
		_ = json.Unmarshal(c.Inputs, &tmpl.Inputs)
	}
	if len(c.Outputs) > 0 {
		_ = json.Unmarshal(c.Outputs, &tmpl.Outputs)
	}
	tmpl.Name = containerSetPlainTemplateName(tmpl)
	return tmpl
}

// ConfigArguments carries no parameters: the body is baked into the template, so
// there is nothing to parameterize (data-edge bindings are appended by the
// compiler). Mirrors run-script.
func (containerSetPlain) ConfigArguments(json.RawMessage) (wfv1.Arguments, error) {
	return wfv1.Arguments{}, nil
}

func (containerSetPlain) TemplateNames() []string { return []string{"container-set-plain"} }

// Matches recognizes a plain containerSet template. The opinionated container-set
// blueprint never claims a template structurally (its Matches returns 0,false), so
// a plain score suffices, there is no contest. dagweave's own container-set
// templates are recovered by name (tier-1), never reaching this structural
// fallback, so this does not disturb them.
//
// It declines any containerSet that declares template inputs. This node has no config
// arguments or data ports, so it could not carry the per-task argument values and
// would drop them. Those stay raw passthrough, which keeps the arguments.
func (containerSetPlain) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.ContainerSet == nil {
		return 0, false
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return 0, false
	}
	return scorePlainContainerSet, true
}

// ConfigFromArguments is the inverse of Template: it stores the source
// containerSet body verbatim and projects the editable images off it. args is
// ignored, the body is baked, not parameterized.
func (containerSetPlain) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	// The template names "container-set-plain" / "container-set-plain-<hash>" are
	// generic enough that the decompiler's name index (tier-1, which does not
	// consult Matches) can route a foreign template that merely shares the name
	// here. Decline anything that is not a plain containerSet leaf so tier-1 falls
	// through to the structural fallback (and then raw). This mirrors the Matches
	// guard, keeping the same fidelity boundary on both paths.
	if tmpl.ContainerSet == nil {
		return nil, fmt.Errorf("container-set-plain: template %q has no containerSet body", tmpl.Name)
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return nil, fmt.Errorf("container-set-plain: template %q declares inputs", tmpl.Name)
	}
	cs := tmpl.ContainerSet
	verbatim, err := json.Marshal(cs)
	if err != nil {
		return nil, err
	}
	c := containerSetPlainConfig{ContainerSet: verbatim}
	if len(cs.Containers) > 0 {
		c.Images = make([]string, len(cs.Containers))
		for i, node := range cs.Containers {
			c.Images[i] = node.Image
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
