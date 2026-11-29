package compiler

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// ValidateArgoAccepts asks of a compiled manifest the question compiling never
// asks: would the cluster take it. Five rules, in the order the cluster applies
// them.
//
// The CRD enums come first because the API server checks them before any Argo
// code runs, so a manifest that fails there never reaches the rules below.
//
// Then four of Argo's own, all from workflow/validate at v4.1.0: a non-optional
// input artifact with no location of its own has to be supplied by whoever
// invokes the template, an input parameter has to be supplied or carry a default
// (both ProcessArgs, workflow/common/util.go), a task argument may only read an
// input its own template or its inline template declares, and a tag reading an
// input, a step, a task, a loop item or a workflow parameter has to be in the
// scope Argo builds where the tag sits.
//
// It reads a manifest rather than IR because the compiled bytes are what the
// cluster is handed. A task or step whose body is a foreign templateRef is
// skipped: that template is in another document and Argo checks it there.
func ValidateArgoAccepts(manifest []byte) error {
	return validateAccepts(manifest, false)
}

// ValidateDraftAccepts is ValidateArgoAccepts for a saved Workflow rather than a
// run. A run supplies the workflow's parameters, so an entrypoint input with no
// value yet is not a fault until then; RunParamsSupplied asks at run time. A
// CronWorkflow stays strict, since the cluster starts it with no run behind it.
func ValidateDraftAccepts(manifest []byte) error {
	return validateAccepts(manifest, true)
}

// RunParamsSupplied refuses a run that leaves a required parameter empty: a
// workflow parameter or entrypoint input with no default that the run gave no value.
func RunParamsSupplied(manifest []byte) error {
	j, err := yaml.YAMLToJSON(manifest)
	if err != nil {
		return fmt.Errorf("parse manifest YAML: %w", err)
	}
	var doc struct {
		Spec wfv1.WorkflowSpec `json:"spec"`
	}
	if err := json.Unmarshal(j, &doc); err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}
	args := doc.Spec.Arguments
	for _, p := range args.Parameters {
		if p.Value == nil && p.ValueFrom == nil {
			return errParamNotSupplied(p.Name)
		}
	}
	for _, t := range doc.Spec.Templates {
		if t.Name != doc.Spec.Entrypoint {
			continue
		}
		for _, in := range t.Inputs.Parameters {
			if in.Value != nil || in.Default != nil || in.ValueFrom != nil {
				continue
			}
			if arg := args.GetParameterByName(in.Name); arg != nil && (arg.Value != nil || arg.ValueFrom != nil) {
				continue
			}
			return errParamNotSupplied(in.Name)
		}
	}
	return nil
}

func errParamNotSupplied(name string) error {
	return fmt.Errorf("Parameter %q has no default, so the run has to supply it. Add a value for it to params.", name)
}

