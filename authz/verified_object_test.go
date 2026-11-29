package authz_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// VerifiedObject is the one way to set Object.verified, and it is exported only
// because Go gives a package no way to set another package's unexported field. That
// makes it a rubber stamp for anyone who calls it, so who calls it is the control.
// The rule: only the store package, and only from the functions that have just done
// the owner-scoped read. A mint anywhere else recreates the hole one layer up,
// which is the gap this closes.
//
// It reads the tree rather than driving anything, because the defect is a call that
// should not be there and not a wrong answer to some particular request.
func TestVerifiedObjectHasOneCaller(t *testing.T) {
	root := repoRoot(t)
	// Where a mint is legitimate: the reads themselves, and this test's own package.
	allowed := map[string]bool{
		"store/owned.go":                true,
		"authz/authz.go":                true,
		"authz/verified_object_test.go": true,
	}

	var found []string
	walkGo(t, root, func(rel string, f *ast.File, fset *token.FileSet) {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := fun.X.(*ast.Ident); ok && pkg.Name == "authz" {
					name = fun.Sel.Name
				}
			case *ast.Ident:
				if f.Name.Name == "authz" {
					name = fun.Name
				}
			}
			if name == "VerifiedObject" && !allowed[rel] {
				found = append(found, rel+":"+fset.Position(call.Pos()).String()[len(fset.Position(call.Pos()).Filename)+1:])
			}
			return true
		})
	})

	if len(found) > 0 {
		t.Fatalf("authz.VerifiedObject is called outside the owner-scoped reads:\n  %s\n\n"+
			"Each of these hands authorize an id on its own say-so, which is the decoration the\n"+
			"verified field replaced. Mint it from the read that proves the id is the caller's,\n"+
			"in store/owned.go, or add the file here with a reason.",
			strings.Join(found, "\n  "))
	}

	// A rule that matched nothing would pass for ever. Prove the walk reaches the mint.
	if !sawMintInStore(t, root) {
		t.Fatal("the walk found no mint in store/owned.go, so it is looking in the wrong place and a clean run here means nothing")
	}
}

func sawMintInStore(t *testing.T, root string) bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "store", "owned.go"))
	if err != nil {
		t.Fatalf("read store/owned.go: %v", err)
	}
	return strings.Contains(string(b), "authz.VerifiedObject(")
}

// repoRoot is the directory holding go.mod, found by walking up from this package.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's working directory")
		}
		dir = parent
	}
}

// walkGo visits every non-generated Go file in the module, skipping worktrees,
// which would count the same site twice.
func walkGo(t *testing.T, root string, visit func(rel string, f *ast.File, fset *token.FileSet)) {
	t.Helper()
	fset := token.NewFileSet()
	skip := map[string]bool{".git": true, ".claude": true, "node_modules": true, "gen": true, "web": true, "result": true}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if skip[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		visit(filepath.ToSlash(rel), f, fset)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}
