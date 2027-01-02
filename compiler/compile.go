// Package compiler turns the graph IR into an Argo WorkflowTemplate. It is a
// pure function, IR in and YAML out, with no dependency on a live cluster.
package compiler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	workflowpkg "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow"
	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/expression"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

const entrypoint = "main"

// docSep joins the manifests of a decomposed bundle into a single multi-doc YAML
// stream (children first, then the root).
const docSep = "\n---\n"

// Options tunes how CompileBundle emits the manifest. Decompose splits each
// reusable leaf template into its own standalone WorkflowTemplate, with the root
// referencing them via templateRef; the zero value keeps the single-doc
// "megaworkflow" (monolith) that Compile emits.
type Options struct {
	Decompose bool
}

// ChildManifest is one emitted child WorkflowTemplate in a decomposed Bundle.
type ChildManifest struct {
	Name string
	Kind string
	YAML []byte
}

// Bundle carries a compiled workflow as either a single monolith manifest or a
// root manifest plus an ordered list of child WorkflowTemplates it references.
// Combined is the multi-doc convenience form: children first, then the root,
// joined by "\n---\n".
type Bundle struct {
	Root     []byte
	Children []ChildManifest
	Combined []byte
}

// Compile parses and validates raw IR JSON, then returns the Argo manifest YAML.
// The manifest kind follows wf.Kind (Workflow / WorkflowTemplate /
// ClusterWorkflowTemplate / CronWorkflow); an empty kind defaults to
// WorkflowTemplate.
//
// Compile is the monolith path: a thin wrapper over CompileBundle with the default
// (non-decomposed) options, returning just the root manifest.
func Compile(raw []byte) ([]byte, error) {
	b, err := CompileBundle(raw, Options{})
	if err != nil {
		return nil, err
	}
	return b.Root, nil
}

// CompileBundle compiles raw IR JSON into a Bundle. With Options{} it emits the
// monolith (one manifest with inline spec.templates), byte-identical to Compile.
// With Options{Decompose: true} it emits one standalone WorkflowTemplate per
// distinct leaf template body and a root manifest whose DAG tasks reference them
// via templateRef.
func CompileBundle(raw []byte, opts Options) (*Bundle, error) {
	r, err := build(raw, opts)
	if err != nil {
		return nil, err
	}
	if opts.Decompose {
		return emitDecomposed(r)
	}
	return emitMonolith(r)
}

// marshalClean serializes an Argo object to YAML with the zero-value artifacts a
// raw wfv1 marshal injects removed, so the output reads like hand-written source.
// Re-marshaling wfv1 structs emits fields hand YAML omits: creationTimestamp:
// null, an empty status: block, arguments: {}, inputs: {}, outputs: {},
// metadata: {}, resources: {}, and an empty container name: "". It round-trips
// through a generic tree (marshal to JSON, prune, re-marshal to YAML) so the
// pruning is structural and library-agnostic.
//
// The pruned fields are all zero-values Argo treats as absent, so dropping them
// changes nothing semantically.
func marshalClean(obj any) ([]byte, error) {
	return marshalMerged(obj, nil)
}

// marshalMerged is marshalClean with r's carried extras merged back in (see compiler/extras.go).
func marshalMerged(obj any, r *buildResult) ([]byte, error) {
	// Marshal to JSON first so the object's json tags (not Go field names) drive
	// the key names, matching sigs.k8s.io/yaml's own path.
	j, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	var tree any
	if err := json.Unmarshal(j, &tree); err != nil {
		return nil, err
	}
	// Drop the whole top-level status block (only Workflow carries one); hand
	// YAML never writes it.
	if m, ok := tree.(map[string]any); ok {
		delete(m, "status")
	}
	tree = prune(tree)
	if r != nil {
		mergeExtras(tree, r.wf, r.renamed)
	}
	// After the extras, which carry imported YAML verbatim and so can carry a forged key.
	stripReserved(tree)
	return yaml.Marshal(tree)
}

// prune recursively removes the zero-value noise a wfv1 marshal injects: null
// values, empty maps ({}), empty arrays ([]), and the empty-string container
// name (name: ""). Other empty strings stay, since a parameter value:"" is
// meaningful; only the container's empty `name` key goes. Returns the pruned value
// (which may be nil so the caller can drop the key holding it).
func prune(v any) any { return pruneV(v, false) }

// pruneV is prune with a keepEmptyMaps flag: when true, a child that prunes down
// to an empty map is kept as {}. Volume sources need this: an emptyDir: {} under
// spec.volumes[] is a valid source, not marshal noise. The flag is armed only for
// the direct children of a spec.volumes[] entry (reached via the "volumes" key),
// so ordinary zero-value maps elsewhere are still stripped.
func pruneV(v any, keepEmptyMaps bool) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			// A plugin body is the plugin's own JSON, keyed by its own name, so nothing in it is marshal noise.
			if k == "plugin" {
				if _, wasMap := child.(map[string]any); wasMap {
					continue
				}
			}
			// `archive: {none: {}}` is a declared output artifact asking NOT to be tarballed, so its empty body has to survive too.
			pc := pruneV(child, k == "volumes" || k == "archive")
			if pc == nil {
				// Preserve a legitimately-empty source object (emptyDir: {}) inside a
				// volume entry instead of dropping the key.
				if keepEmptyMaps {
					if _, wasMap := child.(map[string]any); wasMap {
						t[k] = map[string]any{}
						continue
					}
				}
				// A bare `suspend: {}` is a valid manual-approval gate, not marshal
				// noise: dropping its empty body would leave a bodiless, invalid
				// template. Preserve the empty map (a timed suspend carries a
				// non-empty duration and is unaffected).
				if k == "suspend" {
					if _, wasMap := child.(map[string]any); wasMap {
						t[k] = map[string]any{}
						continue
					}
				}
				// An empty retryStrategy means retry to completion, not "no retries".
				if k == "retryStrategy" {
					if _, wasMap := child.(map[string]any); wasMap {
						t[k] = map[string]any{}
						continue
					}
				}
				// `valueFrom: {supplied: {}}` is how a suspend template declares an output someone fills in at resume time.
				if k == "supplied" {
					if _, wasMap := child.(map[string]any); wasMap {
						t[k] = map[string]any{}
						continue
					}
				}
				delete(t, k)
				continue
			}
			// An empty container name ("name": "") is a zero-value Argo omits.
			if k == "name" {
				if s, ok := pc.(string); ok && s == "" {
					delete(t, k)
					continue
				}
			}
			t[k] = pc
		}
		if len(t) == 0 {
			return nil
		}
		return t
	case []any:
		if len(t) == 0 {
			return nil
		}
		for i, child := range t {
			// Keep the element's slot even if it prunes empty: dropping array
			// items would change list length and meaning. Only its inner empties go.
			// keepEmptyMaps rides down the volumes array to its entries.
			if pc := pruneV(child, keepEmptyMaps); pc != nil {
				t[i] = pc
			}
		}
		return t
	default:
		return v
	}
}

// wrap boxes the compiled WorkflowSpec + ObjectMeta into the typed Argo object
// named by wf.Kind, with the matching TypeMeta. WorkflowTemplate is the default.
// A CronWorkflow additionally carries the cron scheduling fields around the
// embedded spec.
func wrap(spec *wfv1.WorkflowSpec, meta metav1.ObjectMeta, wf *ir.Workflow) any {
	apiVersion := wfv1.SchemeGroupVersion.String()
	switch wf.Kind {
	case workflowpkg.WorkflowKind:
		return &wfv1.Workflow{
			TypeMeta:   metav1.TypeMeta{APIVersion: apiVersion, Kind: workflowpkg.WorkflowKind},
			ObjectMeta: meta,
			Spec:       *spec,
		}
	case workflowpkg.ClusterWorkflowTemplateKind:
		return &wfv1.ClusterWorkflowTemplate{
			TypeMeta:   metav1.TypeMeta{APIVersion: apiVersion, Kind: workflowpkg.ClusterWorkflowTemplateKind},
			ObjectMeta: meta,
			Spec:       *spec,
		}
	case workflowpkg.CronWorkflowKind:
		return &wfv1.CronWorkflow{
			TypeMeta:   metav1.TypeMeta{APIVersion: apiVersion, Kind: workflowpkg.CronWorkflowKind},
			ObjectMeta: meta,
			Spec:       cronSpec(*spec, wf.Cron),
		}
	default: // "" and WorkflowTemplate
		return &wfv1.WorkflowTemplate{
			TypeMeta:   metav1.TypeMeta{APIVersion: apiVersion, Kind: workflowpkg.WorkflowTemplateKind},
			ObjectMeta: meta,
			Spec:       *spec,
		}
	}
}

