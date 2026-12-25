package expression

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/argoproj/argo-workflows/v4/workflow/common"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/parser"
)

// Argo's own patterns for a name and a name.Result (workflow/common/ancestry.go).
var (
	dependsName   = regexp.MustCompile(`([a-zA-Z0-9][-a-zA-Z0-9]*?\.[A-Z][a-zA-Z]+)|([a-zA-Z0-9][-a-zA-Z0-9]*)`)
	lowerResult   = regexp.MustCompile(`[a-zA-Z0-9][-a-zA-Z0-9]*\.[a-z][a-zA-Z]*`)
	resultWords   = []string{"Succeeded", "Failed", "Errored", "Skipped", "Omitted", "Daemoned", "AnySucceeded", "AllFailed"}
	resultWordsIn = strings.Join(resultWords[:len(resultWords)-1], ", ") + " or " + resultWords[len(resultWords)-1]
)

// taskResults mirrors the controller's TaskResults, the fields depends reads.
type taskResults struct {
	Succeeded, Failed, Errored, Skipped, Omitted, Daemoned, AnySucceeded, AllFailed bool
}

type dependsRef struct {
	name, result string
	from, to     int
}

func dependsNames(text string) []dependsRef {
	var out []dependsRef
	for _, m := range dependsName.FindAllStringSubmatchIndex(text, -1) {
		d := dependsRef{from: m[0], to: m[1]}
		name := text[m[0]:m[1]]
		if i := strings.IndexByte(name, '.'); i >= 0 {
			d.name, d.result = name[:i], name[i+1:]
		} else {
			d.name = name
		}
		out = append(out, d)
	}
	return out
}

func checkDepends(text string, scope Scope) *problem {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if msg, at := unclosed(text); msg != "" {
		return &problem{msg: msg, from: at, to: at + 1}
	}
	if m := lowerResult.FindStringIndex(text); m != nil {
		return &problem{msg: "A step's result starts with a capital letter, like fetch.Succeeded.", from: m[0], to: m[1]}
	}
	names := dependsNames(text)
	seen := map[string]bool{}
	for _, d := range names {
		if d.result != "" && !slices.Contains(resultWords, d.result) {
			return &problem{msg: fmt.Sprintf("'%s' isn't a result a step can have. Use %s.", d.result, resultWordsIn), from: d.from, to: d.to}
		}
		if !slices.Contains(scope.Wired, d.name) {
			exists := slices.Contains(scope.Later, d.name) || slices.ContainsFunc(scope.Steps, func(s Step) bool { return s.Name == d.name })
			if exists {
				return &problem{msg: fmt.Sprintf("The step '%s' isn't connected to this one. Draw a line from it on the canvas first.", d.name), from: d.from, to: d.to, after: d.name}
			}
			return &problem{msg: fmt.Sprintf("There's no step called '%s' connected to this one.%s", d.name, oneOf(" Connected steps: ", scope.Wired)), from: d.from, to: d.to}
		}
		seen[d.name] = true
	}
	for _, w := range scope.Wired {
		if !seen[w] {
			return &problem{msg: fmt.Sprintf("This step is connected to '%s', but the condition doesn't mention it. Add it, or remove the line.", w), from: 0, to: len(text)}
		}
	}
	// Argo swaps - for _ before expr-lang reads it; the swap keeps every offset.
	if _, err := parser.Parse(strings.ReplaceAll(text, "-", "_")); err != nil {
		return parseProblem(text, err)
	}
	logic, env := expandDepends(text, nil)
	if _, err := expr.Compile(logic, expr.Env(env), expr.AsBool()); err != nil {
		return &problem{msg: "Argo can't read this condition. Join steps with && or ||, like fetch.Succeeded && build.", from: 0, to: len(text)}
	}
	return nil
}

// fakeDAG answers the one question Argo's expansion asks: what a named step is.
type fakeDAG struct{}

func (fakeDAG) GetTask(context.Context, string) *wfv1.DAGTask           { return &wfv1.DAGTask{} }
func (fakeDAG) GetTaskDependencies(context.Context, string) []string    { return nil }
func (fakeDAG) GetTaskFinishedAtTime(context.Context, string) time.Time { return time.Time{} }

// expandDepends is the logic the controller evaluates: a bare name becomes
// (name.Succeeded || name.Skipped || name.Daemoned) and dashes become
// underscores. phases, when given, fills in each step's outcome.
func expandDepends(text string, phases map[string]string) (string, map[string]taskResults) {
	_, logic := common.GetTaskDependencies(context.Background(), &wfv1.DAGTask{Depends: text}, fakeDAG{})
	env := map[string]taskResults{}
	for _, d := range dependsNames(text) {
		p := phases[d.name]
		env[strings.ReplaceAll(d.name, "-", "_")] = taskResults{
			Succeeded: p == "Succeeded", Failed: p == "Failed", Errored: p == "Errored",
			Skipped: p == "Skipped", Omitted: p == "Omitted", Daemoned: p == "Daemoned",
			AnySucceeded: p == "Succeeded", AllFailed: p == "Failed",
		}
	}
	return strings.ReplaceAll(logic, "-", "_"), env
}