func validateAccepts(manifest []byte, draft bool) error {
	j, err := yaml.YAMLToJSON(manifest)
	if err != nil {
		return fmt.Errorf("parse manifest YAML: %w", err)
	}
	var doc struct {
		Kind string          `json:"kind"`
		Spec json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal(j, &doc); err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}
	// The whole spec, because nothing unwraps a cron's workflowSpec before the API server reads it.
	if len(doc.Spec) > 0 {
		var tree any
		if err := json.Unmarshal(doc.Spec, &tree); err != nil {
			return fmt.Errorf("parse spec: %w", err)
		}
		if err := crdEnumsHold(tree, "spec"); err != nil {
			return err
		}
	}
	specJSON := doc.Spec
	if doc.Kind == "CronWorkflow" {
		var cron struct {
			WorkflowSpec json.RawMessage `json:"workflowSpec"`
		}
		if err := json.Unmarshal(specJSON, &cron); err != nil {
			return fmt.Errorf("parse cron spec: %w", err)
		}
		specJSON = cron.WorkflowSpec
	}
	if len(specJSON) == 0 {
		return nil
	}
	var spec wfv1.WorkflowSpec
	if err := json.Unmarshal(specJSON, &spec); err != nil {
		return fmt.Errorf("parse workflow spec: %w", err)
	}

	byName := make(map[string]wfv1.Template, len(spec.Templates))
	for _, t := range spec.Templates {
		byName[t.Name] = t
	}
	// The cluster starts a cron with no run behind it, so nothing can supply what its arguments leave empty.
	if doc.Kind == "CronWorkflow" {
		for _, p := range spec.Arguments.Parameters {
			if p.Value == nil && p.ValueFrom == nil {
				return fmt.Errorf("spec.arguments.%s.value or spec.arguments.%s.valueFrom is required: a schedule has no run to supply it, so give the parameter a value before deploying", p.Name, p.Name)
			}
		}
	}
	wfParams := declaredParameters(spec.Arguments.Parameters)
	// A WorkflowTemplate's workflow parameters come from whatever submits it.
	wfParamsAsked := doc.Kind == "Workflow" || doc.Kind == "CronWorkflow"
	// The entrypoint's caller is the workflow itself, so its arguments are the spec's.
	if t, ok := byName[spec.Entrypoint]; ok {
		if err := artifactsSupplied(t, spec.Arguments); err != nil {
			return err
		}
		// A WorkflowTemplate's entrypoint is checked against fake arguments, not these.
		if (doc.Kind == "Workflow" && !draft) || doc.Kind == "CronWorkflow" {
			if err := parametersSupplied(t, spec.Arguments); err != nil {
				return err
			}
		}
	}
	globalOutputs := globalOutputNames(spec.Templates)
	for _, t := range spec.Templates {
		if t.DAG != nil {
			for _, task := range t.DAG.Tasks {
				if err := checkInvocation(byName, task.Template, task.Inline, task.Arguments); err != nil {
					return err
				}
				if err := inputReferencesResolve(t, task.Name, task.Inline, task.Arguments); err != nil {
					return err
				}
			}
		}
		for _, group := range t.Steps {
			for _, step := range group.Steps {
				if err := checkInvocation(byName, step.Template, step.Inline, step.Arguments); err != nil {
					return err
				}
				if err := inputReferencesResolve(t, step.Name, step.Inline, step.Arguments); err != nil {
					return err
				}
			}
		}
		if err := bodyReferencesResolve(t, byName, wfParams, wfParamsAsked, globalOutputs); err != nil {
			return err
		}
	}
	return nil
}

// paramToken matches a read of a workflow parameter, e.g.
// {{workflow.parameters.rows}}. Argo's expression form, {{=…}}, is not matched:
// template.Validate returns before its validator sees one
// (util/template/validate.go:17).
var paramToken = regexp.MustCompile(`\{\{\s*workflow\.parameters\.([A-Za-z0-9][-A-Za-z0-9_]*)`)

// bodyScope is one span of a template Argo resolves variables over, with every
// input, step, task and item tag that resolves while it does.
type bodyScope struct {
	body  any
	scope map[string]bool
}

// bodyReferencesResolve refuses a template whose own body reads something
// nothing declares. It is one Argo rule, resolveAllVariables
// (workflow/validate/validate.go:797): a tag under inputs., steps., tasks. or
// item. that is not in the scope Argo built for the span it sits in, or a
// workflow parameter that is not in globalParams, fails the whole submission.
//
// An input is in scope because it is declared, not because it has a value.
// validateInputs (:750) writes every declared name in whether or not anything
// ever fills it, which is why an input reading a ConfigMap resolves here.
// workflow.parameters is built from spec.arguments (:215), and a WorkflowTemplate
// is never asked about it at all (:828), because whatever submits it supplies the
// values.
func bodyReferencesResolve(tmpl wfv1.Template, byName map[string]wfv1.Template, wfParams map[string]bool, wfParamsAsked bool, globalOutputs map[string]bool) error {
	for _, span := range bodySpans(tmpl, byName) {
		maps.Copy(span.scope, globalOutputs)
		body, err := json.Marshal(span.body)
		if err != nil {
			return fmt.Errorf("re-read template %q: %w", tmpl.Name, err)
		}
		for _, tag := range tags(string(body)) {
			if why := unresolved(tmpl, tag, span.scope); why != "" {
				return fmt.Errorf("template %q would be refused at admission with \"failed to resolve {{%s}}\": %s, so nothing substitutes it and every run of the workflow fails", tmpl.Name, tag, why)
			}
		}
		for _, m := range paramToken.FindAllStringSubmatch(string(body), -1) {
			name := m[1]
			// The two whole-list forms are variables of their own, not a parameter named json.
			if !wfParamsAsked || wfParams[name] || name == "json" {
				continue
			}
			return fmt.Errorf("template %q would be refused at admission with \"failed to resolve {{workflow.parameters.%s}}\": the body reads a workflow parameter spec.arguments does not declare, so nothing substitutes it and every run of the workflow fails", tmpl.Name, name)
		}
	}
	return nil
}

