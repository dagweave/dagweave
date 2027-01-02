// Argo writes orchestration two ways: steps:, an ordered list of groups that run
// one after another with the entries inside a group in parallel, and dag:, with
// per-task dependencies. The canvas models both as one task graph, so emitting is
// a conversion back. steps->dag (decompiler.stepsToTasks) is always faithful;
// dag->steps is not, because a step can only wait on the whole group before it,
// and `depends` result conditions have no steps form at all. tasksToSteps
// therefore recovers the grouping only when the dependencies are a clean series
// of layers, leaving the caller to emit a dag for anything else.

package compiler

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/ir"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// The inverse of decompiler.stepScopeToken, allowing Argo's optional inner space.
var taskScopeToken = regexp.MustCompile(`\{\{(\s*)tasks\.`)

// rewriteTaskScope puts {{tasks.NAME...}} references back into the steps scope.
func rewriteTaskScope(s string) string {
	return rewriteExprTags(taskScopeToken.ReplaceAllString(s, "{{${1}steps."))
}

// declareReadFiles takes noFiles off every step whose files are read where no edge
// shows it: in the enclosing template (its shell or outputs), or another step's
// arguments or hooks. An expression can spell that read many ways, so any string that
// mentions artifacts counts for each step it names. At worst a step keeps files it could drop.
func declareReadFiles(nodes []ir.Node, enclosing json.RawMessage) []ir.Node {
	read := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			words := strings.FieldsFunc(x, func(r rune) bool {
				return r != '-' && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
			})
			if slices.Contains(words, "artifacts") {
				for _, w := range words {
					read[w] = true
				}
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	find := func(raw []byte) {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			walk(v)
		}
	}
	find(enclosing)
	for _, n := range nodes {
		find(n.Arguments)
		find(n.Hooks)
	}
	if len(read) == 0 {
		return nodes
	}
	names := taskNameMap(nodes)
	out := slices.Clone(nodes)
	for i, n := range out {
		if (n.TypeID != "run-script" && n.TypeID != "run-container") || !read[names[n.ID]] {
			continue
		}
		var config map[string]json.RawMessage
		if json.Unmarshal(n.Config, &config) != nil || config["noFiles"] == nil {
			continue
		}
		delete(config, "noFiles")
		if b, err := json.Marshal(config); err == nil {
			out[i].Config = b
		}
	}
	return out
}

// rewriteExprTags rescopes each {{=...}} body. A regex cannot, because tasks.
// can sit inside a quoted string. Argo ends a tag at the first }}, and so does this.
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

// rewriteExprScope renames the tasks identifier to steps wherever expr-lang
// reads it as one: tasks.x, tasks['x'] and tasks["x"] all start with it. Both
// words are five letters, so every other offset stays put. Text that won't
// parse, or that declares its own tasks with let, is left as it is.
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
			if x.Value == "tasks" {
				at = append(at, x.Location().From)
			}
		case *ast.VariableDeclaratorNode:
			shadowed = shadowed || x.Name == "tasks"
		}
	}))
	if shadowed || len(at) == 0 {
		return expr
	}
	runes := []rune(expr)
	for _, i := range at {
		if i >= 0 && i+5 <= len(runes) && string(runes[i:i+5]) == "tasks" {
			copy(runes[i:], []rune("steps"))
		}
	}
	return string(runes)
}

type exprVisitor func(ast.Node)

func (v exprVisitor) Visit(n *ast.Node) { v(*n) }

