package expression

import (
	"sort"
	"strings"

	sprig "github.com/Masterminds/sprig/v3"
	"github.com/argoproj/argo-workflows/v4/util/expr/env"
	"github.com/expr-lang/expr/builtin"
)

// Word is one thing the builder can offer while somebody types.
type Word struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
	// Signature is how to call a function, in plain words rather than Go types.
	Signature string `json:"signature,omitempty"`
	// Example is a short expression using the function, true whenever it runs.
	Example string `json:"example,omitempty"`
	// Where says which fields can call this function.
	Where string `json:"where,omitempty"`
}

// funcInfo holds what the vocabulary knows about one function, before Words() turns it into a Word.
type funcInfo struct {
	Detail    string
	Signature string
	Example   string
}

// funcWhere is where a Sprig, Argo or expr-lang function runs. depends has no function map at all.
const funcWhere = "Inside {{=...}}, in any field that takes a {{...}} tag. Not in depends, and not in a plain {{...}} tag."

// globals are the workflow values a step's fields can read at any point in a
// run. TestGlobalsAreArgos holds each name to Argo's own variable catalogue.
var globals = []Word{
	{Name: "workflow.name", Detail: "The name of this run"},
	{Name: "workflow.namespace", Detail: "The namespace the run is in"},
	{Name: "workflow.uid", Detail: "The run's unique ID"},
	{Name: "workflow.serviceAccountName", Detail: "The service account the run uses"},
	{Name: "workflow.creationTimestamp", Detail: "When the run was created, as RFC 3339 text"},
	{Name: "workflow.mainEntrypoint", Detail: "The template the run starts from"},
	{Name: "workflow.priority", Detail: "The run's priority, when one is set"},
	{Name: "workflow.scheduledTime", Detail: "When a scheduled run was due to start"},
	{Name: "workflow.parameters.json", Detail: "Every workflow parameter, as JSON"},
	{Name: "workflow.labels.json", Detail: "Every label on the run, as JSON"},
	{Name: "workflow.annotations.json", Detail: "Every annotation on the run, as JSON"},
}

// isGlobal also accepts the per-name label and annotation reads Argo resolves.
func isGlobal(name string) bool {
	for _, g := range globals {
		if g.Name == name {
			return true
		}
	}
	for _, p := range []string{"workflow.labels.", "workflow.annotations.", "workflow.creationTimestamp."} {
		if strings.HasPrefix(name, p) && len(name) > len(p) {
			return true
		}
	}
	return false
}

// argoFuncs are the functions Argo adds to expr-lang, beside sprig.
var argoFuncs = map[string]funcInfo{
	"asInt": {
		Detail:    "Turns text into a whole number",
		Signature: "asInt(text) number",
		Example:   "asInt('42') == 42",
	},
	"asFloat": {
		Detail:    "Turns text into a number with decimals",
		Signature: "asFloat(text) number",
		Example:   "asFloat('4.2') == 4.2",
	},
	"jsonpath": {
		Detail:    "Reads a value out of JSON text",
		Signature: "jsonpath(text, path) any",
		Example:   "jsonpath('{\"region\":\"eu\"}', '$.region') == 'eu'",
	},
	"toJson": {
		Detail:    "Turns a value into JSON text",
		Signature: "toJson(value) text",
		Example:   "toJson(asInt('1')) == '1'",
	},
}

// sprigFuncs is the sprig map Argo hands its expressions, less env, expandenv and getHostByName.
var sprigFuncs = func() map[string]any {
	m := sprig.GenericFuncMap()
	delete(m, "env")
	delete(m, "expandenv")
	delete(m, "getHostByName") // removed from Argo expressions in v4.1.8
	return m
}()

// funcMap builds the environment an expression runs in, exactly as the
// controller does, from dotted names to values.
func funcMap(vars map[string]any, preview bool) map[string]any {
	m := env.GetFuncMap(vars)
	if preview {
		m["sprig"], m["repeat"] = previewEnv()
	}
	return m
}

// Vocabulary is what autocomplete offers beyond the step's own scope.
type Vocabulary struct {
	Globals   []Word `json:"globals"`
	Functions []Word `json:"functions"`
}

// word turns one function's info into the Word Words() offers.
func word(name string, e funcInfo) Word {
	return Word{Name: name, Detail: e.Detail, Signature: e.Signature, Example: e.Example, Where: funcWhere}
}

// Words lists the globals and every function an expression can call.
func Words() Vocabulary {
	v := Vocabulary{Globals: globals}
	for name, e := range argoFuncs {
		v.Functions = append(v.Functions, word(name, e))
	}
	for _, b := range builtin.Builtins {
		if strings.HasPrefix(b.Name, "$") {
			continue
		}
		v.Functions = append(v.Functions, word(b.Name, builtinWords[b.Name]))
	}
	for name := range sprigFuncs {
		v.Functions = append(v.Functions, word("sprig."+name, sprigWords[name]))
	}
	sort.Slice(v.Functions, func(i, j int) bool { return v.Functions[i].Name < v.Functions[j].Name })
	return v
}