// bodySpans splits a template the way Argo reads it, each span with the scope
// Argo reads it in. A leaf is read whole (validateLeaf, :860). A Steps template
// is read a step at a time in order (validateSteps, :1062), so a step sees only
// the steps listed before it. A DAG is read a task at a time with every task's
// outputs already in scope (validateDAG, :1433). Both then read their outputs
// (:1257), and a DAG its target (:1513). An inline template's own inputs join
// the scope of the step or task holding it (:1114, :1545).
func bodySpans(tmpl wfv1.Template, byName map[string]wfv1.Template) []bodyScope {
	scope := inputScope(tmpl)
	switch tmpl.GetType() {
	case wfv1.TemplateTypeDAG:
		for _, task := range tmpl.DAG.Tasks {
			addOutputs(scope, "tasks."+task.Name, invoked(byName, task.Template, task.TemplateRef, task.Inline), len(task.WithItems) > 0 || task.WithParam != "")
			// A task with hooks reads its own status, so every span sees it (validateDAG :1533).
			if task.Hooks != nil {
				scope["tasks."+task.Name+".status"] = true
			}
		}
		spans := make([]bodyScope, 0, len(tmpl.DAG.Tasks)+2)
		for _, task := range tmpl.DAG.Tasks {
			own := withInlineInputs(maps.Clone(scope), task.Inline)
			// Argo puts a status in scope only for a task's ancestors (:1542).
			for _, ancestor := range ancestors(tmpl.DAG.Tasks, task.Name) {
				own["tasks."+ancestor+".status"] = true
			}
			addItems(own, task.WithItems, task.WithParam, task.WithSequence)
			spans = append(spans, bodyScope{task, own})
		}
		return append(spans, bodyScope{tmpl.DAG.Target, scope}, bodyScope{tmpl.Outputs, scope})
	case wfv1.TemplateTypeSteps:
		var spans []bodyScope
		for _, group := range tmpl.Steps {
			for _, step := range group.Steps {
				ref := "steps." + step.Name
				called := invoked(byName, step.Template, step.TemplateRef, step.Inline)
				scope[ref+".status"] = true
				// Into the template's scope, not the step's, so every later step can read an item too.
				addItems(scope, step.WithItems, step.WithParam, step.WithSequence)
				if step.HasExitHook() {
					addOutputs(scope, ref, called, false)
				}
				spans = append(spans, bodyScope{step, withInlineInputs(maps.Clone(scope), step.Inline)})
				addOutputs(scope, ref, called, len(step.WithItems) > 0 || step.WithParam != "")
			}
		}
		return append(spans, bodyScope{tmpl.Outputs, scope})
	}
	// By the time Argo reads a leaf, ProcessArgs has overwritten each input's value and valueFrom (workflow/common/util.go:143).
	if tmpl.IsPodType() {
		scope["pod.name"] = true
	}
	leaf := tmpl
	leaf.Inputs.Parameters = make([]wfv1.Parameter, len(tmpl.Inputs.Parameters))
	for i, p := range tmpl.Inputs.Parameters {
		p.Value, p.ValueFrom = nil, nil
		leaf.Inputs.Parameters[i] = p
	}
	return []bodyScope{{leaf, scope}}
}

