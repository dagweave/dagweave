// Package decompiler reverses the compiler: it turns an Argo WorkflowTemplate
// YAML back into the graph IR, so a YAML file can be imported onto the canvas.
//
// It round-trips this project's own emitted templates with fidelity, and is
// best-effort for other plain container/script/git templates. A task whose
// template it cannot map to a registered node type becomes a raw passthrough
// node carrying the template verbatim, and a non-DAG entrypoint is stored as
// raw templates, so any workflow imports, even if not everything is editable.
package decompiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
	apiv1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/expression"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// dataToken matches an Argo interpolation of another node's output, e.g.
// {{tasks.checkout.outputs.artifacts.repo}} (DAG) or
// {{steps.checkout.outputs.parameters.sha}} (steps). Both scopes are matched so
// that a steps entrypoint, flattened into DAG nodes, still recovers its data
// edges. Capture groups: producer, lane (parameters|artifacts), port.
var dataToken = regexp.MustCompile(`\{\{(?:tasks|steps)\.([^.}]+)\.outputs\.(parameters|artifacts)\.([^.}]+)\}\}`)

// resultToken matches a read of another node's implicit stdout capture, which
// Argo exposes at outputs.result rather than under outputs.parameters, so
// dataToken cannot see it. Capture group: producer.
var resultToken = regexp.MustCompile(`\{\{(?:tasks|steps)\.([^.}]+)\.outputs\.result\}\}`)

// stepScopeToken matches the leading `{{steps.` of any Argo interpolation that
// reads a sibling step's data, {{steps.NAME.outputs.result}},
// {{steps.NAME.outputs.parameters.x}}, {{steps.NAME.id}}, etc. (optional inner
// whitespace as Argo allows). It is used ONLY when a steps template is flattened
// into a synthesized DAG: there the steps.* scope no longer resolves (a dag
// template reads siblings via tasks.*), so the copied strings must be re-scoped.
// It anchors on `steps.` so {{workflow.*}}, {{inputs.*}} and
// {{item*}} tokens are left untouched.
var stepScopeToken = regexp.MustCompile(`\{\{(\s*)steps\.`)

// rewriteStepScope re-scopes {{steps.*}} references to {{tasks.*}} in s. Applied
// only to strings carried off a WorkflowStep onto a synthesized DAGTask.
func rewriteStepScope(s string) string {
	if s == "" {
		return s
	}
	return rewriteExprTags(stepScopeToken.ReplaceAllString(s, "{{${1}tasks."))
}

// rewriteExprTags rescopes the steps identifier inside each {{=...}} body, which the regex above cannot reach.
// The mirror of compiler/steps.go's rewriteExprTags: Argo ends a tag at the first }}, and so does this.
func rewriteExprTags(s string) string {
	var b strings.Builder
	for {
		open := strings.Index(s, "{{=")
		if open < 0 {
			b.WriteString(s)
			return b.String()
		}
		shut := strings.Index(s[open+3:], "}}")
		if shut < 0 {
			b.WriteString(s)
			return b.String()
		}
		shut += open + 3
		b.WriteString(s[:open+3])
		b.WriteString(rewriteExprScope(s[open+3 : shut]))
		s = s[shut:]
	}
}

// rewriteExprScope renames the steps identifier to tasks wherever expr-lang reads it as one. Both words are five
// letters, so every other offset stays put. Text that won't parse, or declares its own steps with let, is left as it is.
func rewriteExprScope(expr string) string {
	tree, err := parser.Parse(expr)
	if err != nil {
		return expr
	}
	var at []int
	shadowed := false
	ast.Walk(&tree.Node, exprVisitor(func(n ast.Node) {
		switch x := n.(type) {
		case *ast.IdentifierNode:
			if x.Value == "steps" {
				at = append(at, x.Location().From)
			}
		case *ast.VariableDeclaratorNode:
			shadowed = shadowed || x.Name == "steps"
		}
	}))
	if shadowed || len(at) == 0 {
		return expr
	}
	runes := []rune(expr)
	for _, i := range at {
		if i >= 0 && i+5 <= len(runes) && string(runes[i:i+5]) == "steps" {
			copy(runes[i:], []rune("tasks"))
		}
	}
	return string(runes)
}

type exprVisitor func(ast.Node)

func (v exprVisitor) Visit(n *ast.Node) { v(*n) }

const (
	rankStride = 180 // vertical spacing between topological ranks
	colStride  = 320 // horizontal spacing between siblings in one rank
)

// ManifestSpec reads an Argo document the way Decompile does and returns the
// bytes it actually read, the spec and the manifest kind. Reimplementing the
// kind-aware extraction elsewhere would leave two answers to "where is the spec"
// that could disagree; CronWorkflow nests it, the other kinds do not. The bytes
// come back normalized because a caller inspecting the document key by key must
// look at the form that was decoded, or it would call the deprecated singular
// lock, which dagweave accepts, an unknown field.
func ManifestSpec(data []byte) ([]byte, *wfv1.WorkflowSpec, string, error) {
	// Normalizing here and again inside extractManifest is a no-op the second time.
	data, err := upgradeLegacySynchronization(quoteYAML11Scalars(data))
	if err != nil {
		return nil, nil, "", err
	}
	_, spec, kind, _, err := extractManifest(data)
	return data, spec, kind, err
}