// cronSpec assembles a CronWorkflowSpec from the compiled workflow spec and the
// IR's cron config. When the IR has no cron config (the user picked CronWorkflow
// in the UI without importing one) it emits a bare spec; a caller that also set a
// schedule via the UI supplies it through wf.Cron. With neither, the schedules
// list stays empty, which a draft may have and a schedule deploy refuses.
func cronSpec(spec wfv1.WorkflowSpec, c *ir.CronConfig) wfv1.CronWorkflowSpec {
	out := wfv1.CronWorkflowSpec{WorkflowSpec: spec}
	if c == nil {
		return out
	}
	// Argo v4 dropped the singular CronWorkflowSpec.Schedule in favour of the
	// Schedules list; fold a single IR schedule into it.
	out.Schedules = c.Schedules
	if len(out.Schedules) == 0 && c.Schedule != "" {
		out.Schedules = []string{c.Schedule}
	}
	out.Timezone = c.Timezone
	out.ConcurrencyPolicy = wfv1.ConcurrencyPolicy(c.ConcurrencyPolicy)
	out.StartingDeadlineSeconds = c.StartingDeadlineSeconds
	out.Suspend = c.Suspend
	out.SuccessfulJobsHistoryLimit = c.SuccessfulJobsHistoryLimit
	out.FailedJobsHistoryLimit = c.FailedJobsHistoryLimit
	out.When = c.When
	return out
}

// globalArtifacts rebuilds spec.arguments.artifacts from the IR's name + verbatim source.
func globalArtifacts(arts []ir.Artifact) ([]wfv1.Artifact, error) {
	if len(arts) == 0 {
		return nil, nil
	}
	out := make([]wfv1.Artifact, 0, len(arts))
	for _, a := range arts {
		var art wfv1.Artifact
		if len(a.Source) > 0 {
			if err := json.Unmarshal(a.Source, &art); err != nil {
				return nil, fmt.Errorf("artifact argument %q: %w", a.Name, err)
			}
		}
		art.Name = a.Name
		out = append(out, art)
	}
	return out, nil
}

// buildResult holds the shared graph work (the deduped leaf templates, the
// synthesized DAG tasks, the base spec and the manifest meta) that both the
// monolith and decomposed emit strategies consume. They differ only in how they
// assemble spec.templates and wire the tasks.
type buildResult struct {
	wf   *ir.Workflow
	meta metav1.ObjectMeta

	byName    map[string]wfv1.Template // deduped leaf templates by name
	nameOrder []string                 // first-seen (source) order of leaf names
	tasks     []wfv1.DAGTask           // synthesized DAG tasks (local template refs)
	renamed   map[string]string        // original template name -> emitted content-hash name

	dagName           string // name of the synthesized wrapper DAG
	epName            string // entrypoint name (original or "main")
	synthesizeWrapper bool   // whether a wrapper DAG is synthesized

	// spec carries only the non-template parts (entrypoint left unset here, and
	// arguments/settings applied) so each strategy can fill Templates/Entrypoint.
	spec wfv1.WorkflowSpec
}

// build does the graph work shared by both emit strategies: it parses and
// validates the IR, materializes and dedups leaf templates, synthesizes the DAG
// tasks, and applies params/settings/meta. It does not assemble
// spec.templates or choose the manifest kind; those are the strategies' job.
func build(raw []byte, opts Options) (*buildResult, error) {
	wf, err := ir.Parse(raw)
	if err != nil {
		return nil, err
	}

	// A workflow-template-ref node is a display-only projection of
	// settings.workflowTemplateRef (applySettings emits the ref below). Drop it before
	// graph processing so a ref-only workflow compiles the same with or without the
	// node: no wrapper DAG, task or template, and the ref still comes from settings.
	// len(graphNodes)==0 then keeps the compiler on its zero-node path (entrypoint
	// cleared, ref emitted from settings).
	graphNodes := wf.Nodes
	for _, n := range wf.Nodes {
		if n.TypeID == registry.WorkflowTemplateRefTypeID {
			graphNodes = make([]ir.Node, 0, len(wf.Nodes))
			for _, m := range wf.Nodes {
				if m.TypeID != registry.WorkflowTemplateRefTypeID {
					graphNodes = append(graphNodes, m)
				}
			}
			break
		}
	}

	// The entrypoint defaults to "main" (the DAG synthesized below). An imported
	// workflow overrides it to its original entrypoint. When that entrypoint names
	// the DAG/Steps wrapper synthesized here (set by the decompiler for a genuine
	// DAG/Steps entrypoint), name the synthesized DAG after it so the entrypoint and
	// its wrapper template agree.
	epName := entrypoint
	if wf.Entrypoint != "" {
		epName = wf.Entrypoint
	}

	renamed := map[string]string{}
	prefer := map[string]leafPref{}
	byName, nameOrder, tasks, sourced, err := processGraph(declareReadFiles(graphNodes, wf.EntrypointOutputs), wf.Edges, renamed, wf.TemplateExtras, epName, prefer)
	if err != nil {
		return nil, err
	}
	// A split bundle versions each leaf as a WorkflowTemplate family keyed by step type, so it keeps the type's name.
	var stepTypes map[string]string
	if !opts.Decompose {
		stepTypes = nameLeaves(byName, nameOrder, tasks, renamed, sourced, prefer, wf.RawTemplates, epName)
	}
	// entrypointExists reports whether a node actually sources epName (sourced), or
	// a raw passthrough template carries it. This is the single-bare-leaf case: the
	// decompiler sets wf.Entrypoint to the leaf's own name and that leaf rides in on
	// a node, so the entrypoint points straight at it and no wrapper is synthesized.
	// Asking byName instead would read any template that merely shares the name as
	// the leaf, which a blueprint's own template can (slack-approval's "approval"),
	// and skipping the wrapper there drops its declared inputs. A genuine DAG/Steps
	// wrapper is synthesized here, so no node ever sources it.
	entrypointExists := sourced[epName]
	if !entrypointExists {
		entrypointExists = rawTemplateNamed(wf.RawTemplates, epName)
	}
	// dagName is the name of the DAG template we synthesize from the nodes. It
	// equals epName for a genuine wrapper; when the entrypoint already names an
	// existing template we synthesize no wrapper at all (see synthesizeWrapper).
	dagName := epName
	if dagName == "" {
		dagName = entrypoint
	}
	// Synthesize the wrapper DAG only when there are nodes and the entrypoint does
	// not already name an emitted template. A pure passthrough import (zero nodes)
	// has its entrypoint among the raw templates; a single bare leaf entrypoint has
	// it among the node templates. Either way an extra wrapper would be spurious.
	synthesizeWrapper := len(graphNodes) > 0 && !entrypointExists

	// Base spec: params + settings only. Each emit strategy fills Templates and
	// Entrypoint. Keeping this here means params/settings are applied identically
	// regardless of monolith vs decomposed.
	var spec wfv1.WorkflowSpec
	if len(wf.Params) > 0 {
		params := make([]wfv1.Parameter, 0, len(wf.Params))
		for _, p := range wf.Params {
			wp := wfv1.Parameter{Name: p.Name}
			if p.Value != nil {
				wp.Value = wfv1.AnyStringPtr(*p.Value)
			}
			if p.Description != "" {
				wp.Description = wfv1.AnyStringPtr(p.Description)
			}
			// Argo wants the default to be one of the enum values. A param that takes
			// several choices has a JSON array as its default, so its choices stay with
			// the launch form and are not sent.
			if !multiChoice(p) {
				for _, e := range p.Enum {
					wp.Enum = append(wp.Enum, wfv1.AnyString(e))
				}
			}
			if vf := p.ValueFrom; vf != nil && (vf.ConfigMap != "" || vf.Key != "") {
				wp.ValueFrom = &wfv1.ValueFrom{
					ConfigMapKeyRef: &apiv1.ConfigMapKeySelector{
						LocalObjectReference: apiv1.LocalObjectReference{Name: vf.ConfigMap},
						Key:                  vf.Key,
					},
				}
			}
			params = append(params, wp)
		}
		spec.Arguments.Parameters = params
	}
	artifacts, err := globalArtifacts(wf.Artifacts)
	if err != nil {
		return nil, err
	}
	spec.Arguments.Artifacts = artifacts

	// Emit metadata.generateName when the source used it (preserved verbatim,
	// trailing dash and all), otherwise metadata.name. Keeping the two distinct is
	// what lets an imported Workflow that used generateName round-trip faithfully
	// instead of collapsing to a fixed name.
	var meta metav1.ObjectMeta
	if wf.GenerateName != "" {
		meta = metav1.ObjectMeta{GenerateName: wf.GenerateName}
	} else {
		// Argo refuses a longer name, and a CronWorkflow's runs append -<unix time> to it.
		limit := 63
		if wf.Kind == workflowpkg.CronWorkflowKind {
			limit = 52
		}
		meta = metav1.ObjectMeta{Name: fitName(sanitizeName(wf.Name), limit)}
	}
	if err := applySettings(&meta, &spec, wf.Settings, renamed); err != nil {
		return nil, err
	}
	if len(stepTypes) > 0 {
		hint, err := json.Marshal(stepTypes)
		if err != nil {
			return nil, err
		}
		if meta.Annotations == nil {
			meta.Annotations = map[string]string{}
		}
		meta.Annotations[ir.StepTypesAnnotation] = string(hint)
	}

	return &buildResult{
		wf:                wf,
		meta:              meta,
		byName:            byName,
		nameOrder:         nameOrder,
		tasks:             tasks,
		renamed:           renamed,
		dagName:           dagName,
		epName:            epName,
		synthesizeWrapper: synthesizeWrapper,
		spec:              spec,
	}, nil
}

