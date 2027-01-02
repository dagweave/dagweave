package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
)

func init() { register(runContainer{}) }

//go:embed schemas/run-container.config.json
var runContainerSchema []byte

//go:embed changelogs/run-container.md
var runContainerChangelog []byte

// runContainer runs an arbitrary user-chosen image against a working tree passed
// in as an artifact, emitting the (possibly modified) tree back out. It is the
// container analogue of runScript: same repo-in/repo-out artifact contract, but
// the caller controls the image, command, args and env directly.
type runContainer struct{}

type runContainerEnv struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type runContainerConfig struct {
	Image      string            `json:"image"`
	Command    string            `json:"command,omitempty"`
	Args       []string          `json:"args,omitempty"`
	WorkingDir string            `json:"workingDir,omitempty"`
	Env        []runContainerEnv `json:"env,omitempty"`
	// ResultPath is the file the container writes a result to, exposed as the
	// `result` parameter output for downstream withParam/when. Unlike run-script,
	// a Container has no stdout auto-capture, so the output is file-backed. Empty
	// uses defaultResultPath; the output defaults to "" when the file is absent, so
	// a container that writes nothing never fails the step.
	ResultPath string `json:"resultPath,omitempty"`
	// Params names the scalars this step takes from upstream nodes. Each becomes a
	// template input the args and env read as {{inputs.parameters.<name>}}, which
	// is the only scope a leaf body has for another task's output.
	Params []string `json:"params,omitempty"`
	// NoFiles is runScriptConfig's.
	NoFiles bool `json:"noFiles,omitempty"`
}

// runContainerOwnParams are the input parameter names run-container reserves, so
// a declared param may not take one. args and env are not emitted as inputs
// but stay on the list because older compiled manifests declare them, and those
// must not decompile into two params nobody wrote.
var runContainerOwnParams = []string{"image", "command", "args", "working-dir", "env"}

// defaultResultPath is where a run-container is expected to write its result
// unless ResultPath overrides it.
const defaultResultPath = "/tmp/dagweave/result"

func (runContainer) TypeID() string { return "run-container" }

func (runContainer) Label() string { return "Container" }

func (runContainer) Version() string { return "1.0.0" }

func (runContainer) Description() string {
	return "Run an arbitrary container image against a working-tree artifact."
}

func (runContainer) Changelog() []byte { return runContainerChangelog }

func (runContainer) ConfigSchema() []byte { return runContainerSchema }

func (runContainer) Ports() Ports {
	return Ports{
		Inputs: []Port{{Name: "repo", Type: PortArtifact}},
		Outputs: []Port{
			{Name: "repo", Type: PortArtifact},
			// File-backed stdout-less result (see runContainerConfig.ResultPath).
			{Name: "result", Type: PortParameter},
		},
	}
}

// workingDir returns the effective working directory, defaulting to /work.
func (c runContainerConfig) workingDir() string {
	if c.WorkingDir == "" {
		return "/work"
	}
	return c.WorkingDir
}

// resultPath returns the effective result-file path, defaulting to defaultResultPath.
func (c runContainerConfig) resultPath() string {
	if c.ResultPath == "" {
		return defaultResultPath
	}
	return c.ResultPath
}

// templateName encodes the parts of the config that get materialized into the
// template body, a command's presence, the args, and the env, so that two
// instances only share an emitted template when those parts match. The image,
// command value and working directory are parameterized, so they never affect
// the name (instances differing only in those fields stay DRY).
//
// Argo parameters are scalar strings, so an arbitrary-length args list and an
// env list cannot be passed as parameters and expanded back into the container;
// they are baked into the template. That makes the body config-dependent, which
// the name reflects, the same mechanism gitCheckout uses for its variants,
// generalized to open-ended content via a content hash.
func (c runContainerConfig) templateName() string {
	if c.Command == "" && len(c.Args) == 0 && len(c.Env) == 0 && c.resultPath() == defaultResultPath && len(c.Params) == 0 {
		return "run-container"
	}
	key, _ := json.Marshal(struct {
		HasCommand bool              `json:"hasCommand"`
		Args       []string          `json:"args"`
		Env        []runContainerEnv `json:"env"`
		ResultPath string            `json:"resultPath"`
		Params     []string          `json:"params,omitempty"`
	}{c.Command != "", c.Args, c.Env, c.resultPath(), c.Params})
	sum := sha256.Sum256(key)
	return "run-container-" + hex.EncodeToString(sum[:])[:12]
}