// Decompile parses an Argo manifest (Workflow, WorkflowTemplate,
// ClusterWorkflowTemplate or CronWorkflow) and reconstructs the graph IR.
func Decompile(data []byte) (*ir.Workflow, error) {
	data = quoteYAML11Scalars(data)
	meta, spec, kind, cron, err := extractManifest(data)
	if err != nil {
		return nil, err
	}
	types := readStepTypes(meta)

	// Preserve the metadata.name / metadata.generateName distinction. A source that
	// used generateName (a prefix Argo appends a random suffix to, e.g.
	// "conditional-") round-trips to generateName verbatim rather than being
	// flattened into a fixed name. workflowId still needs a stable string for the
	// canvas, so fall back to the trimmed generateName there only.
	name := meta.Name
	generateName := meta.GenerateName
	id := name
	if id == "" {
		id = strings.TrimSuffix(generateName, "-")
	}

	specExtras, cronExtras, templateExtras, err := collectExtras(data, kind, spec, types)
	if err != nil {
		return nil, err
	}

	artifacts, err := buildArtifacts(spec.Arguments)
	if err != nil {
		return nil, err
	}

	wf := &ir.Workflow{
		WorkflowID:     id,
		Name:           name,
		GenerateName:   generateName,
		Kind:           kind,
		Cron:           cron,
		Params:         buildParams(spec.Arguments),
		Artifacts:      artifacts,
		Settings:       buildSettings(meta, spec),
		SpecExtras:     specExtras,
		CronExtras:     cronExtras,
		TemplateExtras: templateExtras,
	}

	// A workflow whose spec is just a spec.workflowTemplateRef invokes an external
	// WorkflowTemplate and has no local templates of its own. It would otherwise fall
	// through to the zero-node fallback below and render a blank canvas. Represent the
	// ref as ONE display node so the canvas shows what it invokes (its target name,
	// cluster scope, entrypoint and passed arguments). The ref stays authoritative in
	// Settings.WorkflowTemplateRef, the compiler emits it from there and drops this
	// node before graph processing, so the round-trip is unchanged by the node.
	if r := spec.WorkflowTemplateRef; r != nil && r.Name != "" {
		// Argo merges these into the referenced spec, and spec.onExit may name one.
		wf.RawTemplates, err = marshalTemplates(spec.Templates)
		if err != nil {
			return nil, err
		}
		cfg := ir.WorkflowTemplateRefConfig{
			Name:         r.Name,
			ClusterScope: r.ClusterScope,
			Entrypoint:   spec.Entrypoint,
			Parameters:   buildParams(spec.Arguments),
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			return nil, fmt.Errorf("marshal workflow-template-ref config: %w", err)
		}
		wf.Entrypoint = spec.Entrypoint
		wf.Nodes = []ir.Node{{
			ID:     "workflow-template-ref",
			TypeID: registry.WorkflowTemplateRefTypeID,
			Name:   r.Name,
			Config: raw,
		}}
		wf.Edges = []ir.Edge{}
		return wf, nil
	}

	// Resolve the entrypoint's shape and turn it into a flat list of DAG tasks:
	//   - a DAG entrypoint uses its tasks directly;
	//   - a steps entrypoint is flattened, each step becoming a task whose
	//     dependencies are every step of the preceding group (steps->DAG is an
	//     intentional, equivalent transform: sequential groups become ordering
	//     edges, parallel steps within a group stay unordered);
	//   - a single leaf template (container/script/resource/suspend/http/...)
	//     becomes one task referencing itself.
	// Only a genuinely un-flattenable entrypoint falls back to the raw blob.
	tmpl := entrypointTemplate(spec)
	tasks, ok := entrypointTasks(tmpl)
	if !ok {
		// Phase 0 fallback: pass every template through verbatim and point the
		// compiled workflow at the original entrypoint.
		wf.Entrypoint = spec.Entrypoint
		wf.RawTemplates, err = marshalTemplates(spec.Templates)
		if err != nil {
			return nil, err
		}
		wf.Nodes = []ir.Node{}
		wf.Edges = []ir.Edge{}
		return wf, nil
	}

	nodes, absorbed, err := buildNodes(tasks, spec.Templates, nil, types)
	if err != nil {
		return nil, err
	}

	edges := buildEdges(tasks, nodes)
	carryAuthoredDepends(tasks, nodes, edges)
	// edges is required by the IR schema and must be an array, never null.
	if edges == nil {
		edges = []ir.Edge{}
	}
	if nodes == nil {
		nodes = []ir.Node{}
	}

	layout(nodes, tasks)

	// Preserve the original entrypoint name so the round-trip points at the same
	// template the source did:
	//   - A genuine DAG/Steps wrapper: the compiler synthesizes a DAG from these
	//     nodes and, given this name, emits it under that name so entrypoint and
	//     wrapper agree.
	//   - A single bare leaf entrypoint (a container/script/resource/... that is
	//     itself the entrypoint): the leaf template already exists among the
	//     emitted templates, so the compiler skips the synthesized wrapper and
	//     points the entrypoint straight at the leaf, no spurious "main" DAG.
	// Both cases just need the original name on the IR; the compiler decides
	// whether to wrap based on whether the name already names an emitted template.
	if tmpl != nil {
		wf.Entrypoint = tmpl.Name
	}
	// The flatten below is shape-blind, so record which shape the source used.
	if tmpl != nil && tmpl.DAG == nil && len(tmpl.Steps) > 0 {
		wf.EntrypointShape = ir.ShapeSteps
	}

	wf.Nodes = nodes
	wf.Edges = edges

	// The entrypoint DAG/steps template's parallelism and fail-fast are lost when
	// its tasks flatten into canvas nodes (the wrapper is synthesized fresh on
	// compile). Recover them onto settings so the synthesized wrapper gets them back.
	dagKnobs := tmpl != nil && tmpl.DAG != nil && (tmpl.DAG.Target != "" || tmpl.DAG.FailFast != nil)
	if tmpl != nil && (tmpl.DAG != nil || len(tmpl.Steps) > 0) &&
		(tmpl.Parallelism != nil || tmpl.FailFast != nil || tmpl.Metrics != nil || dagKnobs) {
		if wf.Settings == nil {
			wf.Settings = &ir.Settings{}
		}
		wf.Settings.DagParallelism = tmpl.Parallelism
		wf.Settings.DagFailFast = tmpl.FailFast
		if tmpl.DAG != nil {
			wf.Settings.DagTarget = tmpl.DAG.Target
			wf.Settings.DagSchedulingFailFast = tmpl.DAG.FailFast
		}
		if tmpl.Metrics != nil {
			if b, err := yaml.Marshal(tmpl.Metrics); err == nil {
				wf.Settings.DagMetrics = string(b)
			}
		}
	}

	// The wrapper's declared I/O goes the same way, and it is the caller's contract.
	if tmpl != nil && (tmpl.DAG != nil || len(tmpl.Steps) > 0) {
		if b, err := json.Marshal(tmpl.Inputs); err == nil && string(b) != "{}" {
			wf.EntrypointInputs = b
		}
		if b, err := json.Marshal(tmpl.Outputs); err == nil && string(b) != "{}" {
			wf.EntrypointOutputs = b
		}
		// Its own metadata block goes the same way, and no corpus example has one, so nothing but a hand-written test can catch it.
		if b, err := json.Marshal(tmpl.Metadata); err == nil && string(b) != "{}" {
			wf.EntrypointMetadata = b
		}
	}

	// Templates referenced only from the exit handler (spec.onExit), a lifecycle
	// hook, or a raw node's body (a step/DAG sub-template it calls) aren't nodes,
	// so they'd be dropped, leaving dangling references. Capture everything
	// reachable from the entrypoint and those hooks that no node already emits.
	consumed := map[string]bool{}
	if tmpl != nil {
		consumed[tmpl.Name] = true
	}
	for _, task := range tasks {
		consumed[task.Template] = true
	}
	// Templates a subflow node absorbed into an editable inner graph (the nested
	// DAG/Steps template and its inner leaves, recursively) are emitted by the
	// compiler's subflow reconstruction, not from spec.templates, so mark them
	// consumed too, or captureExtraTemplates would also grab them and double-emit.
	for name := range absorbed {
		consumed[name] = true
	}
	var roots []string
	if tmpl != nil {
		roots = append(roots, tmpl.Name)
	}
	if spec.OnExit != "" {
		roots = append(roots, spec.OnExit)
	}
	for _, h := range spec.Hooks {
		if h.Template != "" {
			roots = append(roots, h.Template)
		}
	}
	// A task's own exit handler and hooks name templates no task references.
	for _, task := range tasks {
		if task.OnExit != "" {
			roots = append(roots, task.OnExit)
		}
		for _, h := range task.Hooks {
			if h.Template != "" {
				roots = append(roots, h.Template)
			}
		}
	}
	if err := captureExtraTemplates(wf, spec, roots, consumed); err != nil {
		return nil, err
	}

	return wf, nil
}

// captureExtraTemplates appends the templates reachable from any of roots
// (transitively, via DAG task and step references) that no node already emits
// (consumed), to wf.RawTemplates as verbatim passthrough, so a template
// referenced only from spec.onExit, a lifecycle hook, or a raw node's body is
// preserved. Templates are appended in source order, deduped against any already
// captured.
func captureExtraTemplates(wf *ir.Workflow, spec *wfv1.WorkflowSpec, roots []string, consumed map[string]bool) error {
	reach := map[string]bool{}
	for _, r := range roots {
		for name := range collectReachable(spec.Templates, r) {
			reach[name] = true
		}
	}
	already := map[string]bool{}
	for _, raw := range wf.RawTemplates {
		var t struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &t) == nil {
			already[t.Name] = true
		}
	}
	for i := range spec.Templates {
		name := spec.Templates[i].Name
		if !reach[name] || consumed[name] || already[name] {
			continue
		}
		b, err := json.Marshal(&spec.Templates[i])
		if err != nil {
			return fmt.Errorf("marshal referenced template %q: %w", name, err)
		}
		wf.RawTemplates = append(wf.RawTemplates, b)
	}
	return nil
}

// collectReachable returns the local names reachable from root; an external templateRef is not followed.
func collectReachable(templates []wfv1.Template, root string) map[string]bool {
	byName := make(map[string]wfv1.Template, len(templates))
	for i := range templates {
		byName[templates[i].Name] = templates[i]
	}
	seen := map[string]bool{}
	var visit func(name string)
	var walk func(t *wfv1.Template)
	visit = func(name string) {
		if name == "" || seen[name] {
			return
		}
		t, ok := byName[name]
		if !ok {
			return
		}
		seen[name] = true
		walk(&t)
	}
	// An inline body is walked in place: it has no name, so seen cannot guard it.
	walk = func(t *wfv1.Template) {
		if t.DAG != nil {
			for _, task := range t.DAG.Tasks {
				visit(task.Template)
				visit(task.OnExit)
				for _, h := range task.Hooks {
					visit(h.Template)
				}
				if task.Inline != nil {
					walk(task.Inline)
				}
			}
		}
		for _, group := range t.Steps {
			for _, step := range group.Steps {
				visit(step.Template)
				visit(step.OnExit)
				for _, h := range step.Hooks {
					visit(h.Template)
				}
				if step.Inline != nil {
					walk(step.Inline)
				}
			}
		}
	}
	visit(root)
	return seen
}

// manifestKind is a lightweight envelope used only to read the manifest's kind
// before decoding the full spec, since CronWorkflow nests its spec differently.
type manifestKind struct {
	Kind string `json:"kind"`
}

// extractManifest returns the ObjectMeta, WorkflowSpec, source manifest kind and
// (for a CronWorkflow) the cron wrapper config, regardless of manifest kind.
// Workflow / WorkflowTemplate / ClusterWorkflowTemplate all carry the spec at
// spec.*; CronWorkflow nests it under spec.workflowSpec. The kind is preserved so
// the compiler re-emits the same manifest kind on the round-trip. An empty/absent
// kind defaults to WorkflowTemplate.
func extractManifest(data []byte) (*metav1.ObjectMeta, *wfv1.WorkflowSpec, string, *ir.CronConfig, error) {
	if _, err := yaml.YAMLToJSON(data); err != nil {
		return nil, nil, "", nil, yamlSyntaxError{err}
	}
	var kind manifestKind
	if err := yaml.Unmarshal(data, &kind); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field == "" {
			return nil, nil, "", nil, fmt.Errorf("the manifest has to be %s, not %s", jsonShape["object"], jsonShape[te.Value])
		}
		return nil, nil, "", nil, parseError("parse manifest YAML", err)
	}
	data, err := upgradeLegacySynchronization(data)
	if err != nil {
		return nil, nil, "", nil, err
	}

	k := kind.Kind
	if k == "" {
		k = "WorkflowTemplate"
	}

	if k == "CronWorkflow" {
		var cron wfv1.CronWorkflow
		if err := yaml.Unmarshal(data, &cron); err != nil {
			return nil, nil, "", nil, parseError("parse CronWorkflow YAML", err)
		}
		return &cron.ObjectMeta, &cron.Spec.WorkflowSpec, k, cronConfig(&cron.Spec), nil
	}

	// Workflow, WorkflowTemplate and ClusterWorkflowTemplate share the same
	// ObjectMeta + WorkflowSpec shape, so a Workflow decode covers all three.
	var w wfv1.Workflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		return nil, nil, "", nil, parseError("parse workflow YAML", err)
	}
	return &w.ObjectMeta, &w.Spec, k, nil, nil
}

