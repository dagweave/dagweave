package expression

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/expr-lang/expr"
)

// Limits on a Try it request. The run is also cut off after previewTimeout.
const (
	MaxSampleValues = 100
	MaxSampleValue  = 16 << 10
	maxResultBytes  = 4096
	previewTimeout  = time.Second
)

// Result is what an expression gave for the sample values.
type Result struct {
	Value string `json:"value"`
	// Type is the result's kind in words: "true or false", "number", "text" or "list of 3".
	Type string `json:"type"`
	// Resolved is the text Argo reads once every {{...}} is filled in.
	Resolved string `json:"resolved,omitempty"`
}

// Evaluate runs text against sample, a value for each name it reads keyed the
// way the expression writes it (tasks.fetch.outputs.result). For Depends the
// keys are step names and the values their results, such as Succeeded.
func Evaluate(kind Kind, text string, scope Scope, sample map[string]string) (*Result, *Problem) {
	if len(sample) > MaxSampleValues {
		return nil, &Problem{Message: fmt.Sprintf("Try it takes at most %d sample values.", MaxSampleValues)}
	}
	for k, v := range sample {
		if len(v) > MaxSampleValue {
			return nil, &Problem{Message: fmt.Sprintf("The sample value for %s is too long to try. Keep it under 16 KB.", k)}
		}
	}
	p, tags := check(kind, text, scope)
	if p != nil {
		return nil, p.in(text)
	}
	type answer struct {
		r *Result
		p *problem
	}
	done := make(chan answer, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- answer{p: &problem{msg: fmt.Sprintf("Argo would stop here: %v", v), to: len(text)}}
			}
		}()
		var a answer
		if kind == Depends {
			a.r, a.p = evalDepends(text, scope, sample)
		} else {
			a.r, a.p = evalTemplate(kind, text, tags, sample)
		}
		done <- a
	}()
	select {
	case a := <-done:
		if a.r != nil {
			a.r.Value = clip(a.r.Value)
			a.r.Resolved = clip(a.r.Resolved)
		}
		return a.r, a.p.in(text)
	case <-time.After(previewTimeout):
		return nil, &Problem{Message: "This took too long to work out, so Dagweave stopped it.", To: utf16Len(text)}
	}
}

