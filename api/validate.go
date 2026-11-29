// The pre-flight check a model runs on a draft workflow before anyone commits
// it. Nothing is stored and nothing is dispatched: the same bytes always give
// the same answer. The document is read through the very importer and compiler
// the canvas uses, so this cannot pass a draft the canvas would then refuse.
//
// Two views of the same bytes are needed. The generic tree still holds keys
// Argo's Go types cannot, which is how a misspelt field is caught at all; the
// typed spec is what Argo sees, which is what the reference checks run against.
// A third view, the compiled manifest, is put to the cluster's own admission
// rules, so the verdict here is the verdict the dispatch would give.

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/ir"
)

// The two document shapes the tool accepts, echoed back so a caller can see how its input was read.
const (
	formatArgoYAML = "argo-yaml"
	formatIR       = "dagweave-ir"
)

// A fault either stops the workflow running or only wastes a line of it.
const (
	severityError   = "error"
	severityWarning = "warning"
)

// Fault classes: the rule is the machine-readable half of a fault, the message the half a person reads.
const (
	ruleParse            = "parse"
	ruleSchema           = "schema"
	ruleUnknownField     = "unknown-field"
	ruleEntrypointUnset  = "entrypoint-unset"
	ruleTemplateNotFound = "template-not-found"
	ruleTaskNotFound     = "task-not-found"
	ruleUnusedParameter  = "unused-parameter"
	ruleImport           = "import"
	ruleCompile          = "compile"
	ruleNotRunnable      = "not-runnable"
	ruleNotAccepted      = "not-accepted"
)

var errValidateWorkflowRequired = errors.New("workflow is required: send the candidate document as a string, either Argo YAML or dagweave IR JSON")

// v1ValidateRequest is the whole body: one document, no options.
type v1ValidateRequest struct {
	Workflow string `json:"workflow"`
}

// workflowFault is one thing wrong with the document, at the place it is wrong.
type workflowFault struct {
	Severity string `json:"severity"`
	Rule     string `json:"rule"`
	// Path locates the fault in the document the caller sent: a dotted manifest
	// path for Argo YAML, a JSON pointer for IR. Empty when nothing narrower than
	// the whole document is to blame.
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

// workflowValidation is the answer: what is wrong, and what the draft becomes.
type workflowValidation struct {
	Valid    bool            `json:"valid"`
	Format   string          `json:"format"`
	Faults   []workflowFault `json:"faults"`
	Manifest string          `json:"manifest,omitempty"`
	// ir is the graph the checks ran against, in the shape the store holds. It
	// never leaves the server as JSON; the save path takes it so a document is
	// converted once, by the code that just validated it.
	ir json.RawMessage
}

// v1ValidateWorkflow answers 200 with the faults it found. An unusable document
// is not an HTTP error: the faults ARE the result, and a caller handed a 4xx
// would be left to guess at them from an error string.
func (s *Server) v1ValidateWorkflow(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var req v1ValidateRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Workflow) == "" {
		writeError(w, http.StatusBadRequest, errValidateWorkflowRequired)
		return
	}
	out := validateWorkflowDocument([]byte(req.Workflow))
	writeJSON(w, http.StatusOK, out)
}

// validateWorkflowDocument checks one candidate workflow, whichever of the two shapes it arrived in.
func validateWorkflowDocument(doc []byte) workflowValidation {
	if isIRDocument(doc) {
		return validateIRDocument(doc)
	}
	return validateArgoDocument(doc)
}

// isIRDocument tells the two shapes apart by the keys the IR schema requires, so
// a caller never has to declare which one it sent.
func isIRDocument(doc []byte) bool {
	var top map[string]json.RawMessage
	if err := yaml.Unmarshal(doc, &top); err != nil {
		return false
	}
	_, nodes := top["nodes"]
	_, edges := top["edges"]
	return nodes && edges
}