// yamlSyntaxError is text that isn't YAML at all, said in words with the line the parser names.
type yamlSyntaxError struct{ err error }

func (e yamlSyntaxError) Unwrap() error { return e.err }

func (e yamlSyntaxError) Error() string {
	const msg = "This isn't valid YAML. Check "
	if m := yamlErrorLine.FindStringSubmatch(e.err.Error()); m != nil {
		return msg + "line " + m[1] + " and the lines just above and below it: indentation, colons and quotes."
	}
	return msg + "the indentation, colons and quotes."
}

// Detail is the parser's own message, shown only when asked for.
func (e yamlSyntaxError) Detail() string { return strings.TrimPrefix(e.err.Error(), "yaml: ") }

var yamlErrorLine = regexp.MustCompile(`line (\d+)`)

// parseError says which field has the wrong shape in words, not as Go's JSON type error.
func parseError(what string, err error) error {
	var te *json.UnmarshalTypeError
	if !errors.As(err, &te) || te.Field == "" {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%s: %s has to be %s, not %s", what, te.Field, shapeOf(te.Type.Kind()), jsonShape[te.Value])
}

var jsonShape = map[string]string{
	"string": "text", "number": "a number", "bool": "true or false",
	"array": "a list", "object": "a set of key: value fields",
}

func shapeOf(k reflect.Kind) string {
	switch k {
	case reflect.Slice, reflect.Array:
		return "a list"
	case reflect.Map, reflect.Struct:
		return "a set of key: value fields"
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "true or false"
	default:
		return "a number"
	}
}

// upgradeLegacySynchronization rewrites v3.5 singular locks into the v4-only lists.
func upgradeLegacySynchronization(data []byte) ([]byte, error) {
	j, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, fmt.Errorf("parse manifest YAML: %w", err)
	}
	var tree any
	if err := json.Unmarshal(j, &tree); err != nil {
		return nil, fmt.Errorf("parse manifest YAML: %w", err)
	}
	if !hoistSingularLocks(tree) {
		return data, nil
	}
	out, err := json.Marshal(tree)
	if err != nil {
		return nil, fmt.Errorf("rewrite legacy synchronization: %w", err)
	}
	return out, nil
}

// hoistSingularLocks visits every synchronization block; reports whether it changed one.
func hoistSingularLocks(v any) bool {
	changed := false
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if sync, ok := child.(map[string]any); ok && k == "synchronization" {
				changed = hoistLock(sync, "mutex", "mutexes") || changed
				changed = hoistLock(sync, "semaphore", "semaphores") || changed
			}
			changed = hoistSingularLocks(child) || changed
		}
	case []any:
		for _, child := range t {
			changed = hoistSingularLocks(child) || changed
		}
	}
	return changed
}

// hoistLock moves a singular lock to the front of its plural list.
func hoistLock(sync map[string]any, singular, plural string) bool {
	// Anything but an object is left alone: the decoder would choke on it in a list.
	one, ok := sync[singular].(map[string]any)
	if !ok {
		return false
	}
	delete(sync, singular)
	list, _ := sync[plural].([]any)
	sync[plural] = append([]any{one}, list...)
	return true
}

// cronConfig lifts the CronWorkflowSpec's scheduling knobs (everything outside
// the embedded WorkflowSpec) into the Argo-agnostic ir.CronConfig, so the cron
// wrapper round-trips. Only the modeled fields are copied; anything else on the
// spec rides along verbatim in ir.Workflow.CronExtras (see decompiler/extras.go).
func cronConfig(spec *wfv1.CronWorkflowSpec) *ir.CronConfig {
	// Argo v4 has only the Schedules list (no singular Schedule). Keep the IR
	// tidy: a lone schedule maps back to the singular field, many to the list.
	sched, scheds := "", spec.Schedules
	if len(scheds) == 1 {
		sched, scheds = scheds[0], nil
	}
	return &ir.CronConfig{
		Schedule:                   sched,
		Schedules:                  scheds,
		Timezone:                   spec.Timezone,
		ConcurrencyPolicy:          string(spec.ConcurrencyPolicy),
		StartingDeadlineSeconds:    spec.StartingDeadlineSeconds,
		Suspend:                    spec.Suspend,
		SuccessfulJobsHistoryLimit: spec.SuccessfulJobsHistoryLimit,
		FailedJobsHistoryLimit:     spec.FailedJobsHistoryLimit,
		When:                       spec.When,
	}
}

// marshalTemplates serializes each template verbatim for passthrough.
func marshalTemplates(templates []wfv1.Template) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, 0, len(templates))
	for i := range templates {
		b, err := json.Marshal(&templates[i])
		if err != nil {
			return nil, fmt.Errorf("marshal template %q: %w", templates[i].Name, err)
		}
		out = append(out, b)
	}
	return out, nil
}

// buildSettings reverses the Settings-screen knobs into ir.Settings, nil when unset.
func buildSettings(meta *metav1.ObjectMeta, spec *wfv1.WorkflowSpec) *ir.Settings {
	s := &ir.Settings{
		Namespace:          meta.Namespace,
		Labels:             meta.Labels,
		Annotations:        meta.Annotations,
		ServiceAccountName: spec.ServiceAccountName,
		Parallelism:        spec.Parallelism,
		Priority:           spec.Priority,
		PodResources:       podResourcesFromTyped(spec.PodResources),
		ResourceClaims:     resourceClaimsFromTyped(spec.ResourceClaims),
	}
	if ttl := spec.TTLStrategy; ttl != nil {
		s.TTLSecondsAfterCompletion = ttl.SecondsAfterCompletion
		s.TTLSecondsAfterSuccess = ttl.SecondsAfterSuccess
		s.TTLSecondsAfterFailure = ttl.SecondsAfterFailure
	}
	s.OnExit = spec.OnExit
	if len(spec.Hooks) > 0 {
		for event, h := range spec.Hooks {
			s.Hooks = append(s.Hooks, ir.Hook{
				Event:      string(event),
				Template:   h.Template,
				Expression: h.Expression,
			})
		}
		sort.Slice(s.Hooks, func(i, j int) bool { return s.Hooks[i].Event < s.Hooks[j].Event })
	}
	if spec.TemplateDefaults != nil {
		if b, err := yaml.Marshal(spec.TemplateDefaults); err == nil {
			s.TemplateDefaults = string(b)
		}
	}
	if spec.Metrics != nil {
		if b, err := yaml.Marshal(spec.Metrics); err == nil {
			s.Metrics = string(b)
		}
	}
	s.ActiveDeadlineSeconds = spec.ActiveDeadlineSeconds
	if pg := spec.PodGC; pg != nil {
		p := &ir.PodGC{Strategy: string(pg.Strategy), DeleteDelay: pg.DeleteDelayDuration}
		if pg.LabelSelector != nil && len(pg.LabelSelector.MatchLabels) > 0 {
			p.LabelSelector = pg.LabelSelector.MatchLabels
		}
		s.PodGC = p
	}
	s.PodSpecPatch = spec.PodSpecPatch
	for _, ref := range spec.ImagePullSecrets {
		if ref.Name != "" {
			s.ImagePullSecrets = append(s.ImagePullSecrets, ref.Name)
		}
	}
	if r := spec.ArtifactRepositoryRef; r != nil && (r.ConfigMap != "" || r.Key != "") {
		s.ArtifactRepositoryRef = &ir.ArtifactRepositoryRef{ConfigMap: r.ConfigMap, Key: r.Key}
	}
	if g := spec.ArtifactGC; g != nil && g.Strategy != "" {
		s.ArtifactGCStrategy = string(g.Strategy)
	}
	s.ArchiveLogs = spec.ArchiveLogs
	if d := spec.DNSConfig; d != nil {
		dc := &ir.DNSConfig{Nameservers: d.Nameservers, Searches: d.Searches}
		if len(d.Options) > 0 {
			dc.Options = make(map[string]string, len(d.Options))
			for _, o := range d.Options {
				if o.Value != nil {
					dc.Options[o.Name] = *o.Value
				} else {
					dc.Options[o.Name] = ""
				}
			}
		}
		s.DNSConfig = dc
	}
	if p := spec.PodDisruptionBudget; p != nil {
		pdb := &ir.PodDisruptionBudget{}
		if p.MinAvailable != nil {
			pdb.MinAvailable = p.MinAvailable.String()
		}
		if p.MaxUnavailable != nil {
			pdb.MaxUnavailable = p.MaxUnavailable.String()
		}
		s.PodDisruptionBudget = pdb
	}
	if m := spec.PodMetadata; m != nil && (len(m.Labels) > 0 || len(m.Annotations) > 0) {
		s.PodMetadata = &ir.PodMeta{Labels: m.Labels, Annotations: m.Annotations}
	}
	if m := spec.WorkflowMetadata; m != nil {
		wm := &ir.WorkflowMeta{Labels: m.Labels, Annotations: m.Annotations}
		if len(m.LabelsFrom) > 0 {
			wm.LabelsFrom = make(map[string]string, len(m.LabelsFrom))
			for k, v := range m.LabelsFrom {
				wm.LabelsFrom[k] = v.Expression
			}
		}
		if len(wm.Labels) > 0 || len(wm.Annotations) > 0 || len(wm.LabelsFrom) > 0 {
			s.WorkflowMetadata = wm
		}
	}
	if sync := spec.Synchronization; sync != nil {
		if ref := firstSemaphore(sync); ref != nil && ref.ConfigMapKeyRef != nil {
			s.Semaphore = &ir.Semaphore{
				ConfigMap: ref.ConfigMapKeyRef.Name,
				Key:       ref.ConfigMapKeyRef.Key,
			}
		}
		if m := firstMutex(sync); m != nil && m.Name != "" {
			s.Mutex = &ir.Mutex{Name: m.Name}
		}
		// What the two controls cannot reproduce is preserved verbatim as YAML.
		if !syncFullyTyped(sync, s) {
			s.Semaphore, s.Mutex = nil, nil
			if b, err := yaml.Marshal(sync); err == nil {
				s.Synchronization = string(b)
			}
		}
	}
	if r := spec.WorkflowTemplateRef; r != nil && r.Name != "" {
		s.WorkflowTemplateRef = &ir.WorkflowTemplateRef{Name: r.Name, ClusterScope: r.ClusterScope}
	}
	s.Volumes = buildVolumes(spec.Volumes)
	s.VolumeClaimTemplates = buildVolumeClaimTemplates(spec.VolumeClaimTemplates)
	if isEmptySettings(s) {
		return nil
	}
	return s
}

