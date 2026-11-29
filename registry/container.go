package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
)

func init() { register(container{}) }

//go:embed schemas/container.config.json
var containerSchema []byte

//go:embed changelogs/container.md
var containerChangelog []byte

// container is the faithful, editable import of a plain Argo `container:` template.
// Unlike run-container, which parameterizes image/command/args/env into a shared
// DRY template and injects a repo artifact, container stores the whole source
// container verbatim and reproduces it byte-for-byte, so a foreign container leaf
// types by construction (its bare template equals the source) instead of falling
// through to an opaque raw-template passthrough. The verbatim body is the source
// of truth; image/command/args/workingDir/env are projected on top as editable
// fields, so edits take effect while everything else (resources, volumeMounts,
// securityContext, …) is preserved unchanged.
type container struct{}

type containerEnv struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

type containerConfig struct {
	Image      string         `json:"image,omitempty"`
	Command    []string       `json:"command,omitempty"`
	Args       []string       `json:"args,omitempty"`
	WorkingDir string         `json:"workingDir,omitempty"`
	Env        []containerEnv `json:"env,omitempty"`
	// Container is the whole source apiv1.Container stored verbatim. It backs the
	// faithful round-trip: Template unmarshals it as the base body, then overlays
	// the editable fields above.
	Container json.RawMessage `json:"container,omitempty"`
	// Inputs/Outputs preserve the template's I/O declarations verbatim so the
	// reconstructed template equals the source. Absent when the source has none.
	Inputs  json.RawMessage `json:"inputs,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

func (container) TypeID() string { return "container" }

func (container) Label() string { return "Imported container" }

func (container) Version() string { return "1.0.0" }

func (container) Description() string {
	return "A plain container template imported verbatim, with image/command/args/env editable."
}

func (container) Changelog() []byte { return containerChangelog }

func (container) ConfigSchema() []byte { return containerSchema }

// Ports declares no dynamic data ports this increment: the body is baked into the
// template, not wired from other tasks. A container whose outputs another task
// consumes fails outputsCovered and safely stays a raw passthrough (out of scope).
func (container) Ports() Ports { return Ports{} }

// templateName content-hashes the fully-rendered template body (post-overlay, name
// blanked) so identical bodies share one emitted template (DRY) and any distinct
// body, including one whose editable image/command/args were changed, gets a
// distinct name.
func containerTemplateName(tmpl wfv1.Template) string {
	tmpl.Name = ""
	b, _ := json.Marshal(tmpl)
	sum := sha256.Sum256(b)
	return "container-" + hex.EncodeToString(sum[:])[:12]
}

func (container) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, we only read fields that shape the template body.
	var c containerConfig
	_ = json.Unmarshal(config, &c)

	ctr := &apiv1.Container{}
	if len(c.Container) > 0 {
		_ = json.Unmarshal(c.Container, ctr)
	}
	// Overlay the editable projection on top of the verbatim base. On an unedited
	// import these equal the stored values (no-op), so the body reproduces exactly;
	// after an edit they take effect.
	ctr.Image = c.Image
	ctr.Command = append([]string(nil), c.Command...)
	ctr.Args = append([]string(nil), c.Args...)
	ctr.WorkingDir = c.WorkingDir
	// Env is overlaid only when the projection is populated. When the source env
	// carries non-literal entries (Secret/ConfigMap ValueFrom) the projection is
	// left empty by ConfigFromArguments, so the verbatim env is preserved instead.
	if len(c.Env) > 0 {
		env := make([]apiv1.EnvVar, 0, len(c.Env))
		for _, e := range c.Env {
			env = append(env, apiv1.EnvVar{Name: e.Name, Value: e.Value})
		}
		ctr.Env = env
	}

	tmpl := wfv1.Template{Container: ctr}
	if len(c.Inputs) > 0 {
		_ = json.Unmarshal(c.Inputs, &tmpl.Inputs)
	}
	if len(c.Outputs) > 0 {
		_ = json.Unmarshal(c.Outputs, &tmpl.Outputs)
	}
	tmpl.Name = containerTemplateName(tmpl)
	return tmpl
}

// ConfigArguments carries no parameters: the body is baked into the template, so
// there is nothing to parameterize (data-edge bindings are appended by the
// compiler). Mirrors run-script.
func (container) ConfigArguments(json.RawMessage) (wfv1.Arguments, error) {
	return wfv1.Arguments{}, nil
}

func (container) TemplateNames() []string { return []string{"container"} }

// Matches recognizes a plain container template, scoring above run-container so it
// imports as a faithful editable node rather than the parameterized run-container;
// the specialized git container blueprints still win.
//
// It declines any container that declares template inputs. This node has no config
// arguments or data ports, so it could not carry the per-task argument values and
// would drop them. Those stay raw passthrough, which keeps the arguments.
func (container) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Container == nil {
		return 0, false
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return 0, false
	}
	return scorePlainContainer, true
}

// ConfigFromArguments is the inverse of Template: it stores the source container
// verbatim and projects the editable fields off it. args is ignored, the body is
// baked, not parameterized.
func (container) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	ctr := tmpl.Container
	verbatim, err := json.Marshal(ctr)
	if err != nil {
		return nil, err
	}
	c := containerConfig{
		Image:      ctr.Image,
		Command:    append([]string(nil), ctr.Command...),
		Args:       append([]string(nil), ctr.Args...),
		WorkingDir: ctr.WorkingDir,
		Container:  verbatim,
	}
	// Project env only when every entry is a literal name/value pair. A Secret or
	// ConfigMap reference (ValueFrom) can't be represented in the editable form, so
	// leave the projection empty and rely on the verbatim body to preserve it.
	hasValueFrom := false
	for _, e := range ctr.Env {
		if e.ValueFrom != nil {
			hasValueFrom = true
			break
		}
	}
	if !hasValueFrom {
		for _, e := range ctr.Env {
			c.Env = append(c.Env, containerEnv{Name: e.Name, Value: e.Value})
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
