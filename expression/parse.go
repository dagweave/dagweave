package expression

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/Knetic/govaluate"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/file"
	"github.com/expr-lang/expr/parser"
)

// ref is one variable an expression reads, at a byte span of the whole text.
type ref struct {
	path     string
	from, to int
}

// checkExpr parses a {{=...}} body, checks every name it reads against the
// scope, then type-checks it the way the controller compiles it.
func checkExpr(t *tag, scope Scope) *problem {
	body := t.body
	if strings.TrimSpace(body) == "" {
		return &problem{msg: "This expression is empty. Write something after {{=.", from: t.start, to: t.end}
	}
	tree, err := parser.Parse(body)
	if err != nil {
		p := parseProblem(body, err)
		p.from += t.bodyAt
		p.to += t.bodyAt
		return p
	}
	refs, calls := walk(tree.Node)
	for _, c := range calls {
		if msg := unknownCall(c.path); msg != "" {
			return &problem{msg: msg, from: t.bodyAt + runeToByte(body, c.from), to: t.bodyAt + runeToByte(body, c.to)}
		}
	}
	env := map[string]any{}
	for _, r := range refs {
		if msg := scope.why(r.path); msg != "" {
			return &problem{msg: msg, from: t.bodyAt + runeToByte(body, r.from), to: t.bodyAt + runeToByte(body, r.to), after: scope.later(r.path)}
		}
		env[r.path] = ""
		t.refs = append(t.refs, r)
	}
	prog, err := expr.Compile(body, expr.Env(funcMap(env, false)))
	if err != nil {
		p := compileProblem(body, err)
		p.from += t.bodyAt
		p.to += t.bodyAt
		return p
	}
	t.resultType = typeWord(prog.Node().Type())
	return nil
}

// walk collects the variables an expression reads and the functions it calls.
// A.b.c is one read, not three, and a name declared with let is not a read.
func walk(root ast.Node) (refs, calls []ref) {
	inner := map[ast.Node]bool{}
	declared := map[string]bool{}
	var all []ast.Node
	ast.Walk(&root, visitor(func(n ast.Node) {
		all = append(all, n)
		switch x := n.(type) {
		case *ast.MemberNode:
			if _, ok := memberPath(x); ok {
				inner[x.Node] = true
			}
		case *ast.CallNode:
			inner[x.Callee] = true
			if p, ok := calleePath(x.Callee); ok {
				loc := x.Callee.Location()
				calls = append(calls, ref{path: p, from: loc.From, to: loc.To})
			}
		case *ast.VariableDeclaratorNode:
			declared[x.Name] = true
		}
	}))
	for _, n := range all {
		if inner[n] {
			continue
		}
		var path string
		switch x := n.(type) {
		case *ast.IdentifierNode:
			path = x.Value
		case *ast.MemberNode:
			p, ok := memberPath(x)
			if !ok {
				continue
			}
			path = p
		default:
			continue
		}
		if declared[strings.SplitN(path, ".", 2)[0]] {
			continue
		}
		from := rootFrom(n)
		refs = append(refs, ref{path: path, from: from, to: max(n.Location().To, from+len([]rune(path)))})
	}
	return refs, calls
}

// rootFrom is where a.b.c starts, which is where a is.
func rootFrom(n ast.Node) int {
	for {
		m, ok := n.(*ast.MemberNode)
		if !ok {
			return n.Location().From
		}
		n = m.Node
	}
}

type visitor func(ast.Node)

func (v visitor) Visit(n *ast.Node) { v(*n) }

// memberPath is Argo's getMemberPath: a.b['c'] reads as a.b.c, anything computed does not.
func memberPath(n *ast.MemberNode) (string, bool) {
	var parts []string
	cur := n
	for {
		if cur.Optional {
			return "", false
		}
		prop, ok := cur.Property.(*ast.StringNode)
		if !ok {
			return "", false
		}
		parts = append([]string{prop.Value}, parts...)
		switch next := cur.Node.(type) {
		case *ast.IdentifierNode:
			return strings.Join(append([]string{next.Value}, parts...), "."), true
		case *ast.MemberNode:
			cur = next
		default:
			return "", false
		}
	}
}

func calleePath(n ast.Node) (string, bool) {
	switch x := n.(type) {
	case *ast.IdentifierNode:
		return x.Value, true
	case *ast.MemberNode:
		return memberPath(x)
	}
	return "", false
}

// unknownCall catches a function Argo does not offer, which expr-lang lets
// through when it sits on a map such as sprig.
func unknownCall(path string) string {
	if strings.HasPrefix(path, "sprig.") {
		if _, ok := sprigFuncs[strings.TrimPrefix(path, "sprig.")]; ok {
			return ""
		}
		return fmt.Sprintf("Argo has no function called %s.", path)
	}
	if _, ok := argoFuncs[path]; ok {
		return ""
	}
	return fmt.Sprintf("There's no function called %s.", path)
}

func typeWord(t reflect.Type) string {
	if t == nil {
		return "any"
	}
	switch t.Kind() {
	case reflect.Bool:
		return "bool"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	case reflect.String:
		return "text"
	}
	return "any"
}