// buildVolumeClaimTemplates reverses the compiler's PVC-template emit: each
// spec.volumeClaimTemplates entry becomes an ir.VolumeClaimTemplate carrying its
// name plus its PVC spec object verbatim. Returns nil when there are none.
func buildVolumeClaimTemplates(pvcs []apiv1.PersistentVolumeClaim) []ir.VolumeClaimTemplate {
	if len(pvcs) == 0 {
		return nil
	}
	out := make([]ir.VolumeClaimTemplate, 0, len(pvcs))
	for _, p := range pvcs {
		vct := ir.VolumeClaimTemplate{Name: p.Name}
		if spec, err := json.Marshal(p.Spec); err == nil && string(spec) != "{}" {
			vct.Spec = spec
		}
		out = append(out, vct)
	}
	return out
}

// buildVolumes reverses compiler applySettings' volume emit: each spec.volumes
// entry becomes an ir.Volume carrying its name plus its source object verbatim,
// so any volume kind round-trips losslessly. Returns nil when there are none.
func buildVolumes(vols []apiv1.Volume) []ir.Volume {
	if len(vols) == 0 {
		return nil
	}
	out := make([]ir.Volume, 0, len(vols))
	for _, v := range vols {
		iv := ir.Volume{Name: v.Name}
		// Marshal just the inlined VolumeSource (name aside) so the source object
		// mirrors what the compiler unmarshals back, {"emptyDir":{}} and friends.
		if src, err := json.Marshal(v.VolumeSource); err == nil && string(src) != "{}" {
			iv.Source = src
		}
		out = append(out, iv)
	}
	return out
}

// isEmptySettings reports whether no settings field carries a value. Settings has
// a slice field (Volumes), so it is not comparable with ==; this checks each
// field explicitly.
func isEmptySettings(s *ir.Settings) bool {
	return s.Namespace == "" && len(s.Labels) == 0 && len(s.Annotations) == 0 &&
		s.ServiceAccountName == "" && s.Parallelism == nil &&
		s.DagParallelism == nil && s.DagFailFast == nil && s.Priority == nil &&
		s.Metrics == "" && s.DagMetrics == "" &&
		s.Synchronization == "" && s.WorkflowTemplateRef == nil &&
		s.Semaphore == nil && s.Mutex == nil && s.TTLSecondsAfterCompletion == nil &&
		s.TTLSecondsAfterSuccess == nil && s.TTLSecondsAfterFailure == nil &&
		s.ActiveDeadlineSeconds == nil && s.PodGC == nil && s.OnExit == "" &&
		len(s.Hooks) == 0 && s.TemplateDefaults == "" &&
		s.PodSpecPatch == "" && len(s.ImagePullSecrets) == 0 &&
		s.ArtifactRepositoryRef == nil && s.ArtifactGCStrategy == "" &&
		s.DNSConfig == nil && s.PodDisruptionBudget == nil &&
		s.PodMetadata == nil && s.WorkflowMetadata == nil &&
		s.ArchiveLogs == nil && s.PodResources == nil && len(s.ResourceClaims) == 0 &&
		len(s.Volumes) == 0 && len(s.VolumeClaimTemplates) == 0
}

// Argo v4 dropped the singular Synchronization.Semaphore/Mutex in favour of the
// Semaphores/Mutexes lists; read the first entry of each.
func firstSemaphore(s *wfv1.Synchronization) *wfv1.SemaphoreRef {
	if len(s.Semaphores) > 0 {
		return s.Semaphores[0]
	}
	return nil
}

func firstMutex(s *wfv1.Synchronization) *wfv1.Mutex {
	if len(s.Mutexes) > 0 {
		return s.Mutexes[0]
	}
	return nil
}

// syncFullyTyped rebuilds what the compiler emits and asks if that is the whole block.
func syncFullyTyped(sync *wfv1.Synchronization, s *ir.Settings) bool {
	var rebuilt wfv1.Synchronization
	if s.Semaphore != nil {
		rebuilt.Semaphores = []*wfv1.SemaphoreRef{{
			ConfigMapKeyRef: &apiv1.ConfigMapKeySelector{
				LocalObjectReference: apiv1.LocalObjectReference{Name: s.Semaphore.ConfigMap},
				Key:                  s.Semaphore.Key,
			},
		}}
	}
	if s.Mutex != nil {
		rebuilt.Mutexes = []*wfv1.Mutex{{Name: s.Mutex.Name}}
	}
	got, err := json.Marshal(sync)
	if err != nil {
		return false
	}
	want, err := json.Marshal(&rebuilt)
	if err != nil {
		return false
	}
	return bytes.Equal(got, want)
}

// buildParams reverses spec.arguments.parameters back into global IR params.
func buildParams(args wfv1.Arguments) []ir.Param {
	if len(args.Parameters) == 0 {
		return nil
	}
	params := make([]ir.Param, 0, len(args.Parameters))
	for _, p := range args.Parameters {
		ip := ir.Param{Name: p.Name}
		if p.Value != nil {
			v := p.Value.String()
			ip.Value = &v
		}
		if p.Description != nil {
			ip.Description = p.Description.String()
		}
		for _, e := range p.Enum {
			ip.Enum = append(ip.Enum, e.String())
		}
		if vf := p.ValueFrom; vf != nil && vf.ConfigMapKeyRef != nil {
			ip.ValueFrom = &ir.ConfigMapValue{
				ConfigMap: vf.ConfigMapKeyRef.Name,
				Key:       vf.ConfigMapKeyRef.Key,
			}
		}
		params = append(params, ip)
	}
	return params
}

// buildArtifacts reverses spec.arguments.artifacts, each body minus its name.
func buildArtifacts(args wfv1.Arguments) ([]ir.Artifact, error) {
	if len(args.Artifacts) == 0 {
		return nil, nil
	}
	out := make([]ir.Artifact, 0, len(args.Artifacts))
	for i := range args.Artifacts {
		name := args.Artifacts[i].Name
		b, err := json.Marshal(&args.Artifacts[i])
		if err != nil {
			return nil, fmt.Errorf("marshal artifact argument %q: %w", name, err)
		}
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil {
			return nil, fmt.Errorf("marshal artifact argument %q: %w", name, err)
		}
		// wfv1.Artifact.Name has no omitempty, so it needs removing by hand.
		delete(body, "name")
		a := ir.Artifact{Name: name}
		if len(body) > 0 {
			src, err := json.Marshal(body)
			if err != nil {
				return nil, fmt.Errorf("marshal artifact argument %q: %w", name, err)
			}
			a.Source = src
		}
		out = append(out, a)
	}
	return out, nil
}

// entrypointTemplate returns the template named by spec.entrypoint. When the
// entrypoint is unset it falls back to the sole DAG template if there is one
// (preserving prior behaviour for entrypoint-less DAG workflows). Returns nil
// when no template resolves.
func entrypointTemplate(spec *wfv1.WorkflowSpec) *wfv1.Template {
	if ep := spec.Entrypoint; ep != "" {
		for i := range spec.Templates {
			if spec.Templates[i].Name == ep {
				return &spec.Templates[i]
			}
		}
		return nil
	}
	for i := range spec.Templates {
		if spec.Templates[i].DAG != nil {
			return &spec.Templates[i]
		}
	}
	return nil
}