// inputScope is what validateInputs (:739) puts in scope for a template's own
// inputs, plus {{inputs.parameters}}, which ProcessArgs always substitutes
// (workflow/common/util.go:302).
func inputScope(tmpl wfv1.Template) map[string]bool {
	scope := map[string]bool{"inputs.parameters": true}
	for _, p := range tmpl.Inputs.Parameters {
		scope["inputs.parameters."+p.Name] = true
	}
	for _, a := range tmpl.Inputs.Artifacts {
		scope["inputs.artifacts."+a.Name] = true
		if tmpl.IsLeaf() {
			scope["inputs.artifacts."+a.Name+".path"] = true
		}
	}
	return scope
}

func declaredParameters(params []wfv1.Parameter) map[string]bool {
	names := make(map[string]bool, len(params))
	for _, p := range params {
		names[p.Name] = true
	}
	return names
}

// withInlineInputs adds an inline template's own input names to the scope its
// step or task is read in.
func withInlineInputs(scope map[string]bool, inline *wfv1.Template) map[string]bool {
	if inline != nil {
		for _, p := range inline.Inputs.Parameters {
			scope["inputs.parameters."+p.Name] = true
		}
	}
	return scope
}

// invoked is the template a step or task runs, or nil when it lives in another
// document and this gate cannot see what it outputs.
func invoked(byName map[string]wfv1.Template, name string, ref *wfv1.TemplateRef, inline *wfv1.Template) *wfv1.Template {
	if inline != nil {
		return inline
	}
	if t, ok := byName[name]; ok && ref == nil {
		return &t
	}
	return nil
}

// addOutputs is addOutputsToScope (:1186) for the tags this gate reads. A
// template the gate cannot see could output anything, so every tag under that
// step or task resolves.
func addOutputs(scope map[string]bool, ref string, tmpl *wfv1.Template, aggregate bool) {
	for _, field := range []string{".id", ".startedAt", ".finishedAt", ".hostNodeName"} {
		scope[ref+field] = true
	}
	if tmpl == nil {
		scope[ref+".*"] = true
		return
	}
	if tmpl.Daemon != nil && *tmpl.Daemon {
		scope[ref+".ip"] = true
	}
	if tmpl.HasOutput() {
		scope[ref+".outputs.result"] = true
		scope[ref+".exitCode"] = true
	}
	for _, p := range tmpl.Outputs.Parameters {
		scope[ref+".outputs.parameters."+p.Name] = true
	}
	for _, a := range tmpl.Outputs.Artifacts {
		scope[ref+".outputs.artifacts."+a.Name] = true
	}
	if aggregate {
		if kind := tmpl.GetType(); kind == wfv1.TemplateTypeScript || kind == wfv1.TemplateTypeContainerSet {
			scope[ref+".outputs.result"] = true
			scope[ref+".exitCode"] = true
		}
		scope[ref+".outputs.parameters"] = true
	}
}

// addItems is addItemsToScope (:1139). item.* stands for any key, which Argo
// allows under withParam (:812).
func addItems(scope map[string]bool, items []wfv1.Item, param string, sequence *wfv1.Sequence) {
	switch {
	case len(items) > 0:
		for _, item := range items {
			switch item.GetType() {
			case wfv1.List:
				for i := range item.GetListVal() {
					scope[fmt.Sprintf("item.[%d]", i)] = true
				}
			case wfv1.Map:
				for key := range item.GetMapVal() {
					scope["item."+key] = true
				}
			default:
				scope["item"] = true
			}
		}
	case param != "":
		scope["item"] = true
		scope["item.*"] = true
	case sequence != nil:
		scope["item"] = true
	}
}

// tags is every tag template.Validate hands its validator, trimmed the way
// resolveAllVariables trims it, less the {{=…}} expressions it never validates
// (util/template/validate.go:17).
func tags(s string) []string {
	var out []string
	for {
		start := strings.Index(s, "{{")
		if start < 0 {
			return out
		}
		s = s[start+2:]
		end := strings.Index(s, "}}")
		if end < 0 {
			return out
		}
		if tag := s[:end]; !strings.HasPrefix(tag, "=") {
			out = append(out, strings.TrimSpace(tag))
		}
		s = s[end+2:]
	}
}