// processGraph turns a node/edge graph into its deduped leaf templates (byName,
// with nameOrder preserving first-seen order) and the synthesized DAG tasks that
// reference them. build uses it for the top-level workflow and reconstructSubflow
// uses it (recursively) for a subflow node's inner graph, so raw, catalog-ref,
// subflow and blueprint nodes are materialized identically at every nesting level.
//
// It also returns sourced, the names a node brought in from the source manifest
// under that same name. A typed leaf is re-emitted under a content-hash name and
// so sources none, which separates a template a node carried from one a blueprint
// happens to have named the same way.
//
// epName is the entrypoint the caller may synthesize a wrapper under. A blueprint
// that mints that same name is suffixed to avoid a collision.
func processGraph(nodeList []ir.Node, edges []ir.Edge, renamed map[string]string, extras map[string]json.RawMessage, epName string, prefer map[string]leafPref) (map[string]wfv1.Template, []string, []wfv1.DAGTask, map[string]bool, error) {
	nodes, err := indexNodes(nodeList)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	order, err := topoSort(nodeList, edges)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// Materialize each node's template and dedupe by name: instances that yield
	// the same template name share one emitted template. nameOrder records the
	// first-seen order of the distinct template names so leaf templates emit in
	// source order (the node list already arrives in source order from the
	// decompiler), a closer match to hand-written YAML than alphabetical.
	nodeTemplate := make(map[string]string, len(nodeList))
	itemArgs := map[string][]wfv1.Parameter{}
	byName := map[string]wfv1.Template{}
	sourced := map[string]bool{}
	var nameOrder []string
	record := func(tmpl wfv1.Template) {
		if _, ok := byName[tmpl.Name]; !ok {
			byName[tmpl.Name] = tmpl
			nameOrder = append(nameOrder, tmpl.Name)
		}
	}
	for _, n := range nodeList {
		// Raw passthrough node: its template body is carried verbatim in n.Raw.
		// Emit it under its own name (falling back to the node id) and reference
		// it from the task. No blueprint, config or Advanced handling applies.
		if n.TypeID == registry.RawTemplateTypeID {
			// An inline body rides on the task instead, so record no template for it.
			if n.Inline {
				continue
			}
			tmpl, err := rawTemplate(n)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			nodeTemplate[n.ID] = tmpl.Name
			sourced[tmpl.Name] = true
			record(tmpl)
			continue
		}
		// Catalog-ref node: references a foreign WorkflowTemplate via templateRef and
		// emits NO local template body (buildTask sets task.TemplateRef instead). Leave
		// nodeTemplate[n.ID] empty so no spurious child template is recorded for it.
		if n.TypeID == registry.CatalogRefTypeID {
			continue
		}
		// Subflow node: reconstruct the nested DAG/Steps template (its shell with the
		// body re-synthesized from the inner graph) plus every inner leaf, recursively.
		// The parent task references the nested template by name; the nested template
		// and its leaves are emitted as sibling templates (Argo's template list is flat).
		if n.TypeID == registry.SubflowTypeID {
			nested, innerLeaves, err := reconstructSubflow(n, renamed, extras, epName, prefer)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			nodeTemplate[n.ID] = nested.Name
			sourced[nested.Name] = true
			record(nested)
			for _, leaf := range innerLeaves {
				record(leaf)
			}
			continue
		}
		bp, _ := registry.Resolve(n.TypeID, n.NodeVersion) // already validated in indexNodes
		tmpl := bp.Template(n.Config)
		if n.TypeID == "run-script" || n.TypeID == "run-container" {
			// Hashed like the suffixes below, so the exported versions still count under the step type.
			if left := registry.DropUnusedFiles(n.Config, &tmpl, filesEdge(edges, n.ID, true), filesEdge(edges, n.ID, false)); left != "" {
				tmpl.Name += "-" + extrasHash([]byte(left))
			}
		}
		// An Advanced block layers template-scoped knobs onto this instance. Since
		// those are baked into the template body, the name must vary with them so
		// two same-type instances with different Advanced blocks emit distinct
		// templates and dedup stays correct.
		if n.Advanced != nil {
			if err := applyTemplateAdvanced(&tmpl, n.Advanced); err != nil {
				return nil, nil, nil, nil, err
			}
			tmpl.Name = tmpl.Name + "-" + advancedHash(n.Advanced)
		}
		// Rescued keys are merged onto the emitted body by name, so they have to vary it too.
		if ex := extras[n.SourceTemplate]; len(ex) > 0 {
			tmpl.Name = tmpl.Name + "-" + extrasHash(ex)
		}
		if loops(n) {
			args, err := hoistItemReads(&tmpl)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("node %q: %w", n.ID, err)
			}
			if len(args) > 0 {
				key, _ := json.Marshal(args)
				tmpl.Name = tmpl.Name + "-" + extrasHash(key)
				itemArgs[n.ID] = args
			}
		}
		// The wrapper synthesized under epName owns that name; suffixing keeps the blueprint prefix, so re-import still types it.
		if tmpl.Name == epName && n.SourceTemplate != epName {
			body, err := json.Marshal(tmpl)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("node %q: marshal template: %w", n.ID, err)
			}
			tmpl.Name = tmpl.Name + "-" + extrasHash(body)
		}
		nodeTemplate[n.ID] = tmpl.Name
		if n.SourceTemplate != "" && n.SourceTemplate != tmpl.Name {
			renamed[n.SourceTemplate] = tmpl.Name
		}
		// A leaf whose source name survived the blueprint round trip is still the source's.
		if n.SourceTemplate == tmpl.Name {
			sourced[tmpl.Name] = true
		}
		if _, ok := prefer[tmpl.Name]; !ok {
			prefer[tmpl.Name] = leafPref{base: stepBase(n), source: n.SourceTemplate, typeID: n.TypeID}
		}
		record(tmpl)
	}

	// A typed leaf is emitted under a content-hash name, so any reference not
	// rebuilt from the graph (a verbatim/recursive raw body's own task or step
	// refs) still names the original template. Rewrite those refs in the
	// materialized bodies. spec.onExit and spec.hooks are rewritten by the caller
	// via the same renamed map.
	if len(renamed) > 0 {
		for name, tmpl := range byName {
			rewriteTemplateRefs(&tmpl, renamed)
			byName[name] = tmpl
		}
	}

	taskNames := taskNameMap(nodeList)
	tasks := make([]wfv1.DAGTask, 0, len(order))
	for _, id := range order {
		task, err := buildTask(nodes[id], edges, nodes, nodeTemplate[id], taskNames)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		task.Arguments.Parameters = append(task.Arguments.Parameters, itemArgs[id]...)
		tasks = append(tasks, task)
	}
	// A hook or onExit names a template by its original name, which a typed leaf loses.
	for i := range tasks {
		if tasks[i].OnExit != "" {
			tasks[i].OnExit = renameRef(renamed, tasks[i].OnExit)
		}
		for ev, h := range tasks[i].Hooks {
			h.Template = renameRef(renamed, h.Template)
			tasks[i].Hooks[ev] = h
		}
	}
	markUnsuppliedArtifactsOptional(byName, nodeTemplate, nodes, order, tasks)
	return byName, nameOrder, tasks, sourced, nil
}

// filesEdge reports a data edge into (fed) or out of the node's "repo" port.
func filesEdge(edges []ir.Edge, nodeID string, fed bool) bool {
	return slices.ContainsFunc(edges, func(e ir.Edge) bool {
		end := e.From
		if fed {
			end = e.To
		}
		return e.Kind == ir.EdgeData && end.NodeID == nodeID && end.Port == "repo"
	})
}