// parseProblem words an expr-lang syntax error. The byte span is within src.
func parseProblem(src string, err error) *problem {
	var fe *file.Error
	from, to := 0, len(src)
	if errors.As(err, &fe) {
		from = runeToByte(src, fe.From)
		to = max(runeToByte(src, fe.To), from+1)
	}
	if msg, at := unclosed(src); msg != "" {
		return &problem{msg: msg, from: at, to: len(src)}
	}
	raw := err.Error()
	if fe != nil {
		raw = fe.Message
	}
	switch {
	case strings.Contains(raw, "unexpected token EOF"), strings.Contains(raw, "unexpected end"):
		return &problem{msg: "This ends too early. Something is missing at the end.", from: from, to: to}
	case strings.HasPrefix(raw, "unexpected token"):
		word := strings.TrimSpace(src[min(from, len(src)):min(to, len(src))])
		return &problem{msg: fmt.Sprintf("Dagweave didn't expect '%s' here.", word), from: from, to: to}
	}
	return &problem{msg: "Argo can't read this expression. Check the brackets and quotes.", from: from, to: to}
}

// compileProblem words a type or name error from expr.Compile.
func compileProblem(src string, err error) *problem {
	var fe *file.Error
	from, to := 0, len(src)
	msg := err.Error()
	if errors.As(err, &fe) {
		from = runeToByte(src, fe.From)
		to = max(runeToByte(src, fe.To), from+1)
		msg = fe.Message
	}
	switch {
	case strings.Contains(msg, "mismatched types"):
		return &problem{msg: "These two sides are different kinds of value, like text and a number. Use asInt() or string() to make them match.", from: from, to: to}
	case strings.HasPrefix(msg, "too many arguments"):
		return &problem{msg: "This function is given too many values.", from: from, to: to}
	case strings.HasPrefix(msg, "not enough arguments"):
		return &problem{msg: "This function needs more values.", from: from, to: to}
	case strings.HasPrefix(msg, "unknown name"):
		return &problem{msg: fmt.Sprintf("Argo doesn't know '%s'.", strings.TrimPrefix(msg, "unknown name ")), from: from, to: to}
	}
	return &problem{msg: "Argo can't use this expression: " + strings.TrimSuffix(msg, "."), from: from, to: to}
}

// unclosed finds a quote or bracket that is never closed, which expr-lang and
// govaluate both report as the text ending.
func unclosed(src string) (string, int) {
	var stack []int
	quote, quoteAt := byte(0), 0
	for i := 0; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote, quoteAt = c, i
		case '(', '[', '{':
			stack = append(stack, i)
		case ')', ']', '}':
			if len(stack) == 0 {
				return fmt.Sprintf("There's a closing '%c' with nothing to close.", c), i
			}
			open := src[stack[len(stack)-1]]
			if pair[open] != c {
				return fmt.Sprintf("This '%c' doesn't match the '%c' it closes.", c, open), i
			}
			stack = stack[:len(stack)-1]
		}
	}
	if quote != 0 {
		return "Missing closing quote.", quoteAt
	}
	if len(stack) > 0 {
		at := stack[len(stack)-1]
		return fmt.Sprintf("Missing closing bracket for this '%c'.", src[at]), at
	}
	return "", 0
}

var pair = map[byte]byte{'(': ')', '[': ']', '{': '}'}

// govaluateWhen parses a resolved `when` the way the controller's
// shouldExecute does: bare words become text, so foo == bar needs no quotes.
func govaluateWhen(resolved string) (*govaluate.EvaluableExpression, error) {
	e, err := govaluate.NewEvaluableExpression(resolved)
	if err != nil {
		return nil, err
	}
	tokens := e.Tokens()
	for i, tok := range tokens {
		if tok.Kind == govaluate.VARIABLE {
			tok.Kind = govaluate.STRING
			tokens[i] = tok
		}
	}
	return govaluate.NewEvaluableExpressionFromTokens(tokens)
}

// parseWhen checks the text govaluate will read once every tag is filled in.
func parseWhen(resolved string) *problem {
	if strings.TrimSpace(resolved) == "" {
		return nil
	}
	if _, err := govaluateWhen(resolved); err != nil {
		return whenProblem(resolved, err)
	}
	return nil
}

// whenProblem words a govaluate error. Its errors carry no position, so the span is the whole field.
func whenProblem(resolved string, err error) *problem {
	all := &problem{from: 0, to: len(resolved)}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Unclosed string"):
		all.msg = "Missing closing quote."
	case strings.Contains(msg, "Unbalanced parenthesis"):
		all.msg = "The brackets don't balance. Check each ( has a )."
	case strings.Contains(msg, "Unexpected end"):
		all.msg = "This ends too early. Something is missing at the end."
	case strings.Contains(msg, "Cannot transition token"):
		all.msg = `Two words sit next to each other with nothing between them. Put text with spaces in quotes, like "hello world".`
	case strings.Contains(msg, "Invalid token"):
		all.msg = `Argo can't read part of this. Try putting the value in quotes (").`
	case strings.Contains(msg, "error parsing regexp"):
		all.msg = "The pattern after =~ isn't a valid regular expression."
	default:
		all.msg = "Argo can't read this condition. Check the quotes and brackets."
	}
	return all
}

func jsonList(s string) ([]any, error) {
	var out []any
	err := json.Unmarshal([]byte(s), &out)
	return out, err
}