// unresolved says why a tag under inputs., steps., tasks. or item. is not in
// scope, or returns "" when it resolves or sits under a prefix this gate leaves
// alone. The exemptions are resolveAllVariables' own (:812, :825, :826).
func unresolved(tmpl wfv1.Template, tag string, scope map[string]bool) string {
	prefix, rest, _ := strings.Cut(tag, ".")
	name, _, _ := strings.Cut(rest, ".")
	ref := prefix + "." + name
	kind := strings.TrimSuffix(prefix, "s")
	switch {
	case scope[tag] || rest == "":
		return ""
	case prefix == "inputs":
		return "the body reads an input the template does not declare"
	case prefix == "item" && scope["item.*"]:
		return ""
	case prefix == "item":
		return "it is not inside a loop whose items carry that key"
	case prefix == "pod":
		return "pod.name is only in scope in a template that runs a pod, and a steps or dag template's own body is not one"
	case prefix == "workflow" && name == "outputs":
		if strings.HasPrefix(tag, "workflow.outputs.parameters.") && scope["workflow.outputs.parameters.*"] || strings.HasPrefix(tag, "workflow.outputs.artifacts.") && scope["workflow.outputs.artifacts.*"] {
			return ""
		}
		return "no template publishes that name as a globalName"
	case prefix == "workflow" && !workflowRoots[name]:
		return "that is not a workflow variable Argo sets"
	case prefix != "steps" && prefix != "tasks", strings.HasPrefix(rest, "name"), scope[ref+".*"]:
		return ""
	case scope[ref+".id"]:
		return fmt.Sprintf("%s %q has no such output", kind, name)
	case prefix == "steps" && hasStep(tmpl, name):
		return fmt.Sprintf("step %q has not run yet where this reads it, because a step sees only the steps listed before it", name)
	}
	return fmt.Sprintf("it reads a %s that template does not contain", kind)
}

// workflowRoots is every workflow.<root> Argo sets or defers to run time (util/variables/keys/globals.go).
var workflowRoots = map[string]bool{
	"name": true, "namespace": true, "uid": true, "creationTimestamp": true, "mainEntrypoint": true,
	"serviceAccountName": true, "priority": true, "parameters": true, "labels": true, "annotations": true,
	"status": true, "duration": true, "failures": true, "outputs": true, "scheduledTime": true,
}

// globalOutputNames is the workflow.outputs tags some template's globalName publishes (validate.go :1211, :1224). A
// globalName that is itself a tag could publish any name, so it opens the whole family.
func globalOutputNames(templates []wfv1.Template) map[string]bool {
	out := map[string]bool{}
	add := func(kind, name string) {
		if name != "" {
			out["workflow.outputs."+kind+"."+name] = true
		}
	}
	for _, t := range templates {
		for _, p := range t.Outputs.Parameters {
			if strings.Contains(p.GlobalName, "{{") {
				out["workflow.outputs.parameters.*"] = true
			}
			add("parameters", p.GlobalName)
		}
		for _, a := range t.Outputs.Artifacts {
			if strings.Contains(a.GlobalName, "{{") {
				out["workflow.outputs.artifacts.*"] = true
			}
			add("artifacts", a.GlobalName)
		}
	}
	return out
}

// dependsName matches a task name in a depends expression, with or without its .Result.
var dependsName = regexp.MustCompile(`([a-zA-Z0-9][-a-zA-Z0-9]*?)\.[A-Z][a-zA-Z]+|([a-zA-Z0-9][-a-zA-Z0-9]*)`)

// ancestors is GetTaskAncestry (workflow/common/ancestry.go:141): every task name the task depends on, transitively.
func ancestors(tasks []wfv1.DAGTask, name string) []string {
	byName := map[string]wfv1.DAGTask{}
	for _, t := range tasks {
		byName[t.Name] = t
	}
	seen := map[string]bool{name: true}
	var out []string
	var walk func(string)
	walk = func(n string) {
		task := byName[n]
		deps := task.Dependencies
		for _, m := range dependsName.FindAllStringSubmatch(task.Depends, -1) {
			deps = append(deps, m[1]+m[2])
		}
		for _, d := range deps {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
				walk(d)
			}
		}
	}
	walk(name)
	return out
}