// markUnsuppliedArtifactsOptional flags every input artifact of a materialized
// leaf that the task invoking it does not supply. Argo refuses the whole
// submission over one of those, with "inputs.artifacts.<name> was not supplied"
// at workflow/common/util.go in v4.1.0, and a node reached only by control edges
// is a normal shape for templates (a script that needs no working tree), so the
// flag lets the executor skip the artifact and run the step.
//
// Templates are deduped by name, so a body shared by a wired task and an unwired
// one is flagged; the wired caller still supplies its argument, which wins over
// the flag. Raw, catalog-ref and subflow nodes are skipped: their bodies are
// carried verbatim and are not the compiler's to rewrite.
func markUnsuppliedArtifactsOptional(byName map[string]wfv1.Template, nodeTemplate map[string]string, nodes map[string]ir.Node, order []string, tasks []wfv1.DAGTask) {
	unsupplied := map[string]map[string]bool{}
	for i, id := range order {
		n := nodes[id]
		if n.TypeID == registry.RawTemplateTypeID || n.TypeID == registry.CatalogRefTypeID || n.TypeID == registry.SubflowTypeID {
			continue
		}
		tmpl, ok := byName[nodeTemplate[id]]
		if !ok {
			continue
		}
		for _, in := range tmpl.Inputs.Artifacts {
			// An artifact carrying its own location needs no caller, which is the same test Argo applies.
			if in.Optional || in.HasLocationOrKey() {
				continue
			}
			if tasks[i].Arguments.GetArtifactByName(in.Name) != nil {
				continue
			}
			if unsupplied[nodeTemplate[id]] == nil {
				unsupplied[nodeTemplate[id]] = map[string]bool{}
			}
			unsupplied[nodeTemplate[id]][in.Name] = true
		}
	}
	for name, arts := range unsupplied {
		tmpl := byName[name]
		for i := range tmpl.Inputs.Artifacts {
			if arts[tmpl.Inputs.Artifacts[i].Name] {
				tmpl.Inputs.Artifacts[i].Optional = true
			}
		}
		byName[name] = tmpl
	}
}

// reconstructSubflow rebuilds a subflow node's nested template and its inner leaf
// templates. It re-synthesizes the nested template's DAG body from the recursively
// decompiled inner graph and re-attaches it to the preserved shell (name, inputs,
// outputs and every template-level knob), so the nested template round-trips while
// its inner nodes stay editable. The returned leaves are the inner graph's deduped
// leaf templates, which the caller emits as siblings.
//
// epName rides along because those siblings land in one flat template list with
// the synthesized wrapper, so an inner leaf can collide with it just as an outer
// one can.
func reconstructSubflow(n ir.Node, renamed map[string]string, extras map[string]json.RawMessage, epName string, prefer map[string]leafPref) (wfv1.Template, []wfv1.Template, error) {
	var cfg ir.SubflowConfig
	if err := json.Unmarshal(n.Config, &cfg); err != nil {
		return wfv1.Template{}, nil, fmt.Errorf("node %q: unmarshal subflow config: %w", n.ID, err)
	}
	// Argo's template list is flat, so an inner leaf's rename belongs to the whole spec.
	// An inner name is not a candidate for the outer entrypoint, so sourced is dropped.
	byName, nameOrder, tasks, _, err := processGraph(declareReadFiles(cfg.Nodes, cfg.Shell), cfg.Edges, renamed, extras, epName, prefer)
	if err != nil {
		return wfv1.Template{}, nil, fmt.Errorf("node %q: reconstruct subflow: %w", n.ID, err)
	}
	// Import re-scoped a steps shell to {{tasks.}}; only undo it if steps come back.
	var groups []wfv1.ParallelSteps
	shellRaw := cfg.Shell
	if cfg.Kind == ir.ShapeSteps {
		if g, ok := tasksToSteps(tasks); ok {
			groups = g
			shellRaw = json.RawMessage(rescopeJSON(cfg.Shell))
		}
	}
	var shell wfv1.Template
	if err := json.Unmarshal(shellRaw, &shell); err != nil {
		return wfv1.Template{}, nil, fmt.Errorf("node %q: unmarshal subflow shell: %w", n.ID, err)
	}
	// Re-attach the synthesized DAG body. A dag-kind shell keeps its dag-level knobs
	// (target, failFast); a steps-kind shell has no DAG yet, so create one.
	shell.Steps = nil
	switch {
	case groups != nil:
		shell.DAG, shell.Steps = nil, groups
	case shell.DAG != nil:
		shell.DAG.Tasks = tasks
	default:
		shell.DAG = &wfv1.DAGTemplate{Tasks: tasks}
	}
	if shell.Name == "" {
		shell.Name = n.ID
	}
	leaves := make([]wfv1.Template, 0, len(nameOrder))
	for _, name := range nameOrder {
		leaves = append(leaves, byName[name])
	}
	return shell, leaves, nil
}

// leafTemplates returns the deduped leaf templates in first-seen (source) order:
// the node templates (byName, ordered by nameOrder) followed by the raw
// passthrough templates a node didn't already emit. Both strategies share it so
// the set of distinct bodies is identical. seen tracks names already claimed by
// the caller (e.g. a synthesized wrapper) so the leaves skip collisions.
func (r *buildResult) leafTemplates(seen map[string]bool) ([]wfv1.Template, error) {
	var out []wfv1.Template
	for _, name := range r.nameOrder {
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, r.byName[name])
	}
	// Passthrough templates the importer could not model as nodes are appended
	// verbatim, skipping any whose name a node already emitted (dedup).
	for _, raw := range r.wf.RawTemplates {
		var tmpl wfv1.Template
		if err := json.Unmarshal(raw, &tmpl); err != nil {
			return nil, fmt.Errorf("unmarshal raw template: %w", err)
		}
		if seen[tmpl.Name] {
			continue
		}
		// A verbatim passthrough template can reference a typed leaf re-emitted
		// under a content-hash name; rewrite those internal refs.
		rewriteTemplateRefs(&tmpl, r.renamed)
		seen[tmpl.Name] = true
		out = append(out, tmpl)
	}
	return out, nil
}

// wrapperTemplate builds the synthesized entrypoint DAG template from the given
// tasks, carrying the graph-level parallelism and fail-fast knobs the source
// entrypoint template had (recovered onto Settings). Both emit strategies use it
// so the wrapper is identical apart from local-vs-ref task wiring.
func (r *buildResult) wrapperTemplate(tasks []wfv1.DAGTask) (wfv1.Template, error) {
	t := wfv1.Template{Name: r.dagName}
	// A steps source stays steps whenever the graph still layers cleanly.
	if r.wf.EntrypointShape == ir.ShapeSteps {
		if groups, ok := tasksToSteps(tasks); ok {
			t.Steps = groups
		}
	}
	if t.Steps == nil {
		t.DAG = &wfv1.DAGTemplate{Tasks: tasks}
	}
	// The declared I/O the source wrapper carried; nothing on the canvas rebuilds it.
	if len(r.wf.EntrypointInputs) > 0 {
		_ = json.Unmarshal(r.wf.EntrypointInputs, &t.Inputs)
	}
	if len(r.wf.EntrypointOutputs) > 0 {
		_ = json.Unmarshal(r.wf.EntrypointOutputs, &t.Outputs)
	}
	if len(r.wf.EntrypointMetadata) > 0 {
		_ = json.Unmarshal(r.wf.EntrypointMetadata, &t.Metadata)
	}
	bindWorkflowArtifacts(&t, r.spec.Arguments.Artifacts)
	if s := r.wf.Settings; s != nil {
		t.Parallelism = s.DagParallelism
		t.FailFast = s.DagFailFast
		if t.DAG != nil {
			t.DAG.Target = s.DagTarget
			t.DAG.FailFast = s.DagSchedulingFailFast
		}
		if s.DagMetrics != "" {
			var m wfv1.Metrics
			if err := parseYAMLControl("settings dagMetrics", s.DagMetrics, &m); err != nil {
				return t, err
			}
			t.Metrics = &m
		}
	}
	return t, nil
}

