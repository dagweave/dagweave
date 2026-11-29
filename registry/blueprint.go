// Package registry holds the node type definitions. Each built-in node type is
// a Go blueprint: it declares its typed ports and produces the parameterized
// Argo template (one per type, DRY) plus the per-instance config arguments.
//
// The compiler wires data edges into arguments generically, so a blueprint only
// has to know about its own config, not about the graph around it.
package registry

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

// RawTemplateTypeID marks a passthrough node: one whose Argo template the
// importer could not map to a typed blueprint and instead carries verbatim in
// ir.Node.Raw. It is not a palette node type (it has no blueprint, config schema,
// or ports); the compiler special-cases it, emitting the raw template unchanged.
const RawTemplateTypeID = "raw-template"

// CatalogRefTypeID marks a catalog-ref node: one that references an external,
// dagweave-authored WorkflowTemplate (a catalog item delivered as a reusable WFT)
// by name rather than emitting a local template body. Like RawTemplateTypeID it is
// a well-known typeId the compiler and decompiler special-case, it has no
// registered blueprint, config schema, or ports (the picker / config-schema
// surfacing is a follow-up). Its target WFT name, entrypoint template within that
// WFT, and parameter arguments live in ir.Node.Config (see ir.CatalogRefConfig):
// {"wftName":"<external WFT>","template":"<entrypoint>","params":{...}}. The
// compiler emits an Argo DAG task with a templateRef to the foreign WFT; the
// decompiler reverses a foreign templateRef task back to this node type.
const CatalogRefTypeID = "catalog-ref"

// SubflowTypeID marks a subflow node: one that stands in for a nested DAG/Steps
// template (a task whose template is itself a DAG or steps template, not a
// runnable leaf). Rather than carrying that template verbatim as a raw read-only
// blob, a subflow node holds the recursively-decompiled inner graph, its own
// nodes and edges, plus the nested template's verbatim "shell" (its name,
// inputs, outputs and template-level knobs, body stripped). It is another
// well-known typeId the compiler and decompiler special-case: like RawTemplateTypeID
// it has no registered blueprint, config schema, or ports, and behaves like a raw
// node for parent-level arguments and data edges. On compile the shell's DAG body
// is re-synthesized from the inner graph, so the nested template round-trips while
// every inner node becomes editable. Its config is ir.SubflowConfig.
const SubflowTypeID = "subflow"

// WorkflowTemplateRefTypeID marks a workflow-template-ref node: the single node a
// workflow whose spec is just a spec.workflowTemplateRef decompiles to. Such a
// workflow has no local templates of its own, it invokes an external
// WorkflowTemplate (or, cluster-scoped, a ClusterWorkflowTemplate), so without
// this node it would render a blank canvas. Like RawTemplateTypeID it is a
// well-known typeId the compiler and decompiler special-case, with no registered
// blueprint, config schema or ports. It is display-only: the ref itself stays
// authoritative in ir.Settings.WorkflowTemplateRef (the compiler emits the ref
// from settings, and api/runs reads it there), so the compiler drops this node
// before graph processing, it never becomes a task or template. Its config is
// ir.WorkflowTemplateRefConfig, a projection of the ref/entrypoint/arguments the
// canvas renders. The referenced template's own templates are not inlined.
const WorkflowTemplateRefTypeID = "workflow-template-ref"