func clip(s string) string {
	if len(s) <= maxResultBytes {
		return s
	}
	cut := maxResultBytes
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

func evalTemplate(kind Kind, text string, tags []tag, sample map[string]string) (*Result, *problem) {
	var b strings.Builder
	at := 0
	for _, t := range tags {
		b.WriteString(text[at:t.start])
		at = t.end
		for _, r := range t.refs {
			if _, ok := sampleFor(r.path, sample); !ok {
				return nil, &problem{msg: fmt.Sprintf("Give %s a sample value to try this.", r.path), from: t.start, to: t.end}
			}
		}
		if !t.expr {
			v, _ := sampleFor(t.refs[0].path, sample)
			b.WriteString(v)
			continue
		}
		v, p := runExpr(t, sample)
		if p != nil {
			return nil, p
		}
		b.WriteString(v)
	}
	b.WriteString(text[at:])
	resolved := b.String()
	if kind == List {
		list, err := jsonList(resolved)
		if err != nil {
			return nil, &problem{msg: "This doesn't give a JSON list, so Argo can't repeat over it.", to: len(text)}
		}
		out, _ := json.Marshal(list)
		return &Result{Value: string(out), Type: fmt.Sprintf("list of %d", len(list)), Resolved: resolved}, nil
	}
	if kind == Value {
		return &Result{Value: resolved, Type: "text", Resolved: resolved}, nil
	}
	if strings.TrimSpace(resolved) == "" {
		return &Result{Value: "true", Type: "true or false", Resolved: resolved}, nil
	}
	e, err := govaluateWhen(resolved)
	if err != nil {
		p := whenProblem(resolved, err)
		p.msg = "Once the values are filled in, " + lowerFirst(p.msg)
		p.from, p.to = 0, len(text)
		return nil, p
	}
	v, err := e.Evaluate(nil)
	if err != nil {
		msg := "Argo couldn't work this out, so the step would fail."
		if strings.Contains(err.Error(), "comparator") {
			msg = "One side of a comparison isn't a number, so Argo can't use it with > or <. Check the value, or use {{=asInt(...)}}."
		}
		return nil, &problem{msg: msg, to: len(text)}
	}
	ok, isBool := v.(bool)
	if !isBool {
		return nil, &problem{msg: fmt.Sprintf("This gives %v, not true or false, so Argo would stop the step.", v), to: len(text)}
	}
	return &Result{Value: strconv.FormatBool(ok), Type: "true or false", Resolved: resolved}, nil
}

// sampleFor finds a name's sample value. item.x may also come out of a JSON item,
// the way Argo fills item.x from a map item.
func sampleFor(path string, sample map[string]string) (string, bool) {
	if v, ok := sample[path]; ok {
		return v, true
	}
	key, ok := strings.CutPrefix(path, "item.")
	if !ok {
		return "", false
	}
	var fields map[string]any
	if json.Unmarshal([]byte(sample["item"]), &fields) != nil {
		return "", false
	}
	v, ok := fields[key]
	if !ok {
		return "", false
	}
	if s, isText := v.(string); isText {
		return s, true
	}
	raw, _ := json.Marshal(v)
	return string(raw), true
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// runExpr evaluates one {{=...}} the way the controller's expressionReplace
// does, and writes the result the way it does too.
func runExpr(t tag, sample map[string]string) (string, *problem) {
	span := &problem{from: t.start, to: t.end}
	vars := map[string]any{}
	for _, r := range t.refs {
		vars[r.path], _ = sampleFor(r.path, sample)
	}
	if item, ok := sample["item"]; ok {
		var fields map[string]any
		if json.Unmarshal([]byte(item), &fields) == nil {
			for k, v := range fields {
				if s, ok := v.(string); ok {
					vars["item."+k] = s
				} else {
					raw, _ := json.Marshal(v)
					vars["item."+k] = string(raw)
				}
			}
		}
	}
	env := funcMap(vars, true)
	prog, err := expr.Compile(t.body, expr.Env(env), expr.DisableBuiltin("repeat"))
	if err != nil {
		p := compileProblem(t.body, err)
		p.from, p.to = t.start, t.end
		return "", p
	}
	out, err := expr.Run(prog, env)
	if err != nil {
		switch {
		case errors.Is(err, errTooBig):
			span.msg = "That's bigger than Try it will build on our server (4 MB in one run). Argo has no such limit and will run it."
		case errors.Is(err, errTooSlow):
			span.msg = fmt.Sprintf("Try it runs at most %d of the slow crypto functions (bcrypt, genCA and the like) in one go. Argo has no such limit.", maxSlowCalls)
		case errors.Is(err, errBusy):
			span.msg = "Try it is busy running slow crypto functions for other people. Try again in a moment."
		case errors.Is(err, errNoLookup):
			span.msg = "Try it doesn't look up hostnames, because our server's DNS isn't your cluster's. Argo will look it up in the cluster when the step runs."
		default:
			span.msg = "Argo would stop here: " + runMessage(err)
		}
		return "", span
	}
	if out == nil {
		span.msg = "This gives nothing (nil), so Argo would stop the step. Check the names it reads have values."
		return "", span
	}
	raw, err := json.Marshal(out)
	if err != nil {
		span.msg = "Argo can't turn this result into text."
		return "", span
	}
	if len(raw) > 1 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		var s string
		_ = json.Unmarshal(raw, &s)
		return s, nil
	}
	q := strconv.Quote(string(raw))
	return q[1 : len(q)-1], nil
}

// runMessage keeps expr-lang's first line, which names what failed, and drops its source snippet.
func runMessage(err error) string {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	msg = strings.TrimSpace(msg)
	if i := strings.LastIndex(msg, " ("); i > 0 && strings.HasSuffix(msg, ")") {
		msg = msg[:i]
	}
	return msg
}

var phases = []string{"Succeeded", "Failed", "Errored", "Skipped", "Omitted", "Daemoned"}

func evalDepends(text string, scope Scope, sample map[string]string) (*Result, *problem) {
	if strings.TrimSpace(text) == "" {
		return &Result{Value: "true", Type: "true or false"}, nil
	}
	for _, w := range scope.Wired {
		if !slices.Contains(phases, sample[w]) {
			return nil, &problem{msg: fmt.Sprintf("Choose how '%s' ended to try this.", w), to: len(text)}
		}
	}
	logic, env := expandDepends(text, sample)
	out, err := expr.Eval(logic, env)
	if err != nil {
		return nil, &problem{msg: "Argo couldn't work this out: " + runMessage(err), to: len(text)}
	}
	ok, isBool := out.(bool)
	if !isBool {
		return nil, &problem{msg: "This doesn't give true or false.", to: len(text)}
	}
	return &Result{Value: strconv.FormatBool(ok), Type: "true or false", Resolved: logic}, nil
}