// bindWorkflowArtifacts rewrites a task that reads {{workflow.artifacts.X}} to read
// {{inputs.artifacts.X}} and declares X as an input of the entrypoint template. The
// authored form is what a canvas writes for a workflow-level input artifact, but Argo
// resolves no such tag: the controller fails the workflow with "failed to resolve
// {{workflow.artifacts.X}}" before any step runs. Argo binds spec.arguments.artifacts
// to the entrypoint template's inputs by name, so that is where a task reads them.
// Only names spec.arguments declares are touched.
func bindWorkflowArtifacts(t *wfv1.Template, declared []wfv1.Artifact) {
	if len(declared) == 0 {
		return
	}
	isDeclared := map[string]bool{}
	for _, a := range declared {
		isDeclared[a.Name] = true
	}
	used := map[string]bool{}
	rewrite := func(args *wfv1.Arguments) {
		if len(args.Artifacts) == 0 {
			return
		}
		arts := make([]wfv1.Artifact, len(args.Artifacts))
		copy(arts, args.Artifacts)
		for i, a := range arts {
			rest, hasPrefix := strings.CutPrefix(a.From, "{{workflow.artifacts.")
			name, hasSuffix := strings.CutSuffix(rest, "}}")
			if hasPrefix && hasSuffix && isDeclared[name] {
				arts[i].From = "{{inputs.artifacts." + name + "}}"
				used[name] = true
			}
		}
		args.Artifacts = arts
	}
	if t.DAG != nil {
		tasks := make([]wfv1.DAGTask, len(t.DAG.Tasks))
		copy(tasks, t.DAG.Tasks)
		for i := range tasks {
			rewrite(&tasks[i].Arguments)
		}
		t.DAG.Tasks = tasks
	}
	if t.Steps != nil {
		groups := make([]wfv1.ParallelSteps, len(t.Steps))
		for i, g := range t.Steps {
			groups[i].Steps = make([]wfv1.WorkflowStep, len(g.Steps))
			copy(groups[i].Steps, g.Steps)
			for j := range groups[i].Steps {
				rewrite(&groups[i].Steps[j].Arguments)
			}
		}
		t.Steps = groups
	}
	have := map[string]bool{}
	for _, a := range t.Inputs.Artifacts {
		have[a.Name] = true
	}
	for _, a := range declared {
		if used[a.Name] && !have[a.Name] {
			t.Inputs.Artifacts = append(t.Inputs.Artifacts, wfv1.Artifact{Name: a.Name})
		}
	}
}

// emitMonolith reproduces the historical single-doc assembly: one manifest whose
// spec.templates holds the synthesized wrapper DAG (when any) inline alongside
// every leaf template. This path is byte-for-byte identical to the pre-decompose
// output and backs Compile.
func emitMonolith(r *buildResult) (*Bundle, error) {
	seen := map[string]bool{}
	var templates []wfv1.Template
	if r.synthesizeWrapper {
		wrapper, err := r.wrapperTemplate(r.tasks)
		if err != nil {
			return nil, err
		}
		templates = append(templates, wrapper)
		seen[r.dagName] = true
	}
	leaves, err := r.leafTemplates(seen)
	if err != nil {
		return nil, err
	}
	templates = append(templates, leaves...)

	// When a wrapper DAG was synthesized, that DAG is the entrypoint (its name is
	// dagName, the original entrypoint). Otherwise the entrypoint points at an
	// already-emitted template: a raw passthrough template (zero-node import) or
	// the single bare leaf template (single-leaf import), both named epName.
	specEntrypoint := r.epName
	if r.synthesizeWrapper {
		specEntrypoint = r.dagName
	}
	spec := r.spec
	spec.Entrypoint = specEntrypoint
	spec.Templates = templates
	// No wrapper synthesized and no entrypoint in the source, so a defaulted "main" would name nothing. Covers a ref-only workflow, whose entrypoint belongs to the referenced spec.
	if !r.synthesizeWrapper && r.wf.Entrypoint == "" {
		spec.Entrypoint = ""
	}
	if err := checkTemplateRefAlone(&spec); err != nil {
		return nil, err
	}

	obj := wrap(&spec, r.meta, r.wf)
	out, err := marshalMerged(obj, r)
	if err != nil {
		return nil, fmt.Errorf("marshal %s: %w", r.wf.Kind, err)
	}
	return &Bundle{Root: out, Combined: out}, nil
}

// checkTemplateRefAlone refuses a spec carrying both a workflowTemplateRef and
// templates of its own. validate.Workflow rejects that pair before anything is
// persisted (WorkflowTemplateRefFields, argo-workflows v4.1.0
// workflow/validate/validate.go), for every kind that funnels through it and
// whatever the controller's templateReferencing setting, so the object is never
// created and the connector has nothing to watch. Two routes lead here: the
// Inspector's "Run WorkflowTemplate (ref)" field sits in workflow settings whatever
// is on the canvas, and an imported manifest keeps the templates it arrived with.
// Failing the compile puts the answer in the editor's live preview and keeps a
// publish from writing the same dead manifest to a repo.
func checkTemplateRefAlone(spec *wfv1.WorkflowSpec) error {
	if spec.WorkflowTemplateRef == nil || len(spec.Templates) == 0 {
		return nil
	}
	names := make([]string, 0, len(spec.Templates))
	for i := range spec.Templates {
		names = append(names, spec.Templates[i].Name)
	}
	return fmt.Errorf("this workflow references the WorkflowTemplate %q and also defines templates of its own (%s), which Argo refuses when the Workflow is created. Clear \"Run WorkflowTemplate (ref)\" under the workflow's Advanced settings to run these templates here, or move them onto %q and drop them here",
		spec.WorkflowTemplateRef.Name, strings.Join(names, ", "), spec.WorkflowTemplateRef.Name)
}

// emitDecomposed emits each distinct leaf template body as its own standalone
// WorkflowTemplate (metadata.name = the leaf's content-varying name, entrypoint =
// that name, spec.templates = [that single template]), and a root manifest whose
// synthesized DAG rewrites each local task.template into a task.templateRef
// pointing at the matching child WorkflowTemplate. Dedup is inherited from
// build(): identical bodies already collapse to one leaf, so identical nodes
// share one child WFT.
//
// When there is no synthesized wrapper (a pure passthrough or single bare-leaf
// import), there is nothing to reference apart, so it falls back to the monolith
// assembly: decomposition only makes sense for a DAG of referencing tasks.
func emitDecomposed(r *buildResult) (*Bundle, error) {
	if !r.synthesizeWrapper {
		return emitMonolith(r)
	}

	// Each leaf becomes a standalone child WorkflowTemplate. leafTemplates yields
	// them in source order; the wrapper DAG name is reserved so a leaf never
	// collides with it (it never does, since the wrapper is synthesized, but this
	// mirrors the monolith bookkeeping).
	seen := map[string]bool{r.dagName: true}
	leaves, err := r.leafTemplates(seen)
	if err != nil {
		return nil, err
	}

	// childEntrypoint maps a leaf name to the entrypoint of its child WFT. For a
	// leaf, the WFT name and its single template share the same name, so the
	// entrypoint is the leaf name itself.
	children := make([]ChildManifest, 0, len(leaves))
	childEntrypoint := make(map[string]string, len(leaves))
	var childDocs [][]byte
	for _, leaf := range leaves {
		childEntrypoint[leaf.Name] = leaf.Name
		childSpec := r.spec
		childSpec.Arguments = wfv1.Arguments{} // args live on the referencing task, not the child
		// Same reasoning one field over: the handler belongs to the workflow that
		// fails, not to a template it happened to call. Carrying it also left the
		// root's handler name in every child, where nothing defines it, so each
		// published child named a template that does not exist.
		childSpec.OnExit = ""
		childSpec.Entrypoint = leaf.Name
		childSpec.Templates = []wfv1.Template{leaf}
		childMeta := metav1.ObjectMeta{Name: leaf.Name}
		if r.wf.Settings != nil && r.wf.Settings.Namespace != "" {
			childMeta.Namespace = r.wf.Settings.Namespace
		}
		child := &wfv1.WorkflowTemplate{
			TypeMeta: metav1.TypeMeta{
				APIVersion: wfv1.SchemeGroupVersion.String(),
				Kind:       workflowpkg.WorkflowTemplateKind,
			},
			ObjectMeta: childMeta,
			Spec:       childSpec,
		}
		yamlOut, err := marshalMerged(child, r)
		if err != nil {
			return nil, fmt.Errorf("marshal child %q: %w", leaf.Name, err)
		}
		children = append(children, ChildManifest{
			Name: leaf.Name,
			Kind: workflowpkg.WorkflowTemplateKind,
			YAML: yamlOut,
		})
		childDocs = append(childDocs, yamlOut)
	}

	// Root: the synthesized wrapper DAG, with each task's local template reference
	// rewritten to a templateRef at its child WorkflowTemplate. Arguments/Depends/
	// When/WithParam/WithItems/WithSequence are left untouched.
	rootTasks := make([]wfv1.DAGTask, len(r.tasks))
	for i, t := range r.tasks {
		if t.Template != "" {
			ep := childEntrypoint[t.Template]
			if ep == "" {
				ep = t.Template
			}
			t.TemplateRef = &wfv1.TemplateRef{Name: t.Template, Template: ep}
			t.Template = ""
		}
		rootTasks[i] = t
	}

	rootSpec := r.spec
	rootSpec.Entrypoint = r.dagName
	rootWrapper, err := r.wrapperTemplate(rootTasks)
	if err != nil {
		return nil, err
	}
	rootSpec.Templates = []wfv1.Template{rootWrapper}
	if err := checkTemplateRefAlone(&rootSpec); err != nil {
		return nil, err
	}
	rootObj := wrap(&rootSpec, r.meta, r.wf)
	rootYAML, err := marshalMerged(rootObj, r)
	if err != nil {
		return nil, fmt.Errorf("marshal root %s: %w", r.wf.Kind, err)
	}

	// Combined: children first, then root, joined by the YAML doc separator.
	docs := append(childDocs, rootYAML)
	combined := bytes.Join(docs, []byte(docSep))

	return &Bundle{Root: rootYAML, Children: children, Combined: combined}, nil
}

