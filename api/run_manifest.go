// One submitted manifest reduced to what two runs can be compared on: which step
// runs which image, with which declared resources, under which pod spec. None of
// it is a straight field read. Argo hides the steps behind an entrypoint template
// that fans out to leaf templates, and dagweave's own compiler emits leaves whose
// image is a placeholder filled in by the calling task, so container.image on its
// own reports "{{inputs.parameters.image}}" and never a tag. Everything here is
// best-effort against a stored blob: a manifest that will not parse yields no
// steps at all, which the diff reports instead of half-answering.

package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

// manifestSpec is one run's manifest reduced to the comparable surface. The
// pod-spec fields are the workflow-level ones; a template that overrides them
// carries its own copy on its stepSpec.
type manifestSpec struct {
	Steps          map[string]stepSpec
	ServiceAccount string
	NodeSelector   string
	Tolerations    string
	// Unresolved names steps whose template body is not in this manifest, which
	// is the templateRef case: the manifest points at a WorkflowTemplate living
	// on the cluster, so that step's image was never in the bytes we sent.
	Unresolved []string
	// Definitions is everything the manifest says each step does, as one comparison
	// key: the task that calls it and the template it runs, without template names.
	Definitions map[string]string
}

// stepSpec is one step's comparable surface. Empty strings mean the manifest did
// not set the field, which compares equal to another run that also did not.
type stepSpec struct {
	Image          string
	ReqCPU, ReqMem string
	LimCPU, LimMem string
	ServiceAccount string
	NodeSelector   string
	Tolerations    string
}

// parseManifest projects a stored manifest. The bool is false for a run with no
// manifest (dispatched before the column existed) and for one that will not
// parse or carries no entrypoint, so a caller can tell "nothing to compare"
// apart from "compared and identical".
func parseManifest(raw string) (manifestSpec, bool) {
	if strings.TrimSpace(raw) == "" {
		return manifestSpec{}, false
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return manifestSpec{}, false
	}
	spec := mapAt(doc, "spec")
	entry := strAt(spec, "entrypoint")
	if spec == nil || entry == "" {
		return manifestSpec{}, false
	}

	w := &manifestWalk{
		templates: map[string]map[string]any{},
		wfParams:  paramMap(sliceAt(mapAt(spec, "arguments"), "parameters")),
		out:       map[string]stepSpec{},
		defs:      map[string]string{},
	}
	for _, t := range sliceAt(spec, "templates") {
		tm, _ := t.(map[string]any)
		if n := strAt(tm, "name"); n != "" {
			w.templates[n] = tm
		}
	}
	w.visit(entry, "", nil, map[string]bool{})
	if len(w.out) == 0 && len(w.unresolved) == 0 {
		return manifestSpec{}, false
	}
	sort.Strings(w.unresolved)
	return manifestSpec{
		Steps:          w.out,
		ServiceAccount: strAt(spec, "serviceAccountName"),
		NodeSelector:   canonical(spec["nodeSelector"]),
		Tolerations:    canonical(spec["tolerations"]),
		Unresolved:     w.unresolved,
		Definitions:    w.defs,
	}, true
}

// manifestWalk carries the template index and the accumulated steps down the
// recursion, so visit only has to pass what actually changes per branch.
type manifestWalk struct {
	templates  map[string]map[string]any
	wfParams   map[string]string
	out        map[string]stepSpec
	defs       map[string]string
	unresolved []string
}

// visit records one entry per step, keyed by the task name so a step keeps the
// name its author gave it; a nested dag/steps template prefixes its children
// with a dot. path is the templates already entered on this branch, so a
// template reached twice down two branches is still recorded twice while a
// cyclic manifest cannot spin here.
func (w *manifestWalk) visit(tmplName, prefix string, args map[string]string, path map[string]bool) {
	key := prefix
	if key == "" {
		key = tmplName
	}
	tmpl, ok := w.templates[tmplName]
	if !ok {
		w.unresolved = append(w.unresolved, key)
		return
	}
	if path[tmplName] {
		return
	}
	path[tmplName] = true
	defer delete(path, tmplName)

	tasks := sliceAt(mapAt(tmpl, "dag"), "tasks")
	for _, group := range sliceAt(tmpl, "steps") {
		g, _ := group.([]any)
		tasks = append(tasks, g...)
	}
	_, hasDag := tmpl["dag"]
	_, hasSteps := tmpl["steps"]
	if !hasDag && !hasSteps {
		w.defs[key] += definition(tmpl, "name")
		w.out[key] = w.leaf(tmpl, args)
		return
	}

	// A nested group's own settings belong to its step, its tasks to theirs. A steps
	// template orders by group, so each task also records the group it waits for.
	if prefix != "" {
		body := without(tmpl, "name", "steps")
		if hasDag {
			body["dag"] = without(mapAt(tmpl, "dag"), "tasks")
		}
		w.defs[key] += definition(body)
	}
	after := map[string]string{}
	var previous []string
	for _, group := range sliceAt(tmpl, "steps") {
		g, _ := group.([]any)
		names := []string{}
		for _, ti := range g {
			task, _ := ti.(map[string]any)
			name := strAt(task, "name")
			after[name] = strings.Join(previous, ",")
			names = append(names, name)
		}
		slices.Sort(names)
		previous = names
	}

	for _, ti := range tasks {
		task, _ := ti.(map[string]any)
		name := strAt(task, "name")
		if name == "" {
			continue
		}
		childPrefix := name
		if prefix != "" {
			childPrefix = prefix + "." + name
		}
		w.defs[childPrefix] += w.taskDefinition(task, path) + after[name]
		// A task argument may itself reference the parent's scope, so resolve it there.
		childArgs := paramMap(sliceAt(mapAt(task, "arguments"), "parameters"))
		for k, v := range childArgs {
			childArgs[k] = w.substitute(v, tmpl, args)
		}
		child := strAt(task, "template")
		if child == "" {
			// templateRef: the body is on the cluster, not in these bytes.
			w.unresolved = append(w.unresolved, childPrefix)
			continue
		}
		w.visit(child, childPrefix, childArgs, path)
	}
}