// Structural-match scores returned by Blueprint.Matches. A native Argo subtype
// (Resource/HTTP/Suspend) is unambiguous, nothing else shares its shape, so it
// scores highest. Among the container trio (all share tmpl.Container), a git
// checkout or commit-push is a specialization of a plain container and must win
// over the generic run-container, which is the catch-all fallback.
const (
	scoreNativeSubtype     = 100 // Suspend: only one blueprint matches
	scorePlainResource     = 110 // resource: a plain resource imported verbatim and editable, above the parameterized k8s-resource (100) so a foreign resource types faithfully instead of failing k8s-resource's gate and going raw
	scorePlainHTTP         = 110 // http: a plain http imported verbatim and editable, above the parameterized http-request (100) for the same reason (Resource/HTTP are distinct template fields, so no contest between these two)
	scorePlainData         = 20  // data: a plain data template imported verbatim and editable. No other blueprint claims a `data:` template, so a plain score wins uncontested (unlike resource/http, which had to clear a parameterized native competitor at 100)
	scorePlainContainerSet = 20  // container-set-plain: a plain containerSet imported verbatim and editable. The opinionated container-set never claims a template structurally (Matches → 0,false), so a plain score wins uncontested
	scoreSpecialContainer  = 30  // git-checkout / git-commit-push: a recognizable container
	scorePlainContainer    = 20  // container: a plain container imported verbatim and editable
	scorePlainScript       = 20  // script: a plain script imported verbatim and editable (Script/Container are mutually exclusive, so no contest with scorePlainContainer)
	scoreGenericContainer  = 10  // run-container: any other container
)

// PortType is the data lane a port carries.
type PortType string

const (
	PortParameter PortType = "parameter"
	PortArtifact  PortType = "artifact"
)

// Port is a named, typed input or output on a node type. A port's Name matches
// the corresponding Argo template input/output name so the compiler can bind by
// name without a translation table.
type Port struct {
	Name string   `json:"name"`
	Type PortType `json:"type"`
	// AutoResult marks a parameter output backed by Argo's implicit stdout
	// capture (Script and HTTP templates expose it at outputs.result, not under
	// outputs.parameters), so the compiler references it as {{...outputs.result}}.
	AutoResult bool `json:"autoResult,omitempty"`
}

// Ports are a node type's inputs and outputs.
type Ports struct {
	Inputs  []Port `json:"inputs"`
	Outputs []Port `json:"outputs"`
}

// Blueprint defines one node type.
type Blueprint interface {
	// TypeID is the stable identifier used in the IR and as the Argo template name.
	TypeID() string
	// Label is the human-facing name shown in the palette.
	Label() string
	// Version is the semantic version of this node type. Built-in blueprints ship
	// a single "latest" version today; the registry's Resolve is the seam where
	// per-version pinning plugs in (see Resolve).
	Version() string
	// Description is a concise one-liner shown alongside the node in the palette.
	Description() string
	// Changelog is the embedded release history for this node type, as Markdown.
	Changelog() []byte
	// Ports declares the typed input/output ports.
	Ports() Ports
	// ConfigSchema is the JSON Schema for this node type's config, driving the
	// auto-generated config form in the editor.
	ConfigSchema() []byte
	// Template returns the Argo template for a node with this config. Its Name
	// identifies the template; instances that return the same Name share one
	// emitted template (DRY), while a blueprint can return distinct names for
	// structurally different variants (e.g. public vs. authenticated checkout).
	Template(config json.RawMessage) wfv1.Template
	// ConfigArguments returns the parameters/artifacts derived from this
	// instance's config. Data-edge bindings are appended by the compiler.
	ConfigArguments(config json.RawMessage) (wfv1.Arguments, error)
	// TemplateNames lists every template Name this blueprint's Template can emit
	// across its variants. It backs the reverse index used by the decompiler.
	TemplateNames() []string
	// ConfigFromArguments is the inverse of ConfigArguments: given the emitted
	// template and a task's arguments, reconstruct the node's config JSON. The
	// template name is tmpl.Name (identifying the variant); the body is available
	// for blueprints that bake config into it rather than into arguments (e.g.
	// run-script's script source). Data-edge bindings (inputs wired from other
	// tasks) are ignored here, the decompiler recovers them separately as edges.
	// It errors if the template/arguments don't correspond to a config this
	// blueprint can produce.
	ConfigFromArguments(tmpl wfv1.Template, args wfv1.Arguments) (json.RawMessage, error)
	// Matches reports whether an imported leaf template has this node type's
	// shape, used as a structural fallback when the name index misses (i.e. for
	// templates dagweave did not itself emit). score ranks a match against other
	// blueprints that also match, the highest wins, and a tie falls back to a
	// raw passthrough node (a wrongly-typed import is worse than a raw one). A
	// blueprint that matches purely by name (no recognizable shape) returns
	// (0, false).
	Matches(tmpl wfv1.Template) (score int, ok bool)
}

