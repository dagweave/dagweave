// ensureTemplatesInstalled applies WorkflowTemplates to the (argo instance,
// namespace) its caller hands it, and checks nothing about that target itself. The
// two callers it has both sit downstream of a dispatch gate, so it is covered; a
// third one that forgot would install objects into a namespace nobody granted.
// Package api is one package, so a distinct authorised-target type would be a
// struct literal away from being bypassed. This test pins the caller set
// instead: adding a caller means editing the test, which says what to check first.
package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// The two gated funnels. dispatchToCluster is gated upstream, at dispatchRun
// and checkRanked; dispatchCronDeploy calls authorizeDispatch itself.
var gatedTemplateInstallers = []string{"dispatchCronDeploy", "dispatchToCluster"}

// TestTemplateInstallCallersAreTheGatedFunnels reads the package off disk, because
// the question is which functions exist, not what any of them return.
func TestTemplateInstallCallersAreTheGatedFunnels(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	var callers []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// A call inside a closure is reported against the function holding it.
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if ok && sel.Sel.Name == "ensureTemplatesInstalled" && !slices.Contains(callers, fn.Name.Name) {
					callers = append(callers, fn.Name.Name)
				}
				return true
			})
		}
	}
	slices.Sort(callers)
	if !slices.Equal(callers, gatedTemplateInstallers) {
		t.Fatalf("ensureTemplatesInstalled is called from %v, and the gated set is %v.\n"+
			"A new caller must reach a target somebody may dispatch to: call authorizeDispatch, or sit "+
			"downstream of a funnel that does, then add it here. A caller that went away belongs out of "+
			"this list, deliberately, in the same commit.", callers, gatedTemplateInstallers)
	}
}