// validateIRDocument checks graph IR, schema first: IR that does not satisfy it
// cannot be compiled, and every later check would only restate that. The
// manifest checks are not run on what it compiles to: that
// manifest is dagweave's own output, so a misspelt field sitting in it is
// dagweave's to fix and the caller could do nothing with the report. The
// admission rules are the exception, and acceptedFaults says why.
func validateIRDocument(doc []byte) workflowValidation {
	out := workflowValidation{Format: formatIR, Faults: []workflowFault{}}
	// YAML 1.1 would read a bare y or n as a boolean and report the coercion in its own words, so IR is JSON only.
	if !json.Valid(doc) {
		return finish(out, workflowFault{severityError, ruleParse, "", "graph IR is a JSON document, and this one is not valid JSON. Send it as JSON; YAML is only read for an Argo manifest."})
	}
	raw := doc
	if err := ir.Validate(raw); err != nil {
		return finish(out, schemaFaults(err)...)
	}
	out.ir = raw
	if err := compiler.ValidateRunnable(raw); err != nil {
		out.Faults = append(out.Faults, workflowFault{severityError, ruleNotRunnable, "", err.Error()})
	}
	manifest, err := compiler.Compile(raw)
	if err != nil {
		return finish(out, workflowFault{severityError, ruleCompile, "", "Dagweave couldn't compile this workflow: " + err.Error()})
	}
	out.Manifest = string(manifest)
	return finish(out, acceptedFaults(out.Manifest)...)
}

// validateArgoDocument checks an Argo manifest as written, then compiles it so
// the caller sees what dagweave makes of it. The manifest checks
// run on the input and not on the compiled output: a field Argo does not define
// is dropped by the round-trip, so the output would show nothing wrong at all.
func validateArgoDocument(doc []byte) workflowValidation {
	out := workflowValidation{Format: formatArgoYAML, Faults: manifestFaults(doc)}
	for _, f := range out.Faults {
		if f.Rule == ruleParse {
			return finish(out)
		}
	}
	wf, err := decompiler.Decompile(doc)
	if err != nil {
		return finish(out, workflowFault{severityError, ruleImport, "", "Dagweave couldn't import this manifest: " + err.Error()})
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		return finish(out, workflowFault{severityError, ruleImport, "", err.Error()})
	}
	out.ir = raw
	if err := compiler.ValidateRunnable(raw); err != nil {
		out.Faults = append(out.Faults, workflowFault{severityError, ruleNotRunnable, "", err.Error()})
	}
	manifest, err := compiler.Compile(raw)
	if err != nil {
		return finish(out, workflowFault{severityError, ruleCompile, "", "Dagweave couldn't compile this manifest: " + err.Error()})
	}
	out.Manifest = string(manifest)
	return finish(out, acceptedFaults(out.Manifest)...)
}

// acceptedFaultWhere sends the reader to the document the named template is in,
// which is the answer's own manifest field and not the draft they sent.
const acceptedFaultWhere = ". Template names here are dagweave's compiled ones, so look for this template in the manifest field of this answer rather than in the document you sent"

// acceptedFaults asks of the compiled bytes the question compiling never asks:
// would the cluster's admission take them. It runs the same check on the same
// bytes the dispatch runs (api/runs.go), so an author is told at edit time what
// they would otherwise hear only once a run had been started and refused. The
// one difference is a Workflow's entrypoint parameters, which a run supplies.
//
// The fault is the author's even though it sits in dagweave's output: what these
// rules catch is an expression carried faithfully through from what the author
// wrote, such as a when: reading a task that no longer exists. Path is left
// empty because the location is in the compiled manifest rather than in the
// document the caller sent, and pointing at the wrong document is worse than
// pointing at none. The template a rule names is compiled output too, and a
// template dagweave named itself is one the author cannot search for, so the
// fault says which document those names belong to.
func acceptedFaults(manifest string) []workflowFault {
	if err := compiler.ValidateDraftAccepts([]byte(manifest)); err != nil {
		return []workflowFault{{severityError, ruleNotAccepted, "", err.Error() + acceptedFaultWhere}}
	}
	return nil
}

// finish appends the last faults and settles the verdict: a warning is something to fix, not a reason to refuse the document.
func finish(out workflowValidation, extra ...workflowFault) workflowValidation {
	out.Faults = append(out.Faults, extra...)
	out.Valid = true
	for _, f := range out.Faults {
		if f.Severity == severityError {
			out.Valid = false
		}
	}
	return out
}