// entrypointTasks flattens the entrypoint template into the DAG-task list the
// node/edge builders consume, and reports whether it could be modeled as nodes.
//   - A DAG template yields its tasks directly.
//   - A steps template is flattened via stepsToTasks (sequential groups become
//     dependencies; parallel steps within a group stay independent).
//   - A leaf template (container/script/resource/suspend/http/...) yields one
//     self-referencing task so it imports as a single node.
//   - Anything else (nil, an inline-only step template, etc.) reports false so
//     the caller uses the raw-template passthrough.
func entrypointTasks(tmpl *wfv1.Template) ([]wfv1.DAGTask, bool) {
	if tmpl == nil {
		return nil, false
	}
	switch {
	case tmpl.DAG != nil:
		return tmpl.DAG.Tasks, true
	case len(tmpl.Steps) > 0:
		return stepsToTasks(tmpl.Steps), true
	case isLeafTemplate(tmpl):
		// The entrypoint is itself a runnable leaf; model it as a lone task that
		// references its own template, so buildNodes emits exactly one node.
		return []wfv1.DAGTask{{Name: tmpl.Name, Template: tmpl.Name}}, true
	default:
		return nil, false
	}
}

// isLeafTemplate reports whether a template is a runnable leaf, one of Argo's
// executable subtypes with no nested DAG or steps. These import as a single node.
func isLeafTemplate(t *wfv1.Template) bool {
	return t.Container != nil || t.ContainerSet != nil || t.Script != nil ||
		t.Resource != nil || t.Suspend != nil || t.HTTP != nil ||
		t.Data != nil || t.Plugin != nil
}

// stepsToTasks flattens a steps template ([][]WorkflowStep) into DAG tasks. Each
// step becomes a task; every step in group N depends on every step in group N-1,
// preserving the sequential ordering between groups while leaving steps within a
// group unordered (they run in parallel). A step's fan-out (withParam/withItems/
// withSequence) and `when` conditional are carried straight onto the task so they
// recover as typed IR fields. This steps->DAG topology is an intentional,
// equivalent transform, not a bug.
func stepsToTasks(groups []wfv1.ParallelSteps) []wfv1.DAGTask {
	var tasks []wfv1.DAGTask
	var prev []string // step names of the preceding group
	for _, group := range groups {
		var cur []string
		for _, step := range group.Steps {
			if step.Name == "" {
				continue
			}
			task := wfv1.DAGTask{
				Name:         step.Name,
				Template:     step.Template,
				Inline:       step.Inline,
				Arguments:    step.Arguments,
				TemplateRef:  step.TemplateRef,
				When:         step.When,
				WithParam:    step.WithParam,
				WithItems:    step.WithItems,
				WithSequence: step.WithSequence,
				ContinueOn:   step.ContinueOn,
				OnExit:       step.OnExit,
				Hooks:        step.Hooks,
			}
			// The step's control-flow, fan-out and argument strings carry
			// {{steps.NAME...}} references that only resolve inside a steps
			// template. Now that the step is a task in a synthesized DAG, re-scope
			// them to {{tasks.NAME...}} so the flattened graph is still equivalent.
			rescopeTaskFromStep(&task)
			task.Dependencies = append([]string(nil), prev...)
			tasks = append(tasks, task)
			cur = append(cur, step.Name)
		}
		if len(cur) > 0 {
			prev = cur
		}
	}
	return tasks
}

// rescopeTaskFromStep rewrites {{steps.*}} data references to {{tasks.*}} on a
// DAGTask synthesized by flattening a steps group. It mutates ONLY the strings
// that were copied verbatim off the WorkflowStep, the `when` conditional, the
// withParam/withItems/withSequence fan-out, and the parameter values / artifact
// froms in Arguments. It does NOT descend into an Inline
// sub-template: an inline nested `steps:` block keeps a legitimate steps scope,
// so rewriting it would corrupt it.
func rescopeTaskFromStep(t *wfv1.DAGTask) {
	t.When = rewriteStepScope(t.When)
	t.WithParam = rewriteStepScope(t.WithParam)
	for i := range t.WithItems {
		t.WithItems[i].Value = json.RawMessage(rewriteStepScope(string(t.WithItems[i].Value)))
	}
	if s := t.WithSequence; s != nil {
		s.Format = rewriteStepScope(s.Format)
		rescopeIntOrString(s.Count)
		rescopeIntOrString(s.Start)
		rescopeIntOrString(s.End)
	}
	for i := range t.Arguments.Parameters {
		p := &t.Arguments.Parameters[i]
		p.Value = rescopeAnyString(p.Value)
		p.Default = rescopeAnyString(p.Default)
		if p.ValueFrom != nil {
			p.ValueFrom.Expression = rewriteStepScope(p.ValueFrom.Expression)
			p.ValueFrom.Parameter = rewriteStepScope(p.ValueFrom.Parameter)
			p.ValueFrom.Default = rescopeAnyString(p.ValueFrom.Default)
		}
	}
	for i := range t.Arguments.Artifacts {
		a := &t.Arguments.Artifacts[i]
		a.From = rewriteStepScope(a.From)
		a.FromExpression = rewriteStepScope(a.FromExpression)
		a.SubPath = rewriteStepScope(a.SubPath)
	}
}

// rescopeAnyString re-scopes a nullable AnyString parameter value in place,
// returning the (possibly new) pointer.
func rescopeAnyString(v *wfv1.AnyString) *wfv1.AnyString {
	if v == nil {
		return nil
	}
	out := wfv1.AnyString(rewriteStepScope(string(*v)))
	return &out
}

// rescopeIntOrString re-scopes a string-typed IntOrString (e.g. a withSequence
// bound `end: "{{steps.gen.outputs.result}}"`) in place; integer values are left
// alone.
func rescopeIntOrString(v *intstr.IntOrString) {
	if v == nil || v.Type != intstr.String {
		return
	}
	v.StrVal = rewriteStepScope(v.StrVal)
}

