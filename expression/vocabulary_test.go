package expression

import (
	"strings"
	"testing"

	"github.com/expr-lang/expr/builtin"
)

// exemptFromRunning are examples that can never run to a clean result: Try
// it refuses getHostByName (see preview.go), fail's whole job is
// to return an error (which TestVocabularyExamplesRun checks separately),
// and derivePassword needs a Go uint32 that no expr-lang or Sprig function
// can produce, so Argo itself can't call it from an expression either.
var exemptFromRunning = map[string]bool{
	"sprig.getHostByName":  true,
	"sprig.fail":           true,
	"sprig.derivePassword": true,
}

// checkEntry fails if a function's vocabulary entry is missing a meaning,
// signature or example.
func checkEntry(t *testing.T, name string, e funcInfo) {
	t.Helper()
	if e.Detail == "" {
		t.Errorf("%s has no meaning", name)
	}
	if e.Signature == "" {
		t.Errorf("%s has no signature", name)
	}
	if e.Example == "" {
		t.Errorf("%s has no example", name)
	}
}

// TestVocabularyIsComplete fails if a name in sprigFuncs, argoFuncs or the
// non-$ expr builtins has no table entry, or if a table entry names a
// function that does not exist. An Argo or Sprig bump that adds or drops a
// function should fail this test.
func TestVocabularyIsComplete(t *testing.T) {
	for name := range sprigFuncs {
		e, ok := sprigWords[name]
		if !ok {
			t.Errorf("sprigWords has no entry for sprig.%s", name)
			continue
		}
		checkEntry(t, "sprig."+name, e)
	}
	for name := range sprigWords {
		if _, ok := sprigFuncs[name]; !ok {
			t.Errorf("sprigWords has an entry for sprig.%s, which sprigFuncs no longer offers", name)
		}
	}

	for name, e := range argoFuncs {
		checkEntry(t, name, e)
	}

	builtinNames := map[string]bool{}
	for _, b := range builtin.Builtins {
		if strings.HasPrefix(b.Name, "$") {
			continue
		}
		builtinNames[b.Name] = true
		e, ok := builtinWords[b.Name]
		if !ok {
			t.Errorf("builtinWords has no entry for %s", b.Name)
			continue
		}
		checkEntry(t, b.Name, e)
	}
	for name := range builtinWords {
		if !builtinNames[name] {
			t.Errorf("builtinWords has an entry for %s, which is not a current expr builtin", name)
		}
	}
}

// TestVocabularyExamplesRun runs every function's example the way Try it
// would, and fails if Argo would refuse it.
func TestVocabularyExamplesRun(t *testing.T) {
	for _, f := range Words().Functions {
		if f.Example == "" {
			continue // already reported by TestVocabularyIsComplete
		}
		if f.Name == "sprig.fail" {
			_, p := Evaluate(When, "{{="+f.Example+"}}", Scope{}, nil)
			if p == nil || !strings.Contains(p.Message, "boom") {
				t.Errorf("sprig.fail: want an error carrying its message, got %v", p)
			}
			continue
		}
		if exemptFromRunning[f.Name] {
			continue
		}
		if _, p := Evaluate(When, "{{="+f.Example+"}}", Scope{}, nil); p != nil {
			t.Errorf("%s example %q: %s", f.Name, f.Example, p.Message)
		}
	}
}