// NodeTypeInfo is the palette/form description of a node type for the API.
type NodeTypeInfo struct {
	TypeID string `json:"typeId"`
	Label  string `json:"label"`
	Core   bool   `json:"core"`
	// Version and Versions are the node type's own, the namespace Resolve accepts
	// and the only one a node's nodeVersion can name.
	Version  string   `json:"version"`
	Versions []string `json:"versions"`
	// TemplateVersions are the vN a registry export minted for the caller under
	// this typeId. They count from 1 per owner and name WorkflowTemplates rather
	// than node types, so no pin can quote one. Set by the /api/node-types handler.
	TemplateVersions []int           `json:"templateVersions,omitempty"`
	Description      string          `json:"description"`
	Changelog        string          `json:"changelog"`
	Verified         bool            `json:"verified"`
	Ports            Ports           `json:"ports"`
	ConfigSchema     json.RawMessage `json:"configSchema"`
	// Catalog marks a vendored dagweave-catalog item (served by GET /api/catalog
	// from the embedded bundle) rather than a built-in registry node type. It lets
	// a future node picker group these separately. Built-in node types leave it
	// false; only the /api/catalog handler sets it.
	Catalog bool `json:"catalog,omitempty"`
	// Wft is the authored WorkflowTemplate manifest (YAML) backing a catalog item,
	// what the catalog node actually is. Only the /api/catalog handler sets it, so
	// the node's YAML tab can show the WFT contents instead of a bare templateRef.
	Wft string `json:"wft,omitempty"`
	// PaletteHidden marks an import-only node type: it is a faithful editable
	// import target (so the Inspector must still resolve its schema/ports to render
	// an imported node's form) but is not a build-from-scratch palette node, so the
	// builder's node palette filters it out.
	PaletteHidden bool `json:"paletteHidden,omitempty"`
	// PodBased reports that this node type's template runs in a pod, so the
	// Inspector's pod-level Advanced form (resources, env, placement) applies.
	// Read off the blueprint's own template rather than a hand-kept list, so an
	// import-only type classifies the same as the palette type it mirrors.
	PodBased bool `json:"podBased,omitempty"`
}

// templateRunsPod reports whether an Argo template body gets its own pod. HTTP
// and Plugin run on the workflow's executor, and Suspend runs nowhere.
func templateRunsPod(tmpl wfv1.Template) bool {
	return tmpl.Container != nil || tmpl.Script != nil || tmpl.Resource != nil ||
		tmpl.ContainerSet != nil || tmpl.Data != nil
}

// CoreNodeTypes lists the registered typeIds in the core node set, the source of the palette's Core flag. Core covers what it takes to build and run a workflow (a script, a container, an HTTP call, an approval) plus every import-verbatim target. k8s-resource, plugin and container-set are left out because they reach past the workflow itself.
var CoreNodeTypes = map[string]bool{
	"approval":            true,
	"container":           true,
	"container-set-plain": true,
	"data":                true,
	"git-checkout":        true,
	"git-commit-push":     true,
	"http":                true,
	"http-request":        true,
	"resource":            true,
	"run-container":       true,
	"run-script":          true,
	"script":              true,
}

// paletteHidden are import-only node types: faithful editable import targets for
// foreign Argo `container:`/`resource:`/`http:`/`data:`/`containerSet:` leaves,
// whose build-from-scratch path is the opinionated Container (run an image
// against the working tree) / k8s-resource / http-request / container-set nodes
// instead. They are still returned by NodeTypes() so the Inspector can render an
// imported node's editable form; the builder's palette filters them out.
//
// git-checkout and git-commit-push are not hidden: they are the only nodes that
// move a working tree between steps, and catalog items carry no ports, so hiding
// them would leave every artifact input unsatisfiable from an empty canvas.
var paletteHidden = map[string]bool{
	"container":           true,
	"resource":            true,
	"http":                true,
	"data":                true,
	"container-set-plain": true,
}