// applySettings maps optional workflow settings onto the WorkflowTemplate's
// metadata and spec. Each field is applied only when it carries a value, so an
// absent (or empty) settings block leaves the output untouched: the Argo fields
// are all omitempty and serialize to nothing.
func applySettings(meta *metav1.ObjectMeta, spec *wfv1.WorkflowSpec, s *ir.Settings, renamed map[string]string) error {
	if s == nil {
		return nil
	}
	if s.Namespace != "" {
		meta.Namespace = s.Namespace
	}
	if len(s.Labels) > 0 {
		meta.Labels = s.Labels
	}
	if len(s.Annotations) > 0 {
		meta.Annotations = s.Annotations
	}
	if s.ServiceAccountName != "" {
		spec.ServiceAccountName = s.ServiceAccountName
	}
	if s.Parallelism != nil {
		spec.Parallelism = s.Parallelism
	}
	if s.Priority != nil {
		spec.Priority = s.Priority
	}
	if s.PodResources != nil {
		res, err := buildResources(s.PodResources)
		if err != nil {
			return err
		}
		spec.PodResources = &res
	}
	spec.ResourceClaims = buildResourceClaims(s.ResourceClaims)
	if s.Semaphore != nil && s.Semaphore.ConfigMap != "" && s.Semaphore.Key != "" {
		if spec.Synchronization == nil {
			spec.Synchronization = &wfv1.Synchronization{}
		}
		spec.Synchronization.Semaphores = append(spec.Synchronization.Semaphores, &wfv1.SemaphoreRef{
			ConfigMapKeyRef: &apiv1.ConfigMapKeySelector{
				LocalObjectReference: apiv1.LocalObjectReference{Name: s.Semaphore.ConfigMap},
				Key:                  s.Semaphore.Key,
			},
		})
	}
	if s.Mutex != nil && s.Mutex.Name != "" {
		if spec.Synchronization == nil {
			spec.Synchronization = &wfv1.Synchronization{}
		}
		spec.Synchronization.Mutexes = append(spec.Synchronization.Mutexes, &wfv1.Mutex{Name: s.Mutex.Name})
	}
	if s.Synchronization != "" && spec.Synchronization == nil {
		var sync wfv1.Synchronization
		if err := parseYAMLControl("settings synchronization", s.Synchronization, &sync); err != nil {
			return err
		}
		spec.Synchronization = &sync
	}
	if r := s.WorkflowTemplateRef; r != nil && r.Name != "" {
		spec.WorkflowTemplateRef = &wfv1.WorkflowTemplateRef{Name: r.Name, ClusterScope: r.ClusterScope}
	}
	if s.TTLSecondsAfterCompletion != nil || s.TTLSecondsAfterSuccess != nil || s.TTLSecondsAfterFailure != nil {
		spec.TTLStrategy = &wfv1.TTLStrategy{
			SecondsAfterCompletion: s.TTLSecondsAfterCompletion,
			SecondsAfterSuccess:    s.TTLSecondsAfterSuccess,
			SecondsAfterFailure:    s.TTLSecondsAfterFailure,
		}
	}
	if s.ActiveDeadlineSeconds != nil {
		spec.ActiveDeadlineSeconds = s.ActiveDeadlineSeconds
	}
	if s.PodGC != nil {
		pg := &wfv1.PodGC{
			Strategy:            wfv1.PodGCStrategy(s.PodGC.Strategy),
			DeleteDelayDuration: s.PodGC.DeleteDelay,
		}
		if len(s.PodGC.LabelSelector) > 0 {
			pg.LabelSelector = &metav1.LabelSelector{MatchLabels: s.PodGC.LabelSelector}
		}
		spec.PodGC = pg
	}
	if s.PodSpecPatch != "" {
		spec.PodSpecPatch = s.PodSpecPatch
	}
	if s.OnExit != "" {
		spec.OnExit = renameRef(renamed, s.OnExit)
	}
	if len(s.Hooks) > 0 {
		spec.Hooks = wfv1.LifecycleHooks{}
		for _, h := range s.Hooks {
			if h.Event == "" {
				continue
			}
			lh := wfv1.LifecycleHook{Template: renameRef(renamed, h.Template), Expression: h.Expression}
			spec.Hooks[wfv1.LifecycleEvent(h.Event)] = lh
		}
	}
	if s.TemplateDefaults != "" {
		var td wfv1.Template
		if err := parseYAMLControl("settings templateDefaults", s.TemplateDefaults, &td); err != nil {
			return err
		}
		spec.TemplateDefaults = &td
	}
	if s.Metrics != "" {
		var m wfv1.Metrics
		if err := parseYAMLControl("settings metrics", s.Metrics, &m); err != nil {
			return err
		}
		spec.Metrics = &m
	}
	for _, name := range s.ImagePullSecrets {
		if name != "" {
			spec.ImagePullSecrets = append(spec.ImagePullSecrets, apiv1.LocalObjectReference{Name: name})
		}
	}
	if r := s.ArtifactRepositoryRef; r != nil && (r.ConfigMap != "" || r.Key != "") {
		spec.ArtifactRepositoryRef = &wfv1.ArtifactRepositoryRef{ConfigMap: r.ConfigMap, Key: r.Key}
	}
	if s.ArtifactGCStrategy != "" {
		spec.ArtifactGC = &wfv1.WorkflowLevelArtifactGC{
			ArtifactGC: wfv1.ArtifactGC{Strategy: wfv1.ArtifactGCStrategy(s.ArtifactGCStrategy)},
		}
	}
	if s.ArchiveLogs != nil {
		spec.ArchiveLogs = s.ArchiveLogs
	}
	if d := s.DNSConfig; d != nil {
		dc := &apiv1.PodDNSConfig{Nameservers: d.Nameservers, Searches: d.Searches}
		for _, k := range sortedMapKeys(d.Options) {
			v := d.Options[k]
			dc.Options = append(dc.Options, apiv1.PodDNSConfigOption{Name: k, Value: &v})
		}
		spec.DNSConfig = dc
	}
	if p := s.PodDisruptionBudget; p != nil && (p.MinAvailable != "" || p.MaxUnavailable != "") {
		pdb := &policyv1.PodDisruptionBudgetSpec{}
		if p.MinAvailable != "" {
			v := intstr.Parse(p.MinAvailable)
			pdb.MinAvailable = &v
		}
		if p.MaxUnavailable != "" {
			v := intstr.Parse(p.MaxUnavailable)
			pdb.MaxUnavailable = &v
		}
		spec.PodDisruptionBudget = pdb
	}
	if m := s.PodMetadata; m != nil && (len(m.Labels) > 0 || len(m.Annotations) > 0) {
		spec.PodMetadata = &wfv1.Metadata{Labels: m.Labels, Annotations: m.Annotations}
	}
	if m := s.WorkflowMetadata; m != nil {
		wm := &wfv1.WorkflowMetadata{Labels: m.Labels, Annotations: m.Annotations}
		if len(m.LabelsFrom) > 0 {
			wm.LabelsFrom = make(map[string]wfv1.LabelValueFrom, len(m.LabelsFrom))
			for k, v := range m.LabelsFrom {
				wm.LabelsFrom[k] = wfv1.LabelValueFrom{Expression: v}
			}
		}
		if len(wm.Labels) > 0 || len(wm.Annotations) > 0 || len(wm.LabelsFrom) > 0 {
			spec.WorkflowMetadata = wm
		}
	}
	for _, v := range s.Volumes {
		if v.Name == "" {
			continue
		}
		vol := apiv1.Volume{Name: v.Name}
		// Source is the verbatim k8s volume source object; unmarshalling it into the
		// volume's inlined VolumeSource restores whichever source kind it carries.
		if len(v.Source) > 0 {
			if err := json.Unmarshal(v.Source, &vol.VolumeSource); err != nil {
				continue
			}
		}
		spec.Volumes = append(spec.Volumes, vol)
	}
	for _, v := range s.VolumeClaimTemplates {
		if v.Name == "" {
			continue
		}
		pvc := apiv1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: v.Name}}
		// Spec is the verbatim PVC spec object; unmarshalling it restores accessModes,
		// storage request, storageClassName and any other option unchanged.
		if len(v.Spec) > 0 {
			if err := json.Unmarshal(v.Spec, &pvc.Spec); err != nil {
				continue
			}
		}
		spec.VolumeClaimTemplates = append(spec.VolumeClaimTemplates, pvc)
	}
	return nil
}