// buildNodes resolves each task's template to a blueprint and rebuilds its
// config. A task whose template maps to no registered node type becomes a
// raw-template passthrough node carrying that template verbatim (Phase 0), so a
// workflow using templates we can't model still imports. The template bodies are
// indexed by name so blueprints that bake config into the body (e.g. run-script's
// script source) can reconstruct it from the matching template.
//
// A task whose template is itself a nested DAG/Steps template is decompiled
// recursively into an editable subflow node (see subflowNode) rather than a raw
// read-only node. ancestors carries the chain of nested template names currently
// being decompiled, so a recursive reference is caught and left raw. The returned
// set names every template this call (recursively) absorbed into nodes, the
// caller uses it to keep captureExtraTemplates from double-emitting a subflow's
// inner leaves.
func buildNodes(tasks []wfv1.DAGTask, templates []wfv1.Template, ancestors map[string]bool, types stepTypes) ([]ir.Node, map[string]bool, error) {
	byName := make(map[string]wfv1.Template, len(templates))
	for i := range templates {
		byName[templates[i].Name] = templates[i]
	}

	// referencedOutputs harvests, per producer task name, the output ports other
	// tasks read via {{tasks.X.outputs...}} tokens. Structural typing must not
	// promote a producer to a blueprint that lacks a referenced output port, or
	// the compiler's data-edge binding would fail, so a mismatch stays raw.
	refs := referencedOutputs(tasks)

	nodes := make([]ir.Node, 0, len(tasks))
	absorbed := map[string]bool{}

	for _, task := range tasks {
		// Every local template a task references is absorbed into a node (leaf, raw,
		// or subflow); record it so the caller can exclude it from the reachable-but-
		// unconsumed passthrough sweep. A foreign templateRef has no local body.
		if task.TemplateRef == nil && task.Template != "" {
			absorbed[task.Template] = true
		}
		// A task that references a FOREIGN WorkflowTemplate via templateRef is a
		// catalog-ref node: it points at an external, dagweave-authored catalog WFT
		// rather than a local template body. dagweave's own decomposed children are
		// emitted as SIBLING child WorkflowTemplate manifests (not present in this
		// manifest's spec.templates), and in the monolith round-trip, the core path,
		// dagweave references its own templates by name (task.Template), never
		// templateRef. So any templateRef reaching the decompiler is inherently
		// foreign. Carry its target and args verbatim into Config (contrast the raw
		// passthrough stub below, which drops a templateRef by name-stubbing an empty
		// template) so nothing is silently lost.
		if task.TemplateRef != nil {
			cfg := ir.CatalogRefConfig{
				WFTName:      task.TemplateRef.Name,
				Template:     task.TemplateRef.Template,
				Params:       catalogParams(task.Arguments),
				ClusterScope: task.TemplateRef.ClusterScope,
			}
			// Recover the authored catalog identity from the minted base-vN name.
			// ResolveOrMint names a resolved catalog WFT "<itemID>-vN", so strip the
			// -vN suffix and, if the base matches an embedded catalog item id, restore
			// ItemID so the imported node shows the catalog label and can re-resolve.
			// The registry's vN is NOT the catalog semver, so Semver is best-effort:
			// fill it from the matched catalog item's current Version, else leave empty.
			// A base that matches no catalog item (a user WFT or foreign templateRef)
			// stays a plain wftName reference with ItemID empty.
			if base, ok := baseFromVersionedName(cfg.WFTName); ok {
				if item, found := catalogItemByID(base); found {
					cfg.ItemID = base
					cfg.Semver = item.Version
				}
			}
			raw, err := json.Marshal(cfg)
			if err != nil {
				return nil, nil, fmt.Errorf("task %q: marshal catalog-ref config: %w", task.Name, err)
			}
			node, err := typedNode(task, registry.CatalogRefTypeID, raw)
			if err != nil {
				return nil, nil, err
			}
			nodes = append(nodes, node)
			continue
		}

		// An inline task holds its whole body, so there is no local template to absorb.
		if task.Inline != nil {
			raw, err := json.Marshal(task.Inline)
			if err != nil {
				return nil, nil, fmt.Errorf("task %q: marshal inline template: %w", task.Name, err)
			}
			node := ir.Node{ID: task.Name, TypeID: registry.RawTemplateTypeID, Raw: raw, Inline: true}
			if args, err := marshalArguments(task.Arguments); err != nil {
				return nil, nil, err
			} else if args != nil {
				node.Arguments = args
			}
			applyFanoutAndWhen(&node, task)
			if err := applyLifecycle(&node, task); err != nil {
				return nil, nil, err
			}
			nodes = append(nodes, node)
			continue
		}

		// Exact name match against dagweave's own emitted template names via the
		// reverse index. The index keys on NAME alone, so a FOREIGN template that
		// merely shares one of dagweave's synthetic names (e.g. a container literally
		// named "http-request", or an upstream suspend template named "approval")
		// must not be force-fed to the blueprint. Type it only when its config
		// reconstructs AND the blueprint covers every output another task reads; on
		// any mismatch fall through to the structural fallback and then raw
		// passthrough, so a name collision can neither hard-fail the import nor
		// misresolve a foreign leaf into a broken compile. dagweave's own emitted
		// templates always reconstruct and cover their own outputs, so this is
		// transparent for them (a genuine regression surfaces as a raw node in the
		// round-trip tests, not a silent mistype).
		if bp, ok := types.blueprint(task.Template); ok {
			tmpl, err := lowerItemReads(byName[task.Template], task)
			if err != nil {
				return nil, nil, err
			}
			if config, err := bp.ConfigFromArguments(tmpl, task.Arguments); err == nil && outputsCovered(bp, refs[task.Name]) {
				node, err := typedNode(task, bp.TypeID(), config)
				if err != nil {
					return nil, nil, err
				}
				node.Advanced = advancedFromTemplate(tmpl, bp.Template(config))
				nodes = append(nodes, node)
				continue
			}
		}

		// Structural fallback: a foreign leaf template whose shape maps to a
		// blueprint becomes a typed node ONLY IF re-compiling the resulting typed
		// node reproduces the ORIGINAL template body (names aside). This is the
		// faithfulness gate: structurally typing a foreign container (e.g. an `echo`
		// template) as run-container would otherwise rewrite it into a 5-param
		// run-container-<hash> template with an injected repo artifact, a total
		// mangle. By requiring the typed template to equal the source, we keep every
		// foreign leaf verbatim (original name, no injected artifact, no param
		// mangling) via the raw passthrough below, while dagweave's own emitted
		// templates (handled by the tier-1 name match above) still reconstruct
		// identically and stay typed, withoutClaimedArgo41 aside.
		if tmpl, exists := byName[task.Template]; exists {
			if bp, ok := registry.BlueprintForStructure(tmpl); ok && outputsCovered(bp, refs[task.Name]) {
				if config, err := bp.ConfigFromArguments(tmpl, task.Arguments); err == nil {
					if _, err := bp.ConfigArguments(config); err == nil {
						base := bp.Template(config)
						adv := advancedFromTemplate(tmpl, base)
						if templatesEqualIgnoringName(base, withoutClaimedArgo41(tmpl, adv)) {
							node, err := typedNode(task, bp.TypeID(), config)
							if err != nil {
								return nil, nil, err
							}
							node.Advanced = adv
							nodes = append(nodes, node)
							continue
						}
					}
				}
			}
		}

		// Nested DAG/Steps template: decompile it recursively into an editable
		// subflow node instead of a raw read-only passthrough, reusing the same
		// flatten+rescope machinery the entrypoint uses. Only acyclic nested
		// templates flatten; a self-recursive one stays raw (subflowNode returns
		// false) so the reference can't unfold forever.
		if nested, exists := byName[task.Template]; exists && (nested.DAG != nil || len(nested.Steps) > 0) {
			if node, inner, ok := subflowNode(task, nested, templates, ancestors, types); ok {
				for name := range inner {
					absorbed[name] = true
				}
				nodes = append(nodes, node)
				continue
			}
		}

		// Passthrough: emit the referenced template verbatim under a raw node.
		raw, err := rawTemplateFor(task, byName)
		if err != nil {
			return nil, nil, err
		}
		node := ir.Node{ID: task.Name, TypeID: registry.RawTemplateTypeID, Raw: raw}
		// A raw node emits the referenced template body ONCE (deduped by name in
		// the compiler), so per-task arguments (e.g. dag-diamond's message=A/B/C/D,
		// four tasks sharing one `echo` template) must ride on the NODE, not the
		// shared template. Carry them verbatim so the compiler restores each task's
		// own arguments.
		if args, err := marshalArguments(task.Arguments); err != nil {
			return nil, nil, err
		} else if args != nil {
			node.Arguments = args
		}
		applyFanoutAndWhen(&node, task)
		if err := applyLifecycle(&node, task); err != nil {
			return nil, nil, err
		}
		nodes = append(nodes, node)
	}

	return nodes, absorbed, nil
}

// subflowNode decompiles a nested DAG/Steps template referenced by task into an
// editable subflow node, reusing the same flatten (entrypointTasks / stepsToTasks),
// rescope (rescopeTaskFromStep), edge-recovery (buildEdges) and layout machinery the
// entrypoint uses, recursively, so a DAG-of-DAGs unfolds one level per call. It
// returns the node, the set of template names it absorbed (the nested template plus
// every inner leaf, recursively, so captureExtraTemplates doesn't double-emit them),
// and whether the conversion succeeded. It bails (ok=false → raw passthrough) when
// the nested template is self-recursive or its inner graph can't be modeled, so a
// workflow that can't be safely flattened still imports as a read-only raw node.
func subflowNode(task wfv1.DAGTask, tmpl wfv1.Template, templates []wfv1.Template, ancestors map[string]bool, types stepTypes) (ir.Node, map[string]bool, bool) {
	// Cycle guard: a template that references itself (directly or transitively)
	// can't unfold into a finite inner graph, so keep it a raw passthrough. The
	// ancestors chain catches a cycle we're already inside; templateSelfRecursive
	// catches one reachable from the entry template before we recurse into it.
	if ancestors[tmpl.Name] || templateSelfRecursive(templates, tmpl.Name) {
		return ir.Node{}, nil, false
	}

	innerTasks, ok := entrypointTasks(&tmpl)
	if !ok {
		return ir.Node{}, nil, false
	}

	child := make(map[string]bool, len(ancestors)+1)
	for k := range ancestors {
		child[k] = true
	}
	child[tmpl.Name] = true

	innerNodes, innerAbsorbed, err := buildNodes(innerTasks, templates, child, types)
	if err != nil {
		return ir.Node{}, nil, false
	}
	innerEdges := buildEdges(innerTasks, innerNodes)
	carryAuthoredDepends(innerTasks, innerNodes, innerEdges)
	if innerEdges == nil {
		innerEdges = []ir.Edge{}
	}
	if innerNodes == nil {
		innerNodes = []ir.Node{}
	}
	layout(innerNodes, innerTasks)

	shell, err := subflowShell(tmpl)
	if err != nil {
		return ir.Node{}, nil, false
	}
	kind := "dag"
	if tmpl.DAG == nil && len(tmpl.Steps) > 0 {
		kind = "steps"
	}
	cfg := ir.SubflowConfig{Shell: shell, Kind: kind, Nodes: innerNodes, Edges: innerEdges}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return ir.Node{}, nil, false
	}

	node := ir.Node{ID: task.Name, TypeID: registry.SubflowTypeID, Config: raw}
	// Parent-level arguments ride on the node, exactly like a raw passthrough: the
	// nested template body is shared across every task referencing it, so each
	// instance's own arguments (and any {{tasks.X...}} data-edge tokens buildEdges
	// recovers at the parent level) must live on the node, not the shared template.
	args, err := marshalArguments(task.Arguments)
	if err != nil {
		return ir.Node{}, nil, false
	}
	if args != nil {
		node.Arguments = args
	}
	applyFanoutAndWhen(&node, task)
	if err := applyLifecycle(&node, task); err != nil {
		return ir.Node{}, nil, false
	}

	absorbed := innerAbsorbed
	if absorbed == nil {
		absorbed = map[string]bool{}
	}
	absorbed[tmpl.Name] = true
	return node, absorbed, true
}

// subflowShell returns the nested template with its dag/steps body stripped, its
// name, inputs, outputs and every template-level knob preserved verbatim, marshaled
// as a wfv1.Template. The compiler re-attaches a DAG body synthesized from the
// subflow's inner graph, so nothing outside the task graph is at risk. A dag-level
// knob (target, failFast) rides along on the emptied DAG; a steps template drops its
// body entirely (re-synthesized as a DAG, mirroring the top-level steps->DAG
// flatten) and any {{steps.NAME...}} the template's own outputs carried are re-scoped
// to {{tasks.NAME...}} so they resolve against the synthesized DAG.
func subflowShell(tmpl wfv1.Template) (json.RawMessage, error) {
	shell := tmpl
	steps := tmpl.DAG == nil && len(tmpl.Steps) > 0
	if shell.DAG != nil {
		dag := *shell.DAG
		dag.Tasks = nil
		shell.DAG = &dag
	}
	shell.Steps = nil

	b, err := json.Marshal(&shell)
	if err != nil {
		return nil, err
	}
	if steps {
		b = []byte(rewriteStepScope(string(b)))
	}
	return b, nil
}