// taskDefinition renders a task as one comparison key, with what its exit handler
// and hooks run in place of the template names they give.
func (w *manifestWalk) taskDefinition(task map[string]any, path map[string]bool) string {
	runs := func(tmplName string) map[string]string {
		h := &manifestWalk{templates: w.templates, out: map[string]stepSpec{}, defs: map[string]string{}}
		h.visit(tmplName, "hook", nil, path)
		return h.defs
	}
	body := without(task, "name", "template")
	if name := strAt(task, "onExit"); name != "" {
		body["onExit"] = runs(name)
	}
	if hooks := mapAt(task, "hooks"); hooks != nil {
		resolved := map[string]any{}
		for event, v := range hooks {
			h, _ := v.(map[string]any)
			hook := without(h)
			if name := strAt(h, "template"); name != "" {
				hook["template"] = runs(name)
			}
			resolved[event] = hook
		}
		body["hooks"] = resolved
	}
	return definition(body)
}

// without is a shallow copy of m lacking keys.
func without(m map[string]any, keys ...string) map[string]any {
	out := maps.Clone(m)
	for _, k := range keys {
		delete(out, k)
	}
	return out
}

// definition renders m, lacking keys, as one comparison key. Unlike canonical it
// keeps list order, which matters in a command's arguments.
func definition(m map[string]any, keys ...string) string {
	// m came out of a YAML document, so it always encodes.
	b, _ := json.Marshal(without(m, keys...))
	return string(b)
}

// leaf reads the comparable fields off a container/script template, resolving
// every parameter reference it can so the image comes out as a tag.
func (w *manifestWalk) leaf(tmpl map[string]any, args map[string]string) stepSpec {
	s := stepSpec{
		ServiceAccount: strAt(tmpl, "serviceAccountName"),
		NodeSelector:   canonical(tmpl["nodeSelector"]),
		Tolerations:    canonical(tmpl["tolerations"]),
	}
	c := mapAt(tmpl, "container")
	if c == nil {
		c = mapAt(tmpl, "script")
	}
	if c == nil {
		return s
	}
	sub := func(v any) string { return w.substitute(scalar(v), tmpl, args) }
	res := mapAt(c, "resources")
	req, lim := mapAt(res, "requests"), mapAt(res, "limits")
	s.Image = sub(c["image"])
	s.ReqCPU, s.ReqMem = sub(req["cpu"]), sub(req["memory"])
	s.LimCPU, s.LimMem = sub(lim["cpu"]), sub(lim["memory"])
	return s
}

// paramRef matches the two parameter scopes an image or a quantity can come
// from. Anything else ({{tasks.*}}, {{item}}) is left as written, because it
// resolves per-node at run time and is not a property of the submitted bytes.
var paramRef = regexp.MustCompile(`\{\{\s*(inputs|workflow)\.parameters\.([A-Za-z0-9_.\-]+)\s*\}\}`)

// substitute fills parameter references from the calling task's arguments, the
// template's own input defaults, or the workflow arguments, in that order. An
// unresolvable reference is left verbatim: two runs that both fail to resolve it
// still compare equal, and neither is reported as a tag it never used.
func (w *manifestWalk) substitute(v string, tmpl map[string]any, args map[string]string) string {
	if !strings.Contains(v, "{{") {
		return v
	}
	return paramRef.ReplaceAllStringFunc(v, func(ref string) string {
		m := paramRef.FindStringSubmatch(ref)
		scope, name := m[1], m[2]
		if scope == "workflow" {
			if val, ok := w.wfParams[name]; ok {
				return val
			}
			return ref
		}
		if val, ok := args[name]; ok {
			return val
		}
		for _, p := range sliceAt(mapAt(tmpl, "inputs"), "parameters") {
			pm, _ := p.(map[string]any)
			if strAt(pm, "name") == name {
				if d, ok := pm["default"]; ok {
					return scalar(d)
				}
			}
		}
		return ref
	})
}

// paramMap turns an Argo parameter list into name -> value.
func paramMap(list []any) map[string]string {
	out := map[string]string{}
	for _, p := range list {
		pm, _ := p.(map[string]any)
		if n := strAt(pm, "name"); n != "" {
			out[n] = scalar(pm["value"])
		}
	}
	return out
}

// canonical renders a nodeSelector map or a tolerations list as one comparison
// key. Lists are sorted, so reordering tolerations is not reported as a change.
func canonical(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+canonical(t[k]))
		}
		return strings.Join(parts, ",")
	case []any:
		parts := make([]string, 0, len(t))
		for _, e := range t {
			parts = append(parts, canonical(e))
		}
		sort.Strings(parts)
		return strings.Join(parts, "; ")
	default:
		return scalar(v)
	}
}

// scalar renders a YAML scalar as the string it was written as. sigs.k8s.io/yaml
// routes through JSON, so an unquoted cpu: 1 arrives as a float64 and has to come
// back out as "1", not "1e+00".
func scalar(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprint(t)
	}
}

func mapAt(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

func sliceAt(m map[string]any, key string) []any {
	v, _ := m[key].([]any)
	return v
}

func strAt(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}