// taskNameMap assigns each node a DAG task name: a sanitized, unique form of its
// user-given Name, or its ID when unnamed (preserving prior behaviour). Names are
// assigned in node order and de-duplicated with a numeric suffix so two nodes
// named the same still compile to distinct, valid tasks.
func taskNameMap(list []ir.Node) map[string]string {
	// Argo refuses a longer task name: workflowFieldMaxLength in workflow/validate/validate.go.
	const limit = 128
	names := make(map[string]string, len(list))
	seen := make(map[string]bool, len(list))
	for _, n := range list {
		base := n.ID
		if strings.TrimSpace(n.Name) != "" {
			base = sanitizeName(n.Name)
		} else if strings.TrimSpace(n.Label) != "" {
			base = sanitizeName(n.Label)
		}
		name := fitName(base, limit)
		for i := 2; seen[name]; i++ {
			// The cut leaves room for the suffix, so the suffix cannot push it past the limit.
			suffix := fmt.Sprintf("-%d", i)
			name = fitName(base, limit-len(suffix)) + suffix
		}
		seen[name] = true
		names[n.ID] = name
	}
	return names
}

// indexNodes maps node id to node and verifies every typeId resolves.
func indexNodes(list []ir.Node) (map[string]ir.Node, error) {
	m := make(map[string]ir.Node, len(list))
	for _, n := range list {
		if _, dup := m[n.ID]; dup {
			return nil, fmt.Errorf("duplicate node id %q", n.ID)
		}
		// Raw passthrough, catalog-ref and subflow nodes carry no blueprint typeId: a
		// raw node holds a verbatim template, a catalog-ref node a foreign templateRef,
		// a subflow node an inner graph. There is nothing to resolve; all three are
		// handled specially below.
		if n.TypeID != registry.RawTemplateTypeID && n.TypeID != registry.CatalogRefTypeID && n.TypeID != registry.SubflowTypeID {
			if _, err := registry.Resolve(n.TypeID, n.NodeVersion); err != nil {
				return nil, err
			}
		}
		m[n.ID] = n
	}
	return m, nil
}

// buildTask produces the DAG task for one node: its dependencies (from all
// incoming edges) and its arguments (config plus data-edge bindings).
func buildTask(node ir.Node, edges []ir.Edge, nodes map[string]ir.Node, templateName string, taskNames map[string]string) (wfv1.DAGTask, error) {
	// Raw passthrough nodes carry no config or ports; the task just references the
	// verbatim template by name. Its dependencies still come from control edges.
	var args wfv1.Arguments
	// A catalog-ref node references a foreign WorkflowTemplate by name (templateRef)
	// instead of a local template. Set below once the task is built.
	var templateRef *wfv1.TemplateRef
	if node.TypeID == registry.CatalogRefTypeID {
		var cfg ir.CatalogRefConfig
		if err := json.Unmarshal(node.Config, &cfg); err != nil {
			return wfv1.DAGTask{}, fmt.Errorf("node %q: unmarshal catalog-ref config: %w", node.ID, err)
		}
		templateRef = &wfv1.TemplateRef{Name: cfg.WFTName, Template: cfg.Template, ClusterScope: cfg.ClusterScope}
		// Config params become the task's parameter arguments, sorted for determinism.
		// Data-edge bindings are appended on top of these below, like any other node.
		for _, k := range sortedMapKeys(cfg.Params) {
			v := cfg.Params[k]
			args.Parameters = append(args.Parameters, wfv1.Parameter{Name: k, Value: wfv1.AnyStringPtr(v)})
		}
	} else if node.TypeID == registry.RawTemplateTypeID || node.TypeID == registry.SubflowTypeID {
		// A raw or subflow node's template body is shared across every task
		// referencing it, so its per-task arguments ride on the node. Restore them
		// onto the task so a diamond of four tasks over one `echo` template (raw), or
		// four tasks over one nested DAG (subflow), keeps its four distinct argument
		// sets. Data-edge bindings are appended below on top of these.
		if len(node.Arguments) > 0 {
			if err := json.Unmarshal(node.Arguments, &args); err != nil {
				return wfv1.DAGTask{}, fmt.Errorf("node %q: unmarshal arguments: %w", node.ID, err)
			}
		}
	} else {
		bp, err := registry.Resolve(node.TypeID, node.NodeVersion)
		if err != nil {
			return wfv1.DAGTask{}, err
		}
		args, err = bp.ConfigArguments(node.Config)
		if err != nil {
			return wfv1.DAGTask{}, err
		}
	}

	depSet := map[string]bool{}
	for _, e := range edges {
		if e.To.NodeID != node.ID {
			continue
		}
		if _, ok := nodes[e.From.NodeID]; !ok {
			return wfv1.DAGTask{}, fmt.Errorf("edge %q references unknown node %q", e.ID, e.From.NodeID)
		}
		depSet[taskNames[e.From.NodeID]] = true

		if e.Kind == ir.EdgeData {
			if err := bindDataEdge(&args, e, nodes, taskNames); err != nil {
				return wfv1.DAGTask{}, err
			}
		}
	}

	task := wfv1.DAGTask{
		Name:      taskNames[node.ID],
		Template:  templateName,
		Arguments: args,
	}
	// A catalog-ref node references a foreign WFT via templateRef and emits no local
	// template, so its Template is empty. Because emitDecomposed/emitMonolith only
	// rewrite tasks whose Template is non-empty, this task's templateRef is left
	// untouched by the decompose rewrite.
	if templateRef != nil {
		task.Template = ""
		task.TemplateRef = templateRef
	}
	// Emit Argo's enhanced `depends` string (task-a && task-b) instead of the
	// legacy `dependencies` list. Every incoming edge, data (artifact/param) or
	// control, is a dependency, so wiring two nodes' repo artifacts together
	// already orders them.
	if deps := sortedKeys(depSet); len(deps) > 0 {
		task.Depends = strings.Join(deps, " && ")
	}
	// An authored depends changes the outcome a step waits for, never which steps it waits on.
	if node.Depends != "" {
		if p := expression.Check(expression.Depends, node.Depends, expression.Scope{Wired: sortedKeys(depSet)}); p != nil {
			return wfv1.DAGTask{}, fmt.Errorf("step %q: depends %q: %s", taskNames[node.ID], node.Depends, p.Message)
		}
		task.Depends = node.Depends
	}
	// Fan-out and conditional knobs. A node carries at most one loop form; each is
	// emitted only when set, so an unset field leaves the task untouched.
	if node.ForEach != nil {
		task.WithParam = node.ForEach.Items
	}
	if len(node.WithItems) > 0 {
		items := make([]wfv1.Item, 0, len(node.WithItems))
		for _, raw := range node.WithItems {
			items = append(items, wfv1.Item{Value: raw})
		}
		task.WithItems = items
	}
	if node.WithSequence != nil {
		task.WithSequence = buildSequence(node.WithSequence)
	}
	if node.When != "" {
		task.When = node.When
	}
	// Lifecycle knobs the importer carried verbatim off the source task or step.
	if len(node.ContinueOn) > 0 {
		if err := json.Unmarshal(node.ContinueOn, &task.ContinueOn); err != nil {
			return wfv1.DAGTask{}, fmt.Errorf("node %q: unmarshal continueOn: %w", node.ID, err)
		}
	}
	if len(node.Hooks) > 0 {
		if err := json.Unmarshal(node.Hooks, &task.Hooks); err != nil {
			return wfv1.DAGTask{}, fmt.Errorf("node %q: unmarshal hooks: %w", node.ID, err)
		}
	}
	task.OnExit = node.OnExit
	// An inline node's body belongs on the task, not in spec.templates.
	if node.Inline {
		var inline wfv1.Template
		if err := json.Unmarshal(node.Raw, &inline); err != nil {
			return wfv1.DAGTask{}, fmt.Errorf("node %q: unmarshal inline template: %w", node.ID, err)
		}
		task.Template = ""
		task.Inline = &inline
	}
	return task, nil
}