// templateSelfRecursive reports whether the named template references itself,
// directly or transitively, by following DAG task and step template references
// (local references only). Used to keep a recursive template a raw passthrough
// rather than trying to flatten it into a finite subflow.
func templateSelfRecursive(templates []wfv1.Template, name string) bool {
	byName := make(map[string]wfv1.Template, len(templates))
	for i := range templates {
		byName[templates[i].Name] = templates[i]
	}
	t, ok := byName[name]
	if !ok {
		return false
	}
	for _, child := range childTemplateRefs(t) {
		if child == name {
			return true
		}
		if collectReachable(templates, child)[name] {
			return true
		}
	}
	return false
}

// childTemplateRefs returns the local template names a template references via its
// DAG tasks or steps (foreign templateRefs are ignored, they resolve elsewhere).
func childTemplateRefs(t wfv1.Template) []string {
	var out []string
	// A hook or onExit target is referenced just as much as a plain template name.
	add := func(name, onExit string, hooks wfv1.LifecycleHooks) {
		if name != "" {
			out = append(out, name)
		}
		if onExit != "" {
			out = append(out, onExit)
		}
		for _, h := range hooks {
			if h.Template != "" {
				out = append(out, h.Template)
			}
		}
	}
	if t.DAG != nil {
		for _, task := range t.DAG.Tasks {
			add(task.Template, task.OnExit, task.Hooks)
		}
	}
	for _, group := range t.Steps {
		for _, step := range group.Steps {
			add(step.Template, step.OnExit, step.Hooks)
		}
	}
	return out
}

// baseFromVersionedName strips the trailing "-vN" version suffix that the
// registry's ResolveOrMint appends (name = fmt.Sprintf("%s-v%d", base, version)),
// returning the base and whether the name carried a well-formed numeric suffix. It
// splits on the LAST "-v" so a base that itself contains "-v" is handled. This is a
// local reimplementation of api.baseFromVersionedName, the decompiler is a
// separate package and must not import api.
func baseFromVersionedName(name string) (string, bool) {
	i := strings.LastIndex(name, "-v")
	if i < 0 {
		return "", false
	}
	digits := name[i+2:]
	if digits == "" {
		return "", false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return name[:i], true
}

// catalogItemByID looks up an embedded catalog item by its id. The catalog package
// is a leaf embed (it imports only embed + encoding/json), so importing it here
// creates no cycle.
func catalogItemByID(id string) (catalog.CatalogItem, bool) {
	for _, item := range catalog.List() {
		if item.ID == id {
			return item, true
		}
	}
	return catalog.CatalogItem{}, false
}

// typedNode builds a typed IR node for a task, carrying over its fan-out
// (withParam/withItems/withSequence) and `when` conditional as typed IR fields.
func typedNode(task wfv1.DAGTask, typeID string, config json.RawMessage) (ir.Node, error) {
	node := ir.Node{ID: task.Name, TypeID: typeID, Config: config, SourceTemplate: task.Template}
	applyFanoutAndWhen(&node, task)
	if err := applyLifecycle(&node, task); err != nil {
		return ir.Node{}, err
	}
	return node, nil
}

// applyFanoutAndWhen recovers a task's loop fan-out and `when` conditional onto a
// node as typed IR fields: withParam -> ForEach, withItems -> WithItems,
// withSequence -> WithSequence, when -> When. Each is set only when present, so an
// unadorned task leaves the node's fields nil/empty.
func applyFanoutAndWhen(node *ir.Node, task wfv1.DAGTask) {
	if task.WithParam != "" {
		node.ForEach = &ir.ForEach{Items: task.WithParam}
	}
	if len(task.WithItems) > 0 {
		items := make([]json.RawMessage, 0, len(task.WithItems))
		for _, it := range task.WithItems {
			items = append(items, json.RawMessage(it.Value))
		}
		node.WithItems = items
	}
	if task.WithSequence != nil {
		node.WithSequence = sequenceFromArgo(task.WithSequence)
	}
	if task.When != "" {
		node.When = task.When
	}
}

// applyLifecycle carries a task's continueOn, hooks and onExit onto a node verbatim.
func applyLifecycle(node *ir.Node, task wfv1.DAGTask) error {
	if task.ContinueOn != nil {
		b, err := json.Marshal(task.ContinueOn)
		if err != nil {
			return fmt.Errorf("task %q: marshal continueOn: %w", task.Name, err)
		}
		node.ContinueOn = b
	}
	if len(task.Hooks) > 0 {
		b, err := json.Marshal(task.Hooks)
		if err != nil {
			return fmt.Errorf("task %q: marshal hooks: %w", task.Name, err)
		}
		node.Hooks = b
	}
	node.OnExit = task.OnExit
	return nil
}

// sequenceFromArgo reverses an Argo *wfv1.Sequence into an ir.Sequence, rendering
// each numeric bound as its string form (a plain integer or interpolation token).
func sequenceFromArgo(s *wfv1.Sequence) *ir.Sequence {
	seq := &ir.Sequence{Format: s.Format}
	if s.Count != nil {
		seq.Count = s.Count.String()
	}
	if s.Start != nil {
		seq.Start = s.Start.String()
	}
	if s.End != nil {
		seq.End = s.End.String()
	}
	return seq
}

// referencedOutputs returns, keyed by producer task name, the set of output port
// names other tasks consume from it via {{tasks.X.outputs.<lane>.<port>}} tokens.
func referencedOutputs(tasks []wfv1.DAGTask) map[string]map[string]bool {
	refs := map[string]map[string]bool{}
	add := func(producer, port string) {
		if refs[producer] == nil {
			refs[producer] = map[string]bool{}
		}
		refs[producer][port] = true
	}
	for _, t := range tasks {
		for _, p := range t.Arguments.Parameters {
			if p.Value == nil {
				continue
			}
			if m := dataToken.FindStringSubmatch(p.Value.String()); m != nil {
				add(m[1], m[3])
			}
		}
		for _, a := range t.Arguments.Artifacts {
			if m := dataToken.FindStringSubmatch(a.From); m != nil {
				add(m[1], m[3])
			}
		}
	}
	return refs
}

// outputsCovered reports whether a blueprint declares every output port other
// tasks read from this producer. An empty ref set is trivially covered.
func outputsCovered(bp registry.Blueprint, ports map[string]bool) bool {
	if len(ports) == 0 {
		return true
	}
	declared := map[string]bool{}
	for _, p := range bp.Ports().Outputs {
		declared[p.Name] = true
	}
	for port := range ports {
		if !declared[port] {
			return false
		}
	}
	return true
}

// templatesEqualIgnoringName reports whether two templates are structurally
// identical apart from their Name. Both are marshaled to canonical JSON (the
// wfv1 types use omitempty, so absent fields don't register) with the Name field
// blanked, then byte-compared. This is the faithfulness gate for structural
// typing: a foreign leaf is typed only when the blueprint's compiled template
// reproduces the source template body exactly.
func templatesEqualIgnoringName(a, b wfv1.Template) bool {
	a.Name = ""
	b.Name = ""
	ab, err := json.Marshal(a)
	if err != nil {
		return false
	}
	bb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(ab) == string(bb)
}

// marshalArguments serializes a task's arguments verbatim for a raw passthrough
// node, or returns nil when there are none (so the field stays omitted). The
// per-task arguments cannot live on the shared raw template body, several tasks
// may reference the same template, so they ride on the node instead.
func marshalArguments(args wfv1.Arguments) (json.RawMessage, error) {
	if len(args.Parameters) == 0 && len(args.Artifacts) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("marshal task arguments: %w", err)
	}
	return b, nil
}