// schemaFaults flattens a JSON Schema failure into one fault per violation, each
// keeping the instance location the validator already knows.
func schemaFaults(err error) []workflowFault {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []workflowFault{{severityError, ruleSchema, "", err.Error()}}
	}
	out := []workflowFault{}
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			if unit := e.BasicOutput(); unit.Error != nil {
				out = append(out, workflowFault{severityError, ruleSchema, unit.InstanceLocation, unit.Error.String()})
			}
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	if len(out) == 0 {
		out = append(out, workflowFault{severityError, ruleSchema, "", ve.Error()})
	}
	return out
}

// invalidIRCode is the machine-readable tag on a write refused for its shape, so the
// bulk importer can report the reason per item the way it reports the feature gates.
const invalidIRCode = "invalid_ir"

// A caller who is told only that the save failed has to guess which of forty nodes did
// it, so only the count is elided and never the distinct faults themselves.
const maxRefusalFaults = 5

// One wrong field in a fifty-step DAG is one thing to fix, so the places past the
// third are a count and not a list.
const maxRefusalPlaces = 3

// schemaFault is one distinct thing wrong and everywhere in the document it is wrong.
type schemaFault struct {
	message string
	places  []string
}

// collapseFaults groups the validator's report by what is wrong. It names every
// failure including the same one at every array index, so a manifest with one bad
// field in a fifty-step DAG arrives here as fifty entries of one fault. Document
// order is kept, so the first thing a reader sees is the first thing wrong.
func collapseFaults(faults []workflowFault) []schemaFault {
	out := []schemaFault{}
	at := map[string]int{}
	for _, f := range faults {
		i, seen := at[f.Message]
		if !seen {
			at[f.Message] = len(out)
			out = append(out, schemaFault{message: f.Message})
			i = len(out) - 1
		}
		if f.Path != "" {
			out[i].places = append(out[i].places, f.Path)
		}
	}
	return out
}

// where words the locations of one fault: a list while a reader can hold it, a
// count past that, and nothing at all when the validator named no location.
func (f schemaFault) where() string {
	switch {
	case len(f.places) == 0:
		return ""
	case len(f.places) <= maxRefusalPlaces:
		return " at " + strings.Join(f.places, ", ")
	default:
		return fmt.Sprintf(" at %s and %d more places",
			strings.Join(f.places[:maxRefusalPlaces], ", "), len(f.places)-maxRefusalPlaces)
	}
}

// schemaSentence is what a person reads when their document does not validate:
// each distinct fault once, where it is, and how much was left out.
func schemaSentence(err error) string {
	faults := collapseFaults(schemaFaults(err))
	parts := make([]string, 0, len(faults))
	for _, f := range faults[:min(len(faults), maxRefusalFaults)] {
		parts = append(parts, f.message+f.where())
	}
	more := ""
	if len(faults) > maxRefusalFaults {
		more = fmt.Sprintf(", and %d more problems", len(faults)-maxRefusalFaults)
	}
	return strings.Join(parts, "; ") + more
}

// schemaRefusal turns a Validate failure into the one sentence a write path answers with.
func schemaRefusal(err error, doc []byte) error {
	return &detailedError{
		plain:  plainSchemaSentence(err, doc) + " Nothing was saved.",
		detail: fmt.Sprintf("This workflow doesn't match the schema, so it wasn't saved: %s", schemaSentence(err)),
	}
}

// compileRefusal is the same sentence for the read path, which stores nothing to
// begin with, so what it owes the caller is what to fix rather than what was kept.
// Anything that is not the validator's is the compiler's own refusal, which is already the sentence worth reading, and is passed through.
func compileRefusal(err error, doc []byte) error {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return err
	}
	return &detailedError{
		plain:  plainSchemaSentence(err, doc),
		detail: fmt.Sprintf("This workflow doesn't match the schema: %s", schemaSentence(err)),
	}
}

// pathString is one scalar string in the document and where it sits; every interpolation check works off this list.
type pathString struct {
	path  string
	value string
}

