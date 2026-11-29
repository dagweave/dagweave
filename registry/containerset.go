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

func init() { register(containerSet{}) }

//go:embed schemas/containerset.config.json
var containerSetSchema []byte

//go:embed changelogs/containerset.md
var containerSetChangelog []byte

// containerSet runs several containers inside one pod, wired into a graph by
// per-container dependencies. It is Argo's native containerSet template: unlike a
// DAG of separate tasks, every container shares the pod (and its volumes), which
// is what makes it a distinct leaf type rather than sugar over run-container.
type containerSet struct{}

type containerSetContainer struct {
	Name         string   `json:"name"`
	Image        string   `json:"image"`
	Command      []string `json:"command,omitempty"`
	Args         []string `json:"args,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
}

type containerSetConfig struct {
	Containers []containerSetContainer `json:"containers"`
}

func (containerSet) TypeID() string { return "container-set" }

func (containerSet) Label() string { return "ContainerSet" }

func (containerSet) Version() string { return "1.0.0" }

func (containerSet) Description() string {
	return "Run several containers in one pod, wired into a graph by dependencies."
}

func (containerSet) Changelog() []byte { return containerSetChangelog }

func (containerSet) ConfigSchema() []byte { return containerSetSchema }

// Ports declares no data ports: a containerSet's inter-container wiring is
// internal to the pod, so it connects to the rest of the flow through control
// edges only. Shared-volume artifact plumbing is a future extension.
func (containerSet) Ports() Ports { return Ports{} }

// templateName content-hashes the whole config: every field of a containerSet is
// baked into the template body (Argo has no scalar parameter that carries a list
// of containers), so two instances share an emitted template only when their
// container graphs are identical. This is the run-script mechanism generalized to
// the container list.
func (c containerSetConfig) templateName() string {
	key, _ := json.Marshal(c)
	sum := sha256.Sum256(key)
	return "container-set-" + hex.EncodeToString(sum[:])[:12]
}

func (containerSet) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, ConfigArguments validates strictly. Every field shapes the
	// body, so the whole config is read here.
	var c containerSetConfig
	_ = json.Unmarshal(config, &c)

	nodes := make([]wfv1.ContainerNode, 0, len(c.Containers))
	for _, ct := range c.Containers {
		node := wfv1.ContainerNode{
			Container: apiv1.Container{
				Name:  ct.Name,
				Image: ct.Image,
			},
		}
		if len(ct.Command) > 0 {
			node.Container.Command = append([]string(nil), ct.Command...)
		}
		if len(ct.Args) > 0 {
			node.Container.Args = append([]string(nil), ct.Args...)
		}
		if len(ct.Dependencies) > 0 {
			node.Dependencies = append([]string(nil), ct.Dependencies...)
		}
		nodes = append(nodes, node)
	}

	return wfv1.Template{
		Name: c.templateName(),
		ContainerSet: &wfv1.ContainerSetTemplate{
			Containers: nodes,
		},
	}
}

func (containerSet) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c containerSetConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("container-set config: %w", err)
	}
	if len(c.Containers) == 0 {
		return wfv1.Arguments{}, fmt.Errorf("container-set: at least one container is required")
	}
	names := make(map[string]bool, len(c.Containers))
	for _, ct := range c.Containers {
		if ct.Name == "" {
			return wfv1.Arguments{}, fmt.Errorf("container-set: every container needs a name")
		}
		if ct.Image == "" {
			return wfv1.Arguments{}, fmt.Errorf("container-set: container %q needs an image", ct.Name)
		}
		if names[ct.Name] {
			return wfv1.Arguments{}, fmt.Errorf("container-set: duplicate container name %q", ct.Name)
		}
		names[ct.Name] = true
	}
	for _, ct := range c.Containers {
		for _, dep := range ct.Dependencies {
			if !names[dep] {
				return wfv1.Arguments{}, fmt.Errorf("container-set: container %q depends on undefined %q", ct.Name, dep)
			}
		}
	}
	// The container graph is baked into the template body, so no config parameters
	// are carried, only data-edge bindings the compiler appends.
	return wfv1.Arguments{}, nil
}

func (containerSet) TemplateNames() []string { return []string{"container-set"} }

// Matches never claims a template structurally: container-set is a closed node
// over the fields it models, reached only through the name index for dagweave's
// own output. A foreign containerSet (which may carry volumeMounts, resources or
// a retryStrategy this node does not model) stays a raw passthrough node rather
// than being lossily forced into this shape. This mirrors run-script.
func (containerSet) Matches(wfv1.Template) (int, bool) { return 0, false }

func (containerSet) ConfigFromArguments(tmpl wfv1.Template, _ wfv1.Arguments) (json.RawMessage, error) {
	if tmpl.ContainerSet == nil {
		return nil, fmt.Errorf("container-set: template %q has no containerSet body", tmpl.Name)
	}
	c := containerSetConfig{}
	for _, node := range tmpl.ContainerSet.Containers {
		ct := containerSetContainer{
			Name:  node.Container.Name,
			Image: node.Container.Image,
		}
		if len(node.Container.Command) > 0 {
			ct.Command = append([]string(nil), node.Container.Command...)
		}
		if len(node.Container.Args) > 0 {
			ct.Args = append([]string(nil), node.Container.Args...)
		}
		if len(node.Dependencies) > 0 {
			ct.Dependencies = append([]string(nil), node.Dependencies...)
		}
		c.Containers = append(c.Containers, ct)
	}
	return json.Marshal(c)
}