// catalogParams recovers a catalog-ref task's literal parameter arguments as a
// name->value map for ir.CatalogRefConfig.Params. Parameters whose value is a
// data-token reference ({{tasks.X.outputs...}}) are omitted, those are wired
// inputs the buildEdges pass recovers as data edges, so keeping them out of Config
// avoids the recompile emitting the same argument twice (once from Config, once
// from the edge binding). Returns nil when there are no literal params.
func catalogParams(args wfv1.Arguments) map[string]string {
	out := map[string]string{}
	for _, p := range args.Parameters {
		if p.Value == nil {
			continue
		}
		v := p.Value.String()
		if dataToken.MatchString(v) {
			continue
		}
		out[p.Name] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// rawTemplateFor marshals the named template a task references for passthrough.
// When the task references a template not present in the spec (e.g. an inline or
// otherwise external template), it marshals a minimal stub carrying just the
// name so the reference still resolves, the compiler emits it verbatim.
func rawTemplateFor(task wfv1.DAGTask, byName map[string]wfv1.Template) (json.RawMessage, error) {
	tmpl, ok := byName[task.Template]
	if !ok {
		tmpl = wfv1.Template{Name: task.Template}
	}
	raw, err := json.Marshal(&tmpl)
	if err != nil {
		return nil, fmt.Errorf("task %q: marshal raw template: %w", task.Name, err)
	}
	return raw, nil
}

// buildEdges recovers data edges from output-token references in each task's
// arguments, then turns any remaining dependencies into control edges.
//
// nodes is consulted only for the outputs.result lane, which names no port of
// its own. An http-request node holds such a reference in its own config (the
// url or body it was authored with) and reads it back on import, so recovering
// an edge as well would emit the argument twice. The reference becomes an edge
// only when the producer has an auto-result port and the consumer's own config
// does not already claim the argument name.
func buildEdges(tasks []wfv1.DAGTask, nodes []ir.Node) []ir.Edge {
	var edges []ir.Edge
	n := 0
	nextID := func() string { n++; return fmt.Sprintf("e%d", n) }
	autoResult := autoResultPorts(nodes)
	ownArgs := configArgumentNames(nodes)

	for _, task := range tasks {
		// producer node ids already explained by a data edge into this task.
		explained := map[string]bool{}

		for _, p := range task.Arguments.Parameters {
			if p.Value == nil {
				continue
			}
			value := p.Value.String()
			if m := dataToken.FindStringSubmatch(value); m != nil {
				edges = append(edges, dataEdge(nextID(), m[1], m[3], task.Name, p.Name))
				explained[m[1]] = true
				continue
			}
			if m := resultToken.FindStringSubmatch(value); m != nil {
				own, typed := ownArgs[task.Name]
				if port, ok := autoResult[m[1]]; ok && typed && !own[p.Name] {
					edges = append(edges, dataEdge(nextID(), m[1], port, task.Name, p.Name))
					explained[m[1]] = true
				}
			}
		}
		for _, a := range task.Arguments.Artifacts {
			if m := dataToken.FindStringSubmatch(a.From); m != nil {
				edges = append(edges, dataEdge(nextID(), m[1], m[3], task.Name, a.Name))
				explained[m[1]] = true
			}
		}

		for _, dep := range dependsTaskNames(task) {
			if explained[dep] {
				continue
			}
			edges = append(edges, ir.Edge{
				ID:   nextID(),
				Kind: ir.EdgeControl,
				From: ir.Endpoint{NodeID: dep, Port: "run-after"},
				To:   ir.Endpoint{NodeID: task.Name, Port: "run-after"},
			})
		}
	}
	return edges
}

// plainDepends is a depends that only lists steps joined with &&, which is what the
// compiler writes from the edges anyway.
var plainDepends = regexp.MustCompile(`^\s*[\w-]+(\s*&&\s*[\w-]+)*\s*$`)

// carryAuthoredDepends puts a task's depends back on its node when it asks for more
// than every wired step succeeding. The edges keep only the step names, so without
// this a step written to run after another failed came back running after it passed.
// A depends the compiler would refuse is left off, and the compiler writes the
// default from the edges.
func carryAuthoredDepends(tasks []wfv1.DAGTask, nodes []ir.Node, edges []ir.Edge) {
	authored := map[string]string{}
	for _, t := range tasks {
		if t.Depends != "" && !plainDepends.MatchString(t.Depends) {
			authored[t.Name] = t.Depends
		}
	}
	for i := range nodes {
		depends, ok := authored[nodes[i].ID]
		if !ok {
			continue
		}
		var wired []string
		for _, e := range edges {
			if e.To.NodeID == nodes[i].ID && !slices.Contains(wired, e.From.NodeID) {
				wired = append(wired, e.From.NodeID)
			}
		}
		if expression.Check(expression.Depends, depends, expression.Scope{Wired: wired}) == nil {
			nodes[i].Depends = depends
		}
	}
}

// dependsTaskNames returns the dependency task names of a DAG task, reading the
// enhanced `depends` expression when present and falling back to the legacy
// `dependencies` list. Boolean operators and grouping are separators; a
// task-result suffix (e.g. "build.Succeeded") is stripped to the bare task name.
func dependsTaskNames(task wfv1.DAGTask) []string {
	if task.Depends == "" {
		return task.Dependencies
	}
	terms := strings.FieldsFunc(task.Depends, func(r rune) bool {
		return r == '&' || r == '|' || r == '!' || r == '(' || r == ')' || unicode.IsSpace(r)
	})
	var names []string
	seen := map[string]bool{}
	for _, t := range terms {
		name := t
		if i := strings.IndexByte(t, '.'); i >= 0 {
			name = t[:i]
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

// autoResultPorts maps a node id to the name of its stdout-backed output port,
// for the node types that declare one.
func autoResultPorts(nodes []ir.Node) map[string]string {
	out := map[string]string{}
	for _, n := range nodes {
		bp, err := registry.Get(n.TypeID)
		if err != nil {
			continue
		}
		for _, p := range bp.Ports().Outputs {
			if p.AutoResult {
				out[n.ID] = p.Name
			}
		}
	}
	return out
}

// configArgumentNames maps a node id to the argument names its own config
// produces, for the nodes whose blueprint can be asked. A node missing from the
// map (raw, subflow, catalog-ref, or a config the blueprint refuses) keeps every
// argument it arrived with, which is what it did before there was a result lane.
func configArgumentNames(nodes []ir.Node) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, n := range nodes {
		bp, err := registry.Get(n.TypeID)
		if err != nil {
			continue
		}
		args, err := bp.ConfigArguments(n.Config)
		if err != nil {
			continue
		}
		names := map[string]bool{}
		for _, p := range args.Parameters {
			names[p.Name] = true
		}
		out[n.ID] = names
	}
	return out
}

func dataEdge(id, producer, producerPort, consumer, consumerPort string) ir.Edge {
	return ir.Edge{
		ID:   id,
		Kind: ir.EdgeData,
		From: ir.Endpoint{NodeID: producer, Port: producerPort},
		To:   ir.Endpoint{NodeID: consumer, Port: consumerPort},
	}
}

// layout ranks the graph down the y axis, the direction the canvas commits to with top-in/bottom-out run-after handles, and uses x only to place a node within its rank.
func layout(nodes []ir.Node, tasks []wfv1.DAGTask) {
	deps := make(map[string][]string, len(tasks))
	known := map[string]bool{}
	for _, t := range tasks {
		deps[t.Name] = dependsTaskNames(t)
		known[t.Name] = true
	}

	rank := map[string]int{}
	var rankOf func(id string) int
	rankOf = func(id string) int {
		if r, ok := rank[id]; ok {
			return r
		}
		rank[id] = 0 // guard against cycles
		r := 0
		for _, d := range deps[id] {
			if !known[d] {
				continue
			}
			if dr := rankOf(d) + 1; dr > r {
				r = dr
			}
		}
		rank[id] = r
		return r
	}

	byRank := map[int][]int{}
	maxRank := 0
	for i := range nodes {
		r := rankOf(nodes[i].ID)
		byRank[r] = append(byRank[r], i)
		if r > maxRank {
			maxRank = r
		}
	}

	// Ranks are filled in order so a node's parents already have an x by the time it needs one.
	placed := make(map[string]float64, len(nodes))
	for r := 0; r <= maxRank; r++ {
		row := byRank[r]
		if len(row) == 0 {
			continue
		}
		want := make([]float64, len(row))
		for k, i := range row {
			want[k] = parentCentre(nodes[i].ID, deps, placed)
		}
		order := make([]int, len(row))
		for k := range order {
			order[k] = k
		}
		sort.SliceStable(order, func(a, b int) bool { return want[order[a]] < want[order[b]] })

		sorted := make([]float64, len(row))
		for s, k := range order {
			sorted[s] = want[k]
		}
		packed := pack(sorted, colStride)
		for s, k := range order {
			i := row[k]
			nodes[i].Position = ir.Position{X: packed[s], Y: float64(r * rankStride)}
			placed[nodes[i].ID] = packed[s]
		}
	}

	// Centring leaves negative x, so slide the whole graph back to the origin.
	if len(nodes) == 0 {
		return
	}
	minX := nodes[0].Position.X
	for i := range nodes {
		minX = min(minX, nodes[i].Position.X)
	}
	for i := range nodes {
		nodes[i].Position.X -= minX
	}
}

// pack spreads ascending desired positions until none are closer than sep, moving them as little as possible: pool-adjacent-violators over want[i]-i*sep, so each pooled run of nodes ends up centred on where its members wanted to be.
func pack(want []float64, sep float64) []float64 {
	type run struct {
		start, n int
		sum      float64 // of want[i] - i*sep, whose mean is the run's offset
	}
	var runs []run
	for i, w := range want {
		cur := run{start: i, n: 1, sum: w - float64(i)*sep}
		for len(runs) > 0 {
			prev := runs[len(runs)-1]
			if prev.sum/float64(prev.n) <= cur.sum/float64(cur.n) {
				break
			}
			runs = runs[:len(runs)-1]
			cur = run{start: prev.start, n: prev.n + cur.n, sum: prev.sum + cur.sum}
		}
		runs = append(runs, cur)
	}
	out := make([]float64, len(want))
	for _, rn := range runs {
		offset := rn.sum / float64(rn.n)
		for i := rn.start; i < rn.start+rn.n; i++ {
			out[i] = offset + float64(i)*sep
		}
	}
	return out
}

// parentCentre is the mean x of the already-positioned parents of id, or 0 when it has none.
func parentCentre(id string, deps map[string][]string, placed map[string]float64) float64 {
	sum, n := 0.0, 0
	for _, d := range deps[id] {
		x, ok := placed[d]
		if !ok {
			continue
		}
		sum += x
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}
