package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func init() { register(plugin{}) }

//go:embed schemas/plugin.config.json
var pluginSchema []byte

//go:embed changelogs/plugin.md
var pluginChangelog []byte

// plugin runs an Argo executor plugin. A plugin template is a single-key object,
// plugin: {<plugin-name>: <arbitrary config>}, where the config shape is
// defined by the plugin itself, not by Argo. dagweave models exactly that: a
// name plus a raw JSON config object, baked into the body verbatim so any plugin
// (present or future) round-trips without a per-plugin schema.
type plugin struct{}

type pluginConfig struct {
	// Name is the plugin key (e.g. "hello", "slack"). It becomes the single key
	// of the emitted plugin object.
	Name string `json:"name"`
	// Config is the plugin's own configuration as a raw JSON object, carried
	// through verbatim. An empty config emits an empty object.
	Config string `json:"config,omitempty"`
}

// pluginBody returns the effective config object as raw JSON, defaulting an empty
// config to an empty object so the emitted plugin always has exactly one key.
func (c pluginConfig) pluginBody() json.RawMessage {
	if c.Config == "" {
		return json.RawMessage("{}")
	}
	return json.RawMessage(c.Config)
}

func (plugin) TypeID() string { return "plugin" }

func (plugin) Label() string { return "Plugin" }

func (plugin) Version() string { return "1.0.0" }

func (plugin) Description() string {
	return "Run an Argo executor plugin with an arbitrary JSON config."
}

func (plugin) Changelog() []byte { return pluginChangelog }

func (plugin) ConfigSchema() []byte { return pluginSchema }

// Ports declares no data ports: a plugin's inputs and outputs are plugin-defined
// and opaque to dagweave, so it wires into the flow through control edges only.
func (plugin) Ports() Ports { return Ports{} }

// templateName content-hashes the whole config: the plugin name and its config
// object are baked into the body (an arbitrary object cannot ride a scalar
// parameter), so two instances share an emitted template only when both match.
func (c pluginConfig) templateName() string {
	key, _ := json.Marshal(struct {
		Name   string          `json:"name"`
		Config json.RawMessage `json:"config"`
	}{c.Name, c.pluginBody()})
	sum := sha256.Sum256(key)
	return "plugin-" + hex.EncodeToString(sum[:])[:12]
}

func (plugin) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, ConfigArguments validates strictly. Both fields shape the
	// body, so the whole config is read here.
	var c pluginConfig
	_ = json.Unmarshal(config, &c)

	// The plugin body is a single-key object: {<name>: <config>}.
	body, _ := json.Marshal(map[string]json.RawMessage{c.Name: c.pluginBody()})

	return wfv1.Template{
		Name:   c.templateName(),
		Plugin: &wfv1.Plugin{Object: wfv1.Object{Value: body}},
	}
}

func (plugin) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c pluginConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("plugin config: %w", err)
	}
	if c.Name == "" {
		return wfv1.Arguments{}, fmt.Errorf("plugin: name is required")
	}
	// A non-empty config must be a JSON object, the plugin body has to be one.
	if c.Config != "" {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(c.Config), &obj); err != nil {
			return wfv1.Arguments{}, fmt.Errorf("plugin: config must be a JSON object: %w", err)
		}
	}
	// The name and config are baked into the template body, so no config
	// parameters are carried, only data-edge bindings the compiler appends.
	return wfv1.Arguments{}, nil
}

func (plugin) TemplateNames() []string { return []string{"plugin"} }

// Matches never claims a template structurally: because a plugin's config is
// opaque, dagweave reaches this node only through the name index for its own
// output. A foreign plugin template stays a raw passthrough node, preserved
// verbatim, rather than being reshaped. This mirrors run-script.
func (plugin) Matches(wfv1.Template) (int, bool) { return 0, false }

func (plugin) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	if tmpl.Plugin == nil {
		return nil, fmt.Errorf("plugin: template %q has no plugin body", tmpl.Name)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(tmpl.Plugin.Value, &body); err != nil {
		return nil, fmt.Errorf("plugin: decode body: %w", err)
	}
	if len(body) != 1 {
		return nil, fmt.Errorf("plugin: body must have exactly one key, got %d", len(body))
	}
	c := pluginConfig{}
	for name, cfg := range body {
		c.Name = name
		c.Config = string(cfg)
	}
	return json.Marshal(c)
}