// manifestFaults reports what is wrong with one Argo manifest.
func manifestFaults(doc []byte) []workflowFault {
	faults := []workflowFault{}
	normalized, spec, kind, err := decompiler.ManifestSpec(doc)
	if err != nil {
		return append(faults, workflowFault{severityError, ruleParse, "", "the document does not parse as an Argo manifest: " + err.Error()})
	}
	raw, err := yaml.YAMLToJSON(normalized)
	if err != nil {
		return append(faults, workflowFault{severityError, ruleParse, "", "the document does not parse as YAML: " + err.Error()})
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return append(faults, workflowFault{severityError, ruleParse, "", "the document does not parse as YAML: " + err.Error()})
	}
	top, _ := tree.(map[string]any)
	if _, ok := top["spec"]; !ok {
		return append(faults, workflowFault{severityError, ruleParse, "", "this has no spec, so it is not a workflow manifest. Send an Argo Workflow, WorkflowTemplate, ClusterWorkflowTemplate or CronWorkflow, or dagweave IR."})
	}
	if !argoKinds[kind] {
		return append(faults, workflowFault{severityError, ruleParse, "kind",
			fmt.Sprintf("kind %q is not a workflow manifest. Send a Workflow, WorkflowTemplate, ClusterWorkflowTemplate or CronWorkflow.", kind)})
	}

	root, base := reflect.TypeOf(wfv1.Workflow{}), "spec"
	if kind == "CronWorkflow" {
		root, base = reflect.TypeOf(wfv1.CronWorkflow{}), "spec.workflowSpec"
	}
	var strs []pathString
	walkDocument(tree, root, "", &faults, &strs)

	faults = append(faults, templateFaults(spec, kind, base)...)
	faults = append(faults, taskFaults(spec, base, strs)...)
	faults = append(faults, parameterFaults(spec, base, strs)...)
	return faults
}

// walkDocument descends the generic tree beside the Argo type that should hold
// it, reporting keys the type has no field for and collecting every string with
// its path. A subtree whose type is opaque (free-form by design, or decoded by
// hand) is still walked for strings, because interpolations live in there too.
func walkDocument(node any, t reflect.Type, path string, faults *[]workflowFault, strs *[]pathString) {
	switch v := node.(type) {
	case map[string]any:
		t = concrete(t)
		// Sorted, because the fault list is read by a machine and must not reshuffle between two calls on the same bytes.
		keys := slices.Sorted(maps.Keys(v))
		if t != nil && t.Kind() == reflect.Map {
			for _, k := range keys {
				walkDocument(v[k], t.Elem(), join(path, k), faults, strs)
			}
			return
		}
		var fields map[string]reflect.Type
		if t != nil && t.Kind() == reflect.Struct {
			fields = jsonFields(t)
		}
		for _, k := range keys {
			if fields == nil {
				walkDocument(v[k], nil, join(path, k), faults, strs)
				continue
			}
			ft, ok := fields[k]
			if !ok {
				*faults = append(*faults, unknownFieldFault(k, path, fields))
				walkDocument(v[k], nil, join(path, k), faults, strs)
				continue
			}
			walkDocument(v[k], ft, join(path, k), faults, strs)
		}
	case []any:
		et := elemType(t)
		for i, child := range v {
			walkDocument(child, et, fmt.Sprintf("%s[%d]", path, i), faults, strs)
		}
	case string:
		*strs = append(*strs, pathString{path, v})
	}
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func unknownFieldFault(key, path string, fields map[string]reflect.Type) workflowFault {
	where := "the document root"
	if path != "" {
		where = path
	}
	msg := fmt.Sprintf("unknown field %q at %s. Argo has no such field, so it won't do anything", key, where)
	if near := nearestField(key, fields); near != "" {
		msg += fmt.Sprintf(". Did you mean %q?", near)
	}
	return workflowFault{severityWarning, ruleUnknownField, join(path, key), msg}
}

// parallelStepsType decodes itself from a bare array, so the type alone says nothing about what is inside it.
var parallelStepsType = reflect.TypeOf(wfv1.ParallelSteps{})

var stepSliceType = reflect.TypeOf([]wfv1.WorkflowStep{})

var jsonUnmarshaler = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()

// concrete resolves t to the type actually describing the document node, or nil
// when the node is free-form and its keys cannot be checked against anything.
func concrete(t reflect.Type) reflect.Type {
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == parallelStepsType {
		return stepSliceType
	}
	if t.Kind() == reflect.Interface {
		return nil
	}
	if reflect.PointerTo(t).Implements(jsonUnmarshaler) {
		return nil
	}
	return t
}

func elemType(t reflect.Type) reflect.Type {
	t = concrete(t)
	if t == nil || (t.Kind() != reflect.Slice && t.Kind() != reflect.Array) {
		return nil
	}
	return t.Elem()
}

// jsonFields maps the JSON names t defines to the types behind them, promoting
// an embedded struct's fields the way encoding/json does.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case name == "-":
			continue
		case name != "":
			out[name] = f.Type
		case f.Anonymous:
			embedded := f.Type
			for embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				for k, v := range jsonFields(embedded) {
					out[k] = v
				}
			}
		default:
			out[f.Name] = f.Type
		}
	}
	return out
}