func hasStep(tmpl wfv1.Template, name string) bool {
	for _, group := range tmpl.Steps {
		for _, step := range group.Steps {
			if step.Name == name {
				return true
			}
		}
	}
	return false
}

// inputToken matches a read of a template input parameter, e.g.
// {{inputs.parameters.rows}}. The bare {{inputs.parameters}} map form has no
// name after the dot and is not matched.
var inputToken = regexp.MustCompile(`\{\{\s*inputs\.parameters\.([A-Za-z0-9][-A-Za-z0-9_]*)`)

// inputReferencesResolve refuses a task or step whose arguments read an input the
// template around it does not declare. An argument is substituted in the caller's
// scope, so a value carrying the callee's own {{inputs.parameters.x}} resolves
// against the caller and fails the whole submission, the same way a dead
// {{tasks.x.…}} does. The exception is an inline template's own inputs, which
// Argo adds to the scope its step or task is read in (:1114, :1545). It is here
// because a leaf that takes a value from another node reads it exactly this way.
func inputReferencesResolve(tmpl wfv1.Template, name string, inline *wfv1.Template, args wfv1.Arguments) error {
	declared := map[string]bool{}
	for _, in := range tmpl.Inputs.Parameters {
		declared[in.Name] = true
	}
	if inline != nil {
		for _, in := range inline.Inputs.Parameters {
			declared[in.Name] = true
		}
	}
	body, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("re-read arguments of %q: %w", name, err)
	}
	for _, m := range inputToken.FindAllStringSubmatch(string(body), -1) {
		if declared[m[1]] {
			continue
		}
		return fmt.Errorf("template %q would be refused at admission with \"%s failed to resolve {{inputs.parameters.%s}}\": the argument is read where the caller stands, and %q declares no such input, so the reference is dead and every run of the workflow fails", tmpl.Name, name, m[1], tmpl.Name)
	}
	return nil
}

// checkInvocation resolves what one task or step runs and checks it against the
// arguments that invocation carries.
func checkInvocation(byName map[string]wfv1.Template, name string, inline *wfv1.Template, args wfv1.Arguments) error {
	var t wfv1.Template
	if inline != nil {
		t = *inline
	} else {
		var ok bool
		if t, ok = byName[name]; !ok {
			return nil
		}
	}
	if err := artifactsSupplied(t, args); err != nil {
		return err
	}
	return parametersSupplied(t, args)
}

// crdEnum is one field an argoproj.io CRD constrains to a fixed set of strings.
// A field is keyed by the object it hangs off, not its full path, because
// the pair is already unambiguous: `strategy` means one enum under artifactGC and
// another under podGC, and no pair repeats with two meanings.
type crdEnum struct {
	parent  string
	field   string
	allowed []string
}

// crdEnums is every enumerated string field across the four CRDs dagweave writes,
// at the Argo version go.mod pins. The API server checks these against the schema
// before the controller sees the object, so a parameter reference in one of them
// is refused at admission and no Argo rule gets a say.
// TestCRDEnumsMatchTheCRD re-derives this list from the CRDs shipped in the
// pinned module, so the next enum field Argo adds fails the build.
var crdEnums = []crdEnum{
	{"artifactGC", "strategy", []string{"", "OnWorkflowCompletion", "OnWorkflowDeletion", "Never"}},
	{"gauge", "operation", []string{"Set", "Add", "Sub"}},
	{"podGC", "strategy", []string{"", "OnPodCompletion", "OnPodSuccess", "OnWorkflowCompletion", "OnWorkflowSuccess"}},
	{"resource", "action", []string{"get", "create", "apply", "delete", "replace", "patch"}},
	{"resource", "mergeStrategy", []string{"strategic", "merge", "json"}},
	{"retryStrategy", "retryPolicy", []string{"Always", "OnFailure", "OnError", "OnTransientError"}},
	{"s3", "addressingStyle", []string{"", "path", "virtual-hosted"}},
	{"spec", "concurrencyPolicy", []string{"Allow", "Forbid", "Replace"}},
}