func (runContainer) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, ConfigArguments validates strictly. We only read the fields
	// that shape the template body.
	var c runContainerConfig
	_ = json.Unmarshal(config, &c)

	ctr := &apiv1.Container{
		Image:      "{{inputs.parameters.image}}",
		WorkingDir: "{{inputs.parameters.working-dir}}",
	}
	if c.Command != "" {
		ctr.Command = []string{"{{inputs.parameters.command}}"}
	}
	if len(c.Args) > 0 {
		ctr.Args = append([]string(nil), c.Args...)
	}
	for _, e := range c.Env {
		ctr.Env = append(ctr.Env, apiv1.EnvVar{Name: e.Name, Value: e.Value})
	}

	return wfv1.Template{
		Name: c.templateName(),
		Inputs: wfv1.Inputs{
			Parameters: append([]wfv1.Parameter{
				inputParam("image"),
				inputParam("command"),
				inputParam("working-dir"),
			}, declaredInputParams(c.Params)...),
			Artifacts: wfv1.Artifacts{{Name: "repo", Path: "/work"}},
		},
		Outputs: wfv1.Outputs{
			Artifacts: wfv1.Artifacts{{Name: "repo", Path: "/work"}},
			// Expose the result file as a parameter output. Default "" so a
			// container that never writes the file does not fail the step.
			Parameters: []wfv1.Parameter{{
				Name:      "result",
				ValueFrom: &wfv1.ValueFrom{Path: c.resultPath(), Default: wfv1.AnyStringPtr("")},
			}},
		},
		Container: ctr,
	}
}

func (runContainer) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c runContainerConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("run-container config: %w", err)
	}
	if c.Image == "" {
		return wfv1.Arguments{}, fmt.Errorf("run-container: image is required")
	}
	if err := checkDeclaredParams("run-container", c.Params, runContainerOwnParams...); err != nil {
		return wfv1.Arguments{}, err
	}
	// args and env are baked into the template body, and ConfigFromArguments reads
	// them back off it, so nothing about them rides out here.
	return wfv1.Arguments{Parameters: []wfv1.Parameter{
		param("image", c.Image),
		param("command", c.Command),
		param("working-dir", c.workingDir()),
	}}, nil
}

func (runContainer) TemplateNames() []string { return []string{"run-container"} }

// Matches recognizes any container template. It is the generic fallback of the
// container trio, scoring below the specialized git-checkout and git-commit-push
// so those win when their shapes are present; a plain container maps here.
func (runContainer) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Container == nil {
		return 0, false
	}
	return scoreGenericContainer, true
}

// ConfigFromArguments reconstructs the config from dagweave's own arguments where
// there is one (image, command and working directory are parameterized), and off
// the container body for everything else. args and env are only ever in the body,
// dagweave's own and a foreign import alike, so both read the same way.
func (runContainer) ConfigFromArguments(tmpl wfv1.Template, args wfv1.Arguments) (json.RawMessage, error) {
	ctr := tmpl.Container

	image, ok := paramValue(args, "image")
	if !ok || image == "" {
		if ctr != nil {
			image, _ = bodyLiteral(ctr.Image)
		}
	}
	if image == "" {
		return nil, fmt.Errorf("run-container: missing image parameter")
	}
	c := runContainerConfig{Image: image, NoFiles: lacksFiles(tmpl)}

	// command: dagweave carries a single command string as a param. A foreign
	// container's command is an exec array, its first word is the command and the
	// rest become leading args so nothing is dropped.
	var leadingArgs []string
	if command, ok := paramValue(args, "command"); ok {
		c.Command = command
	} else if ctr != nil && len(ctr.Command) > 0 {
		if lit, ok := bodyLiteral(ctr.Command[0]); ok {
			c.Command = lit
		}
		leadingArgs = append(leadingArgs, ctr.Command[1:]...)
	}

	if wd, ok := paramValue(args, "working-dir"); ok {
		c.WorkingDir = wd
	} else if ctr != nil {
		if lit, ok := bodyLiteral(ctr.WorkingDir); ok {
			c.WorkingDir = lit
		}
	}

	if ctr != nil {
		c.Args = append([]string(nil), ctr.Args...)
	}
	if len(leadingArgs) > 0 {
		c.Args = append(leadingArgs, c.Args...)
	}

	if ctr != nil {
		for _, e := range ctr.Env {
			// env sourced from a Secret/ConfigMap can't be represented as a plain
			// name/value pair, decline so the importer keeps a faithful raw node.
			if e.ValueFrom != nil {
				return nil, fmt.Errorf("run-container: env %q has no literal value", e.Name)
			}
			c.Env = append(c.Env, runContainerEnv{Name: e.Name, Value: e.Value})
		}
	}

	// An input beyond the names run-container reserves is a declared param.
	for _, p := range tmpl.Inputs.Parameters {
		if !slices.Contains(runContainerOwnParams, p.Name) {
			c.Params = append(c.Params, p.Name)
		}
	}

	// Recover a non-default result path from the emitted output parameter so a
	// custom path round-trips; the default is left implicit (omitempty).
	for _, p := range tmpl.Outputs.Parameters {
		if p.Name == "result" && p.ValueFrom != nil && p.ValueFrom.Path != "" && p.ValueFrom.Path != defaultResultPath {
			c.ResultPath = p.ValueFrom.Path
		}
	}
	return json.Marshal(c)
}