// NodeTypes returns every registered node type, sorted by TypeID.
func NodeTypes() []NodeTypeInfo {
	out := make([]NodeTypeInfo, 0, len(registered))
	for _, b := range registered {
		p := b.Ports()
		// Always emit arrays, never null, the frontend indexes .inputs/.outputs.
		if p.Inputs == nil {
			p.Inputs = []Port{}
		}
		if p.Outputs == nil {
			p.Outputs = []Port{}
		}
		out = append(out, NodeTypeInfo{
			TypeID:        b.TypeID(),
			Label:         b.Label(),
			Core:          CoreNodeTypes[b.TypeID()],
			Version:       b.Version(),
			Versions:      []string{b.Version()},
			Description:   b.Description(),
			Changelog:     string(b.Changelog()),
			Verified:      true,
			Ports:         p,
			ConfigSchema:  b.ConfigSchema(),
			PaletteHidden: paletteHidden[b.TypeID()],
			PodBased:      templateRunsPod(b.Template(nil)),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TypeID < out[j].TypeID })
	return out
}

// registered holds every built-in blueprint, keyed by TypeID.
var registered = map[string]Blueprint{}

func register(b Blueprint) {
	if _, dup := registered[b.TypeID()]; dup {
		panic("registry: duplicate typeId " + b.TypeID())
	}
	registered[b.TypeID()] = b
}

// Get returns the blueprint for a typeId, or an error if none is registered.
func Get(typeID string) (Blueprint, error) {
	b, ok := registered[typeID]
	if !ok {
		return nil, fmt.Errorf("registry: no node type %q", typeID)
	}
	return b, nil
}

// Resolve returns the blueprint for a typeId at a specific version. An empty
// version means "latest" and returns the current registered blueprint (same as
// Get). A non-empty version returns the blueprint only when its Version matches,
// otherwise it errors naming the unavailable version.
//
// This is the pinning seam: today the registry holds exactly one version per
// node type, so a pin only succeeds if it names that version. A future
// multi-version registry, keyed by (typeId, version), plugs in here without
// touching the compiler, which already resolves blueprints through Resolve.
//
// The version is a node type's own, never a minted WorkflowTemplate vN: those
// count from 1 per owner and name a stored body, which is not a blueprint and
// cannot be returned from here.
func Resolve(typeID, version string) (Blueprint, error) {
	b, err := Get(typeID)
	if err != nil {
		return nil, err
	}
	if version == "" || version == b.Version() {
		return b, nil
	}
	return nil, fmt.Errorf("registry: node type %q has no version %q (available: %q)", typeID, version, b.Version())
}

// templateIndex maps an emitted template name to the blueprint that emits it.
// It is the reverse of every blueprint's TemplateNames() and drives decompilation.
var (
	templateIndex     map[string]Blueprint
	templateIndexOnce sync.Once
)

func buildTemplateIndex() {
	templateIndex = map[string]Blueprint{}
	for _, b := range registered {
		for _, name := range b.TemplateNames() {
			if _, dup := templateIndex[name]; dup {
				panic("registry: duplicate template name " + name)
			}
			templateIndex[name] = b
		}
	}
}

// BlueprintForTemplate returns the blueprint that emits the given Argo template
// name, or false if no registered node type produces it.
//
// An exact match against a blueprint's TemplateNames() wins. Failing that, a
// content-hashed variant (base name plus a "-<hash>" suffix, as run-script and
// run-container emit) resolves to the blueprint whose enumerated name is the
// longest matching prefix, so "run-script-ab12cd34ef56" maps back to run-script.
func BlueprintForTemplate(name string) (Blueprint, bool) {
	templateIndexOnce.Do(buildTemplateIndex)
	if b, ok := templateIndex[name]; ok {
		return b, ok
	}
	var best string
	var bestBP Blueprint
	for base, b := range templateIndex {
		if strings.HasPrefix(name, base+"-") && len(base) > len(best) {
			best, bestBP = base, b
		}
	}
	return bestBP, bestBP != nil
}

// BlueprintForStructure returns the blueprint whose shape best matches an
// imported leaf template, or false. It is the structural fallback the decompiler
// uses when the template name matches no dagweave-emitted node (BlueprintForTemplate
// misses). Every registered blueprint scores the template via Matches; the single
// highest scorer wins. A tie at the top score returns false so the caller keeps a
// raw passthrough node rather than guessing, a wrongly-typed import is worse than
// a raw one.
func BlueprintForStructure(tmpl wfv1.Template) (Blueprint, bool) {
	bestScore := -1
	var best Blueprint
	tie := false
	for _, b := range registered {
		score, ok := b.Matches(tmpl)
		if !ok {
			continue
		}
		switch {
		case score > bestScore:
			bestScore, best, tie = score, b, false
		case score == bestScore:
			tie = true
		}
	}
	if best == nil || tie {
		return nil, false
	}
	return best, true
}

// OutputPort looks up an output port by name on a blueprint.
func OutputPort(b Blueprint, name string) (Port, bool) {
	for _, p := range b.Ports().Outputs {
		if p.Name == name {
			return p, true
		}
	}
	return Port{}, false
}

// declaredIO is the slice of a node's config that faithful-import leaf blueprints
// (container, script, resource, http, data) preserve verbatim: the source
// template's declared inputs/outputs. They all store them under these keys, so a
// node's data ports can be derived generically from config, no per-type hook.
type declaredIO struct {
	Inputs  *wfv1.Inputs  `json:"inputs,omitempty"`
	Outputs *wfv1.Outputs `json:"outputs,omitempty"`
	// The scalars run-script and run-container name to receive an upstream node's output.
	Params []string `json:"params,omitempty"`
}

// DeclaredPorts derives a node's data ports from the input/output parameters and
// artifacts its config preserves from the source template. A declared output
// parameter is referenced as {{tasks.X.outputs.parameters.<name>}} (never the
// implicit stdout result), so its port carries AutoResult=false. This is how a
// plain container/script/etc., whose static Ports() are empty, becomes
// wireable: the compiler resolves an edge from such an output via
// EffectiveOutputPort, and the frontend surfaces the same ports on the canvas.
//
// A config `params` list feeds the same machinery from the other side: run-script
// and run-container name the scalars they take from an upstream node there, and
// each name becomes a parameter input port.
func DeclaredPorts(config json.RawMessage) Ports {
	var d declaredIO
	if len(config) > 0 {
		_ = json.Unmarshal(config, &d)
	}
	var p Ports
	for _, name := range d.Params {
		p.Inputs = append(p.Inputs, Port{Name: name, Type: PortParameter})
	}
	if d.Inputs != nil {
		for _, ip := range d.Inputs.Parameters {
			p.Inputs = append(p.Inputs, Port{Name: ip.Name, Type: PortParameter})
		}
		for _, ia := range d.Inputs.Artifacts {
			p.Inputs = append(p.Inputs, Port{Name: ia.Name, Type: PortArtifact})
		}
	}
	if d.Outputs != nil {
		for _, op := range d.Outputs.Parameters {
			p.Outputs = append(p.Outputs, Port{Name: op.Name, Type: PortParameter})
		}
		for _, oa := range d.Outputs.Artifacts {
			p.Outputs = append(p.Outputs, Port{Name: oa.Name, Type: PortArtifact})
		}
	}
	return p
}

// EffectiveOutputPort resolves an output port by name for a specific node
// instance: first the blueprint's static ports, then the ports declared in the
// node's config (DeclaredPorts). This lets the compiler bind a data edge drawn
// from a leaf node's declared output, one a static Ports() does not advertise,
// without any change to how existing workflows round-trip (nodes with no such
// edge are unaffected).
func EffectiveOutputPort(b Blueprint, config json.RawMessage, name string) (Port, bool) {
	if p, ok := OutputPort(b, name); ok {
		return p, true
	}
	for _, p := range DeclaredPorts(config).Outputs {
		if p.Name == name {
			return p, true
		}
	}
	return Port{}, false
}
