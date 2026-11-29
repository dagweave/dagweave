package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
)

func init() { register(script{}) }

//go:embed schemas/script.config.json
var scriptSchema []byte

//go:embed changelogs/script.md
var scriptChangelog []byte

// script is the faithful, editable import of a plain Argo `script:` template.
// Unlike run-script, which parameterizes a script into a shared DRY template
// over a fixed set of known-language runtimes and injects a repo artifact,
// script stores the whole source ScriptTemplate verbatim and reproduces it
// byte-for-byte, so a foreign script leaf types by construction (its bare
// template equals the source) instead of falling through to an opaque
// raw-template passthrough. The verbatim body is the source of truth;
// image/command/source/workingDir/env are projected on top as editable fields
// (source, the script body, being the most important), so edits take effect
// while everything else (args, resources, volumeMounts, securityContext, …) is
// preserved unchanged.
type script struct{}

type scriptEnv struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

type scriptConfig struct {
	Image      string      `json:"image,omitempty"`
	Command    []string    `json:"command,omitempty"`
	Source     string      `json:"source,omitempty"`
	WorkingDir string      `json:"workingDir,omitempty"`
	Env        []scriptEnv `json:"env,omitempty"`
	// Script is the whole source wfv1.ScriptTemplate stored verbatim. It backs the
	// faithful round-trip: Template unmarshals it as the base body, then overlays
	// the editable fields above.
	Script json.RawMessage `json:"script,omitempty"`
	// Inputs/Outputs preserve the template's I/O declarations verbatim so the
	// reconstructed template equals the source. Absent when the source has none.
	Inputs  json.RawMessage `json:"inputs,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

func (script) TypeID() string { return "script" }

func (script) Label() string { return "Plain script" }

func (script) Version() string { return "1.0.0" }

func (script) Description() string {
	return "A plain script template imported verbatim, with image/command/source/env editable."
}

func (script) Changelog() []byte { return scriptChangelog }

func (script) ConfigSchema() []byte { return scriptSchema }

// Ports declares no dynamic data ports this increment: the body is baked into the
// template, not wired from other tasks. A script whose outputs another task
// consumes fails outputsCovered and safely stays a raw passthrough (out of scope).
func (script) Ports() Ports { return Ports{} }

// templateName content-hashes the fully-rendered template body (post-overlay, name
// blanked) so identical bodies share one emitted template (DRY) and any distinct
// body, including one whose editable image/command/source were changed, gets a
// distinct name.
func scriptTemplateName(tmpl wfv1.Template) string {
	tmpl.Name = ""
	b, _ := json.Marshal(tmpl)
	sum := sha256.Sum256(b)
	return "script-" + hex.EncodeToString(sum[:])[:12]
}

func (script) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, we only read fields that shape the template body.
	var c scriptConfig
	_ = json.Unmarshal(config, &c)

	st := &wfv1.ScriptTemplate{}
	if len(c.Script) > 0 {
		_ = json.Unmarshal(c.Script, st)
	}
	// Overlay the editable projection on top of the verbatim base. On an unedited
	// import these equal the stored values (no-op), so the body reproduces exactly;
	// after an edit they take effect.
	st.Image = c.Image
	st.Command = append([]string(nil), c.Command...)
	st.Source = c.Source
	st.WorkingDir = c.WorkingDir
	// Env is overlaid only when the projection is populated. When the source env
	// carries non-literal entries (Secret/ConfigMap ValueFrom) the projection is
	// left empty by ConfigFromArguments, so the verbatim env is preserved instead.
	if len(c.Env) > 0 {
		env := make([]apiv1.EnvVar, 0, len(c.Env))
		for _, e := range c.Env {
			env = append(env, apiv1.EnvVar{Name: e.Name, Value: e.Value})
		}
		st.Env = env
	}

	tmpl := wfv1.Template{Script: st}
	if len(c.Inputs) > 0 {
		_ = json.Unmarshal(c.Inputs, &tmpl.Inputs)
	}
	if len(c.Outputs) > 0 {
		_ = json.Unmarshal(c.Outputs, &tmpl.Outputs)
	}
	tmpl.Name = scriptTemplateName(tmpl)
	return tmpl
}

// ConfigArguments carries no parameters: the body is baked into the template, so
// there is nothing to parameterize (data-edge bindings are appended by the
// compiler). Mirrors run-script.
func (script) ConfigArguments(json.RawMessage) (wfv1.Arguments, error) {
	return wfv1.Arguments{}, nil
}

func (script) TemplateNames() []string { return []string{"script"} }

// Matches recognizes a plain script template, scoring so it imports as a faithful
// editable node rather than the parameterized run-script (which never claims a
// foreign script structurally). Script and Container are mutually exclusive on a
// template, so there is no contest with the container blueprint.
//
// It declines any script that declares template inputs. This node has no config
// arguments or data ports, so it could not carry the per-task argument values and
// would drop them. Those stay raw passthrough, which keeps the arguments.
func (script) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Script == nil {
		return 0, false
	}
	if len(tmpl.Inputs.Parameters) > 0 || len(tmpl.Inputs.Artifacts) > 0 {
		return 0, false
	}
	return scorePlainScript, true
}

// ConfigFromArguments is the inverse of Template: it stores the source script
// verbatim and projects the editable fields off it. args is ignored, the body is
// baked, not parameterized.
func (script) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	st := tmpl.Script
	verbatim, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	c := scriptConfig{
		Image:      st.Image,
		Command:    append([]string(nil), st.Command...),
		Source:     st.Source,
		WorkingDir: st.WorkingDir,
		Script:     verbatim,
	}
	// Project env only when every entry is a literal name/value pair. A Secret or
	// ConfigMap reference (ValueFrom) can't be represented in the editable form, so
	// leave the projection empty and rely on the verbatim body to preserve it.
	hasValueFrom := false
	for _, e := range st.Env {
		if e.ValueFrom != nil {
			hasValueFrom = true
			break
		}
	}
	if !hasValueFrom {
		for _, e := range st.Env {
			c.Env = append(c.Env, scriptEnv{Name: e.Name, Value: e.Value})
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