// rescopeJSON rescopes every string in a JSON value, since an escaped quote
// would stop expr-lang parsing the raw bytes. It re-encodes only when something changed.
func rescopeJSON(raw []byte) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return []byte(rewriteTaskScope(string(raw)))
	}
	changed := false
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			out := rewriteTaskScope(x)
			changed = changed || out != x
			return out
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case map[string]any:
			for k := range x {
				x[k] = walk(x[k])
			}
		}
		return v
	}
	v = walk(v)
	if !changed {
		return raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// tasksToSteps regroups tasks into step groups, false if that would change meaning.
func tasksToSteps(tasks []wfv1.DAGTask) ([]wfv1.ParallelSteps, bool) {
	if len(tasks) == 0 {
		return nil, false
	}
	var groups []wfv1.ParallelSteps
	done, prev, cur := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var curSteps []wfv1.WorkflowStep
	for _, t := range tasks {
		deps, ok := taskDeps(t)
		if !ok {
			return nil, false
		}
		switch {
		// Waits on the whole group before this one, plus any already finished.
		case covers(deps, prev) && subset(deps, done):
		// Waits on the group being filled too, so that group closes here.
		case len(cur) > 0 && covers(deps, cur) && subset(deps, union(done, cur)):
			groups = append(groups, wfv1.ParallelSteps{Steps: curSteps})
			done, prev, cur, curSteps = union(done, cur), cur, map[string]bool{}, nil
		default:
			return nil, false
		}
		curSteps = append(curSteps, stepFromTask(t))
		cur[t.Name] = true
	}
	return append(groups, wfv1.ParallelSteps{Steps: curSteps}), true
}

// taskDeps collects dependency names, refusing a `depends` richer than a conjunction.
func taskDeps(t wfv1.DAGTask) (map[string]bool, bool) {
	out := make(map[string]bool, len(t.Dependencies))
	for _, d := range t.Dependencies {
		out[d] = true
	}
	if t.Depends == "" {
		return out, true
	}
	for _, part := range strings.Split(t.Depends, "&&") {
		name := strings.TrimSpace(part)
		if name == "" || strings.ContainsAny(name, ".|!()") {
			return nil, false
		}
		out[name] = true
	}
	return out, true
}

// covers reports whether every name in layer is among deps.
func covers(deps, layer map[string]bool) bool {
	for k := range layer {
		if !deps[k] {
			return false
		}
	}
	return true
}

// subset reports whether every dependency has already run by then.
func subset(deps, finished map[string]bool) bool {
	for k := range deps {
		if !finished[k] {
			return false
		}
	}
	return true
}

func union(a, b map[string]bool) map[string]bool {
	out := make(map[string]bool, len(a)+len(b))
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// stepFromTask copies a task back onto a step, minus the dependencies the grouping carries.
func stepFromTask(t wfv1.DAGTask) wfv1.WorkflowStep {
	c := t.DeepCopy()
	s := wfv1.WorkflowStep{
		Name:         c.Name,
		Template:     c.Template,
		Inline:       c.Inline,
		Arguments:    c.Arguments,
		TemplateRef:  c.TemplateRef,
		WithItems:    c.WithItems,
		WithParam:    c.WithParam,
		WithSequence: c.WithSequence,
		When:         c.When,
		ContinueOn:   c.ContinueOn,
		OnExit:       c.OnExit,
		Hooks:        c.Hooks,
	}
	rescopeStepFromTask(&s)
	return s
}

// The mirror of decompiler.rescopeTaskFromStep; an Inline sub-template is left alone.
func rescopeStepFromTask(s *wfv1.WorkflowStep) {
	s.When = rewriteTaskScope(s.When)
	s.WithParam = rewriteTaskScope(s.WithParam)
	for i := range s.WithItems {
		s.WithItems[i].Value = json.RawMessage(rescopeJSON(s.WithItems[i].Value))
	}
	if q := s.WithSequence; q != nil {
		q.Format = rewriteTaskScope(q.Format)
		rescopeIntOrString(q.Count)
		rescopeIntOrString(q.Start)
		rescopeIntOrString(q.End)
	}
	for i := range s.Arguments.Parameters {
		p := &s.Arguments.Parameters[i]
		p.Value = rescopeAnyString(p.Value)
		p.Default = rescopeAnyString(p.Default)
		if p.ValueFrom != nil {
			// A bare expression, with no braces round it.
			p.ValueFrom.Expression = rewriteExprScope(p.ValueFrom.Expression)
			p.ValueFrom.Parameter = rewriteTaskScope(p.ValueFrom.Parameter)
			p.ValueFrom.Default = rescopeAnyString(p.ValueFrom.Default)
		}
	}
	for i := range s.Arguments.Artifacts {
		a := &s.Arguments.Artifacts[i]
		a.From = rewriteTaskScope(a.From)
		a.FromExpression = rewriteExprScope(a.FromExpression)
		a.SubPath = rewriteTaskScope(a.SubPath)
	}
}

func rescopeAnyString(v *wfv1.AnyString) *wfv1.AnyString {
	if v == nil {
		return nil
	}
	out := wfv1.AnyString(rewriteTaskScope(string(*v)))
	return &out
}

// Integer bounds have nothing to re-scope; only a string one can hold a token.
func rescopeIntOrString(v *intstr.IntOrString) {
	if v == nil || v.Type != intstr.String {
		return
	}
	v.StrVal = rewriteTaskScope(v.StrVal)
}
