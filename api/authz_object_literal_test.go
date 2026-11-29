package api

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// authorize denies an id no owner-scoped read returned, but a denial is a runtime answer: the
// route ships, 403s in production, and the next reader of the handler sees a gate that looks
// fine. This test catches the same mistake at commit time. repo is the exception because
// ownerResolver.OwnerTeam really does resolve a repo id, through the claimed installations.
func TestNoRawObjectIDReachesAuthorize(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}

	var bad []string
	checked := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", path, perr)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "authorize" && sel.Sel.Name != "requireFeature") {
				return true
			}
			if len(call.Args) < 3 {
				return true
			}
			checked++
			lit, ok := call.Args[2].(*ast.CompositeLit)
			if !ok {
				return true // a variable, so a mint produced it
			}
			id, typ := "", ""
			for _, e := range lit.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				k, _ := kv.Key.(*ast.Ident)
				if k == nil {
					continue
				}
				var b strings.Builder
				_ = printer.Fprint(&b, fset, kv.Value)
				switch k.Name {
				case "ID":
					id = b.String()
				case "Type":
					typ = strings.Trim(b.String(), `"`)
				}
			}
			if id != "" && typ != "repo" {
				bad = append(bad, fset.Position(call.Pos()).String()+": "+typ+" id "+id)
			}
			return true
		})
	}

	// A rule that found no call sites would pass for ever.
	if checked < 40 {
		t.Fatalf("only %d authorize call sites parsed, want at least 40: the walk stopped seeing them and a clean run here means nothing", checked)
	}
	if len(bad) > 0 {
		t.Fatalf("an object id reaches authorize without an owner-scoped read behind it:\n  %s\n\n"+
			"authorize will refuse each of these at runtime. Build the object from the read that\n"+
			"proves the id is the caller's (store.OwnedWorkflow, store.OwnedRun and the rest)\n"+
			"and pass what it returns.", strings.Join(bad, "\n  "))
	}
}