// buildSequence maps an ir.Sequence onto Argo's *wfv1.Sequence. Each numeric
// bound is parsed with intstr.Parse so a plain integer emits as a number and an
// interpolation token stays a string; empty bounds are left unset.
func buildSequence(s *ir.Sequence) *wfv1.Sequence {
	seq := &wfv1.Sequence{Format: s.Format}
	if s.Count != "" {
		v := intstr.Parse(s.Count)
		seq.Count = &v
	}
	if s.Start != "" {
		v := intstr.Parse(s.Start)
		seq.Start = &v
	}
	if s.End != "" {
		v := intstr.Parse(s.End)
		seq.End = &v
	}
	return seq
}

// bindDataEdge resolves a data edge to an Argo interpolation token and injects
// it into the consumer's arguments under the consuming port's name.
func bindDataEdge(args *wfv1.Arguments, e ir.Edge, nodes map[string]ir.Node, taskNames map[string]string) error {
	producer := nodes[e.From.NodeID]
	// A raw passthrough or subflow producer has no blueprint ports to resolve. A
	// raw or subflow consumer already holds the token reference in its own node
	// arguments, but a typed consumer's reference survives only as this edge.
	if producer.TypeID == registry.RawTemplateTypeID || producer.TypeID == registry.SubflowTypeID {
		return bindFromUntyped(args, e, producer, nodes[e.To.NodeID], taskNames[producer.ID])
	}
	var outPort registry.Port
	var ok bool
	if producer.TypeID == registry.CatalogRefTypeID {
		// A catalog-ref step has no blueprint. Its outputs are the ones its config
		// copied from the catalogue item.
		for _, p := range registry.DeclaredPorts(producer.Config).Outputs {
			if p.Name == e.From.Port {
				outPort, ok = p, true
			}
		}
	} else {
		producerBP, err := registry.Get(producer.TypeID)
		if err != nil {
			return err
		}
		// Resolve the producer's output port from its static ports first, then from
		// the outputs its config declares (a plain container/script/etc. exposes no
		// static output ports, but preserves its source template's declared outputs in
		// config, surfaced as wireable ports on the canvas). Nodes with no such edge
		// are untouched.
		outPort, ok = registry.EffectiveOutputPort(producerBP, producer.Config, e.From.Port)
	}
	if !ok {
		return fmt.Errorf("edge %q: node %q has no output port %q", e.ID, producer.ID, e.From.Port)
	}
	producerTask := taskNames[producer.ID]

	switch outPort.Type {
	case registry.PortArtifact:
		token := fmt.Sprintf("{{tasks.%s.outputs.artifacts.%s}}", producerTask, e.From.Port)
		args.Artifacts = append(args.Artifacts, wfv1.Artifact{Name: e.To.Port, From: token})
	case registry.PortParameter:
		// Argo's implicit stdout capture lives at outputs.result, not under
		// outputs.parameters.<name>, so an auto-result port must reference it there.
		token := fmt.Sprintf("{{tasks.%s.outputs.parameters.%s}}", producerTask, e.From.Port)
		if outPort.AutoResult {
			token = fmt.Sprintf("{{tasks.%s.outputs.result}}", producerTask)
		}
		args.Parameters = append(args.Parameters, wfv1.Parameter{Name: e.To.Port, Value: wfv1.AnyStringPtr(token)})
	default:
		return fmt.Errorf("edge %q: unknown port type %q", e.ID, outPort.Type)
	}
	return nil
}

// bindFromUntyped binds an edge out of a raw or subflow producer into a typed
// consumer. The edge carries a file or a value as the consumer's input port and
// the producer's declared output agree, since one name can be both. A catalog-ref
// consumer's config does not name its inputs, so there the output alone decides.
func bindFromUntyped(args *wfv1.Arguments, e ir.Edge, producer, consumer ir.Node, producerTask string) error {
	if consumer.TypeID == registry.RawTemplateTypeID || consumer.TypeID == registry.SubflowTypeID {
		return nil
	}
	body := producer.Raw
	if producer.TypeID == registry.SubflowTypeID {
		var cfg ir.SubflowConfig
		if err := json.Unmarshal(producer.Config, &cfg); err != nil {
			return fmt.Errorf("node %q: unmarshal subflow config: %w", producer.ID, err)
		}
		body = cfg.Shell
	}
	// A template body declares its outputs in the shape DeclaredPorts reads.
	outputs := registry.DeclaredPorts(body).Outputs
	var inputs []registry.Port
	if consumer.TypeID == registry.CatalogRefTypeID {
		for _, o := range outputs {
			if o.Name == e.From.Port {
				inputs = append(inputs, registry.Port{Name: e.To.Port, Type: o.Type})
			}
		}
	} else {
		bp, err := registry.Get(consumer.TypeID)
		if err != nil {
			return err
		}
		inputs = append(bp.Ports().Inputs, registry.DeclaredPorts(consumer.Config).Inputs...)
	}
	for _, p := range inputs {
		if p.Name != e.To.Port || !slices.Contains(outputs, registry.Port{Name: e.From.Port, Type: p.Type}) {
			continue
		}
		switch {
		case p.Type == registry.PortArtifact && args.GetArtifactByName(p.Name) == nil:
			token := fmt.Sprintf("{{tasks.%s.outputs.artifacts.%s}}", producerTask, e.From.Port)
			args.Artifacts = append(args.Artifacts, wfv1.Artifact{Name: p.Name, From: token})
			return nil
		case p.Type == registry.PortParameter && args.GetParameterByName(p.Name) == nil:
			token := fmt.Sprintf("{{tasks.%s.outputs.parameters.%s}}", producerTask, e.From.Port)
			args.Parameters = append(args.Parameters, wfv1.Parameter{Name: p.Name, Value: wfv1.AnyStringPtr(token)})
			return nil
		}
	}
	return nil
}

// rawTemplate decodes a raw passthrough node's verbatim Argo template. Its name
// comes from the template body; if the body carries no name, the node id is used
// so the task reference and the emitted template still agree.
func rawTemplate(n ir.Node) (wfv1.Template, error) {
	var tmpl wfv1.Template
	if err := json.Unmarshal(n.Raw, &tmpl); err != nil {
		return wfv1.Template{}, fmt.Errorf("node %q: unmarshal raw template: %w", n.ID, err)
	}
	if tmpl.Name == "" {
		tmpl.Name = n.ID
	}
	return tmpl, nil
}

// renameRef maps an original template name to its emitted content-hash name when
// the compiler renamed it, or returns the name unchanged. Empty stays empty.
func renameRef(renamed map[string]string, name string) string {
	if nn, ok := renamed[name]; ok {
		return nn
	}
	return name
}

// rewriteTemplateRefs points every local reference in a template at its emitted content-hash name; a foreign templateRef is left alone.
func rewriteTemplateRefs(tmpl *wfv1.Template, renamed map[string]string) {
	if len(renamed) == 0 {
		return
	}
	if tmpl.DAG != nil {
		for i := range tmpl.DAG.Tasks {
			tk := &tmpl.DAG.Tasks[i]
			if tk.Template != "" {
				tk.Template = renameRef(renamed, tk.Template)
			}
			if tk.OnExit != "" {
				tk.OnExit = renameRef(renamed, tk.OnExit)
			}
			for ev, h := range tk.Hooks {
				h.Template = renameRef(renamed, h.Template)
				tk.Hooks[ev] = h
			}
			if tk.Inline != nil {
				rewriteTemplateRefs(tk.Inline, renamed)
			}
		}
	}
	for i := range tmpl.Steps {
		for j := range tmpl.Steps[i].Steps {
			st := &tmpl.Steps[i].Steps[j]
			if st.Template != "" {
				st.Template = renameRef(renamed, st.Template)
			}
			if st.OnExit != "" {
				st.OnExit = renameRef(renamed, st.OnExit)
			}
			for ev, h := range st.Hooks {
				h.Template = renameRef(renamed, h.Template)
				st.Hooks[ev] = h
			}
			if st.Inline != nil {
				rewriteTemplateRefs(st.Inline, renamed)
			}
		}
	}
}

// rawTemplateNamed reports whether any of the workflow's verbatim passthrough
// templates carries the given name. Used to keep the synthesized DAG from
// colliding with a raw template when naming it after the original entrypoint.
func rawTemplateNamed(raws []json.RawMessage, name string) bool {
	if name == "" {
		return false
	}
	for _, raw := range raws {
		var t struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			continue
		}
		if t.Name == name {
			return true
		}
	}
	return false
}

// sortedMapKeys returns a string map's keys in sorted order, for deterministic
// emission of list-from-map fields (e.g. dnsConfig options).
func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// multiChoice reports whether a param lists choices and has a JSON array as its
// default, which is how the launch form knows to offer a multi-select.
func multiChoice(p ir.Param) bool {
	if len(p.Enum) == 0 || p.Value == nil {
		return false
	}
	var picked []string
	return json.Unmarshal([]byte(*p.Value), &picked) == nil
}