// nearestField picks the defined field a misspelling most likely meant, or "" when nothing is close enough to suggest.
func nearestField(key string, fields map[string]reflect.Type) string {
	best, bestDist := "", len(key)/2+1
	for name := range fields {
		d := editDistance(strings.ToLower(key), strings.ToLower(name))
		if d < bestDist || (d == bestDist && best != "" && name < best) {
			best, bestDist = name, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(min(cur[j-1]+1, prev[j]+1), prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// templateFaults reports every name that should resolve to a template in this
// document and does not. Behind a workflowTemplateRef the referenced spec's
// templates are merged in at submit time, so nothing here can be judged.
func templateFaults(spec *wfv1.WorkflowSpec, kind, base string) []workflowFault {
	out := []workflowFault{}
	if spec == nil || spec.WorkflowTemplateRef != nil {
		return out
	}
	defined := map[string]bool{}
	names := []string{}
	for i := range spec.Templates {
		if n := spec.Templates[i].Name; n != "" {
			defined[n] = true
			names = append(names, n)
		}
	}
	known := "This workflow defines: " + strings.Join(names, ", ") + "."
	if len(names) == 0 {
		known = "This workflow defines no templates."
	}
	check := func(name, path, what string) {
		if name == "" || defined[name] {
			return
		}
		out = append(out, workflowFault{severityError, ruleTemplateNotFound, path,
			fmt.Sprintf("%s names template %q, which this workflow does not define. %s", what, name, known)})
	}

	// A template library legitimately has no entrypoint; a workflow that runs on its own does not.
	if spec.Entrypoint == "" && (kind == "Workflow" || kind == "CronWorkflow") {
		out = append(out, workflowFault{severityError, ruleEntrypointUnset, base + ".entrypoint",
			"spec.entrypoint is not set, so Argo has no template to start at. " + known})
	}
	check(spec.Entrypoint, base+".entrypoint", base+".entrypoint")
	check(spec.OnExit, base+".onExit", base+".onExit")
	checkHooks(spec.Hooks, base, check)
	for i := range spec.Templates {
		walkTemplate(&spec.Templates[i], fmt.Sprintf("%s.templates[%d]", base, i), func(h templateHolder) {
			if h.templateRef == nil && h.inline == nil {
				check(h.template, h.path+".template", h.path+".template")
			}
			check(h.onExit, h.path+".onExit", h.path+".onExit")
			checkHooks(h.hooks, h.path, check)
		})
	}
	return out
}

// checkHooks runs check over a lifecycle hook map in a fixed order, so two calls on the same document agree.
func checkHooks(hooks wfv1.LifecycleHooks, base string, check func(name, path, what string)) {
	for _, event := range slices.Sorted(maps.Keys(hooks)) {
		if hook := hooks[event]; hook.TemplateRef == nil {
			p := fmt.Sprintf("%s.hooks.%s.template", base, event)
			check(hook.Template, p, p)
		}
	}
}

// templateHolder is a task or a step, flattened to the fields both carry that can name another template.
type templateHolder struct {
	path        string
	name        string
	template    string
	onExit      string
	templateRef *wfv1.TemplateRef
	inline      *wfv1.Template
	hooks       wfv1.LifecycleHooks
}

// walkTemplate visits every task and step in tmpl, descending into inline
// templates, and calls visit with the path each sits at.
func walkTemplate(tmpl *wfv1.Template, path string, visit func(templateHolder)) {
	if tmpl.DAG != nil {
		for i := range tmpl.DAG.Tasks {
			task := &tmpl.DAG.Tasks[i]
			p := fmt.Sprintf("%s.dag.tasks[%d]", path, i)
			visit(templateHolder{p, task.Name, task.Template, task.OnExit, task.TemplateRef, task.Inline, task.Hooks})
			if task.Inline != nil {
				walkTemplate(task.Inline, p+".inline", visit)
			}
		}
	}
	for g := range tmpl.Steps {
		for i := range tmpl.Steps[g].Steps {
			step := &tmpl.Steps[g].Steps[i]
			p := fmt.Sprintf("%s.steps[%d][%d]", path, g, i)
			visit(templateHolder{p, step.Name, step.Template, step.OnExit, step.TemplateRef, step.Inline, step.Hooks})
			if step.Inline != nil {
				walkTemplate(step.Inline, p+".inline", visit)
			}
		}
	}
}

// dependsName matches one identifier in a depends expression; the status suffix after the dot is not part of the name.
var dependsName = regexp.MustCompile(`[A-Za-z0-9][-A-Za-z0-9_.]*`)

// taskToken matches a read of a sibling's output, e.g. {{tasks.checkout.outputs.artifacts.repo}}.
var taskToken = regexp.MustCompile(`\{\{\s*(?:tasks|steps)\.([A-Za-z0-9][-A-Za-z0-9_]*)\.`)

// taskFaults reports every name that should resolve to a task or step of the
// same template and does not, whether it was written as a dependency or
// interpolated as a sibling's output.
func taskFaults(spec *wfv1.WorkflowSpec, base string, strs []pathString) []workflowFault {
	out := []workflowFault{}
	if spec == nil {
		return out
	}
	for i := range spec.Templates {
		tmpl := &spec.Templates[i]
		tp := fmt.Sprintf("%s.templates[%d]", base, i)
		names, ordered := taskNames(tmpl)
		known := "Tasks here: " + strings.Join(ordered, ", ") + "."
		if len(ordered) == 0 {
			known = "This template has no tasks."
		}
		if tmpl.DAG != nil {
			for j := range tmpl.DAG.Tasks {
				task := &tmpl.DAG.Tasks[j]
				p := fmt.Sprintf("%s.dag.tasks[%d]", tp, j)
				for k, dep := range task.Dependencies {
					if !names[dep] {
						out = append(out, workflowFault{severityError, ruleTaskNotFound, fmt.Sprintf("%s.dependencies[%d]", p, k),
							fmt.Sprintf("task %q depends on %q, which template %q does not contain. %s", task.Name, dep, tmpl.Name, known)})
					}
				}
				for _, dep := range dependsTaskNames(task.Depends) {
					if !names[dep] {
						out = append(out, workflowFault{severityError, ruleTaskNotFound, p + ".depends",
							fmt.Sprintf("task %q depends on %q, which template %q does not contain. %s", task.Name, dep, tmpl.Name, known)})
					}
				}
			}
		}
		for _, s := range strs {
			if !strings.HasPrefix(s.path, tp+".") {
				continue
			}
			// Argo's validateSteps reads a Steps template's steps and outputs and never its metrics.
			if len(tmpl.Steps) > 0 && strings.HasPrefix(s.path, tp+".metrics.") {
				continue
			}
			for _, m := range taskToken.FindAllStringSubmatch(s.value, -1) {
				// resolveAllVariables lets any tag starting steps.name or tasks.name through unread (validate.go:825).
				if names[m[1]] || strings.HasPrefix(m[1], "name") {
					continue
				}
				out = append(out, workflowFault{severityError, ruleTaskNotFound, s.path,
					fmt.Sprintf("this reads the output of %q, which template %q does not contain. %s", m[1], tmpl.Name, known)})
			}
		}
	}
	return out
}

// taskNames collects the task and step names of tmpl, inline templates
// included: a reference inside an inline template resolves against its own
// siblings, and counting them all is what keeps a valid one off the fault list.
func taskNames(tmpl *wfv1.Template) (map[string]bool, []string) {
	names := map[string]bool{}
	ordered := []string{}
	walkTemplate(tmpl, "", func(h templateHolder) {
		if h.name != "" && !names[h.name] {
			names[h.name] = true
			ordered = append(ordered, h.name)
		}
	})
	return names, ordered
}

// dependsTaskNames pulls the task names out of a depends expression, dropping
// the operators and the status suffix each name may carry.
func dependsTaskNames(depends string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, token := range dependsName.FindAllString(depends, -1) {
		name, _, _ := strings.Cut(token, ".")
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// parameterFaults reports parameters the document declares and never reads.
// Nothing breaks, but a model that believes it wired a value through has not,
// and the unread name is the evidence.
func parameterFaults(spec *wfv1.WorkflowSpec, base string, strs []pathString) []workflowFault {
	out := []workflowFault{}
	if spec == nil {
		return out
	}
	// Argo hands the workflow's own arguments to the entrypoint template by name, so a matching input reads them.
	entrypointInputs := map[string]bool{}
	for i := range spec.Templates {
		if spec.Templates[i].Name != spec.Entrypoint {
			continue
		}
		for _, p := range spec.Templates[i].Inputs.Parameters {
			entrypointInputs[p.Name] = true
		}
	}
	// Behind a workflowTemplateRef the arguments are read by the referenced spec, which is not in this document.
	wholeMap := usesScope(strs, "workflow.parameters")
	for i, p := range spec.Arguments.Parameters {
		if spec.WorkflowTemplateRef != nil || wholeMap || entrypointInputs[p.Name] || usesParam(strs, "workflow.parameters", p.Name) {
			continue
		}
		out = append(out, workflowFault{severityWarning, ruleUnusedParameter, fmt.Sprintf("%s.arguments.parameters[%d]", base, i),
			fmt.Sprintf("parameter %q is declared and never read. Reference it as {{workflow.parameters.%s}} or drop it.", p.Name, p.Name)})
	}

	for i := range spec.Templates {
		tmpl := &spec.Templates[i]
		// A suspend template's inputs are filled in by whoever resumes it, not interpolated.
		if tmpl.Suspend != nil {
			continue
		}
		tp := fmt.Sprintf("%s.templates[%d]", base, i)
		inside := []pathString{}
		for _, s := range strs {
			if strings.HasPrefix(s.path, tp+".") {
				inside = append(inside, s)
			}
		}
		for j, p := range tmpl.Inputs.Parameters {
			if usesParam(inside, "inputs.parameters", p.Name) {
				continue
			}
			out = append(out, workflowFault{severityWarning, ruleUnusedParameter, fmt.Sprintf("%s.inputs.parameters[%d]", tp, j),
				fmt.Sprintf("template %q declares parameter %q and never reads it. Reference it as {{inputs.parameters.%s}} or drop it.", tmpl.Name, p.Name, p.Name)})
		}
	}
	return out
}

// usesParam reports whether any string reads scope.name, in the dotted form or either bracket form Argo allows.
func usesParam(strs []pathString, scope, name string) bool {
	q, n := regexp.QuoteMeta(scope), regexp.QuoteMeta(name)
	pat := regexp.MustCompile(q + `(?:\.` + n + `(?:[^-A-Za-z0-9_]|$)|\['` + n + `'\]|\["` + n + `"\])`)
	for _, s := range strs {
		if pat.MatchString(s.value) {
			return true
		}
	}
	return false
}

// usesScope reports whether any string reads the whole scope at once, e.g. {{workflow.parameters}} for every argument as JSON.
func usesScope(strs []pathString, scope string) bool {
	pat := regexp.MustCompile(regexp.QuoteMeta(scope) + `\s*\}\}`)
	for _, s := range strs {
		if pat.MatchString(s.value) {
			return true
		}
	}
	return false
}
