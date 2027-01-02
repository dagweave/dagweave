package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
)

func init() { register(runScript{}) }

//go:embed schemas/run-script.config.json
var runScriptSchema []byte

//go:embed changelogs/run-script.md
var runScriptChangelog []byte

// runScript runs a user script against a working tree passed in as an artifact,
// emitting the (possibly modified) tree back out as an artifact.
type runScript struct{}

type runScriptConfig struct {
	// Language selects the runtime image and interpreter. The user never sees
	// the image, that is the "abstract away from scripts" philosophy.
	Language string `json:"language"`
	Source   string `json:"source"`
	// Params names the scalars this script takes from upstream nodes. Each becomes
	// a template input the source reads as {{inputs.parameters.<name>}}, which is
	// the only scope a leaf body has for another task's output.
	Params []string `json:"params,omitempty"`
	// NoFiles declares only the file artifacts an edge uses. The editor sets it on
	// new steps; a saved step without it keeps both.
	NoFiles bool `json:"noFiles,omitempty"`
}

// scriptRuntimes maps a language to its image and interpreter.
var scriptRuntimes = map[string]struct{ image, interpreter string }{
	"bash":   {"bash:5.2", "bash"},
	"sh":     {"alpine:3.20", "sh"},
	"python": {"python:3.12-alpine", "python3"},
	"node":   {"node:22-alpine", "node"},
}

func (runScript) TypeID() string { return "run-script" }

func (runScript) Label() string { return "Script" }

func (runScript) Version() string { return "1.0.0" }

func (runScript) Description() string {
	return "Run a script in a chosen language against a working-tree artifact."
}

func (runScript) Changelog() []byte { return runScriptChangelog }

func (runScript) ConfigSchema() []byte { return runScriptSchema }

func (runScript) Ports() Ports {
	return Ports{
		Inputs: []Port{{Name: "repo", Type: PortArtifact}},
		Outputs: []Port{
			{Name: "repo", Type: PortArtifact},
			// Argo Script templates auto-capture stdout to outputs.result, so a
			// run-script node can feed its stdout into downstream params/forEach/when.
			{Name: "result", Type: PortParameter, AutoResult: true},
		},
	}
}

// templateName content-hashes the parts that shape the template body, the
// language (which picks the image + interpreter) and the script source, so two
// instances share an emitted template only when both match, and distinct scripts
// get distinct templates. The script is baked into the body literally rather than
// passed as a parameter: Argo would otherwise substitute {{...}} tokens inside a
// script containing its own braces, mangling it. This mirrors run-container,
// which bakes its args/env for the same reason.
func (c runScriptConfig) templateName() string {
	key, _ := json.Marshal(struct {
		Language string   `json:"language"`
		Source   string   `json:"source"`
		Params   []string `json:"params,omitempty"`
	}{c.Language, c.Source, c.Params})
	sum := sha256.Sum256(key)
	return "run-script-" + hex.EncodeToString(sum[:])[:12]
}

func (runScript) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, ConfigArguments validates strictly. We only read the fields
	// that shape the template body.
	var c runScriptConfig
	_ = json.Unmarshal(config, &c)
	rt := scriptRuntimes[c.Language] // zero value if unknown; validated elsewhere

	return wfv1.Template{
		Name: c.templateName(),
		Inputs: wfv1.Inputs{
			Parameters: declaredInputParams(c.Params),
			Artifacts:  wfv1.Artifacts{{Name: "repo", Path: "/work"}},
		},
		Outputs: wfv1.Outputs{
			Artifacts: wfv1.Artifacts{{Name: "repo", Path: "/work"}},
		},
		Script: &wfv1.ScriptTemplate{
			Container: apiv1.Container{
				Image:      rt.image,
				Command:    []string{rt.interpreter},
				WorkingDir: "/work",
			},
			Source: c.Source,
		},
	}
}

func (runScript) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c runScriptConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("run-script config: %w", err)
	}
	if _, ok := scriptRuntimes[c.Language]; !ok {
		return wfv1.Arguments{}, fmt.Errorf("run-script: unknown language %q", c.Language)
	}
	if c.Source == "" {
		return wfv1.Arguments{}, fmt.Errorf("run-script: source is required")
	}
	if err := checkDeclaredParams("run-script", c.Params); err != nil {
		return wfv1.Arguments{}, err
	}
	// The image, interpreter and source are baked into the template body, so no
	// config parameters are carried, only data-edge bindings the compiler adds.
	return wfv1.Arguments{}, nil
}

func (runScript) TemplateNames() []string { return []string{"run-script"} }

// Matches never claims a template structurally: run-script is a closed node over
// a fixed set of known-language runtimes, reached only through the name index for
// dagweave's own output. A foreign script template stays a raw node rather than
// being forced into one of the supported languages.
func (runScript) Matches(wfv1.Template) (int, bool) { return 0, false }

func (runScript) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	if tmpl.Script == nil {
		return nil, fmt.Errorf("run-script: template %q has no script body", tmpl.Name)
	}
	image := tmpl.Script.Image
	if len(tmpl.Script.Command) == 0 {
		return nil, fmt.Errorf("run-script: template %q script has no command", tmpl.Name)
	}
	interpreter := tmpl.Script.Command[0]
	// Reverse the runtime map: (image, interpreter) uniquely identifies a language.
	language := ""
	for lang, rt := range scriptRuntimes {
		if rt.image == image && rt.interpreter == interpreter {
			language = lang
			break
		}
	}
	if language == "" {
		return nil, fmt.Errorf("run-script: no known language for image %q interpreter %q", image, interpreter)
	}
	// Every input parameter on a run-script template is one the config declared.
	var params []string
	for _, p := range tmpl.Inputs.Parameters {
		params = append(params, p.Name)
	}
	return json.Marshal(runScriptConfig{Language: language, Source: tmpl.Script.Source, Params: params, NoFiles: lacksFiles(tmpl)})
}