// crdOpaqueFields are the fields the CRDs mark x-kubernetes-preserve-unknown-fields,
// keyed the way crdEnums is. The API server checks nothing under one, so an enum
// value inside is not refused there. TestCRDEnumsMatchTheCRD re-derives this too.
var crdOpaqueFields = []string{"steps.inline", "steps.withItems", "tasks.inline", "tasks.withItems", "templateDefaults.plugin", "templates.plugin"}

// crdEnumsHold walks the spec as the API server reads it, as a generic tree,
// because the Go types hold an off-enum value as happily as an allowed one.
// parent is the key the current node hangs off; array elements inherit it, so a
// template inside spec.templates still sits under "templates".
func crdEnumsHold(node any, parent string) error {
	switch v := node.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if slices.Contains(crdOpaqueFields, parent+"."+k) {
				continue
			}
			if s, ok := v[k].(string); ok {
				if e, found := crdEnumFor(parent, k); found && !slices.Contains(e.allowed, s) {
					return fmt.Errorf("the API server would refuse this before Argo runs, with \"%s.%s: Unsupported value: %q: supported values: %s\": the CRD enumerates this field, and the schema is checked before anything substitutes a parameter into it",
						parent, k, s, strings.Join(quoted(e.allowed), ", "))
				}
			}
			if err := crdEnumsHold(v[k], k); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range v {
			if err := crdEnumsHold(child, parent); err != nil {
				return err
			}
		}
	}
	return nil
}

func crdEnumFor(parent, field string) (crdEnum, bool) {
	for _, e := range crdEnums {
		if e.parent == parent && e.field == field {
			return e, true
		}
	}
	return crdEnum{}, false
}

func quoted(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, strconv.Quote(v))
	}
	return out
}

// parametersSupplied is the parameter half of the same loop: ProcessArgs takes
// the input's own default, lets an argument overwrite it, and then
// substituteAndGetConfigMapValue refuses whatever is still empty
// (workflow/common/util.go:137, :143, :189 at v4.1.0).
//
// An argument overwrites both fields, so an argument with no value of its own
// leaves the input emptier than declaring nothing would have. An input reading a
// ConfigMap never reaches the test, because Argo goes looking for the value
// instead of asking who supplied it. And a WorkflowTemplate's entrypoint is
// validated against placeholder arguments (FakeArguments,
// workflow/validate/validate.go:266), so only a document the cluster runs has its
// entrypoint asked this question.
func parametersSupplied(tmpl wfv1.Template, args wfv1.Arguments) error {
	for _, in := range tmpl.Inputs.Parameters {
		value, valueFrom := in.Value, in.ValueFrom
		if value == nil {
			value = in.Default
		}
		if arg := args.GetParameterByName(in.Name); arg != nil {
			value, valueFrom = arg.Value, arg.ValueFrom
		}
		if value != nil || (valueFrom != nil && valueFrom.ConfigMapKeyRef != nil) {
			continue
		}
		return fmt.Errorf("template %q would be refused at admission with \"inputs.parameters.%s was not supplied\": nothing hands it that parameter, and it carries no default of its own", tmpl.Name, in.Name)
	}
	return nil
}

// artifactsSupplied is Argo's own test, in Argo's own words, so a reader who hits
// it can search the message and find the check that produced it.
func artifactsSupplied(tmpl wfv1.Template, args wfv1.Arguments) error {
	for _, in := range tmpl.Inputs.Artifacts {
		if in.Optional || in.HasLocationOrKey() {
			continue
		}
		if args.GetArtifactByName(in.Name) != nil {
			continue
		}
		return fmt.Errorf("template %q would be refused at admission with \"inputs.artifacts.%s was not supplied\": nothing hands it that artifact and the input is not optional", tmpl.Name, in.Name)
	}
	return nil
}
