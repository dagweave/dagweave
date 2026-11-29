package marketplace

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/ir"
)

// TestCatalogCompiles is the compile gate: every embedded template must compile
// to valid Argo YAML.
func TestCatalogCompiles(t *testing.T) {
	entries, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("no catalog entries embedded")
	}
	for _, e := range entries {
		if _, err := compiler.Compile(e.IR); err != nil {
			t.Errorf("%s: compile: %v", e.ID, err)
		}
	}
}

// TestCatalogArgoAccepts checks that Argo admits every catalog template. Compiling
// to YAML is not enough: Argo can still refuse the result at admission.
func TestCatalogArgoAccepts(t *testing.T) {
	entries, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	found := map[string]bool{}
	for _, e := range entries {
		found[e.ID] = true
		manifest, err := compiler.Compile(e.IR)
		if err != nil {
			t.Errorf("%s: compile: %v", e.ID, err)
			continue
		}
		err = compiler.ValidateArgoAccepts(manifest)
		known, listed := knownRefusals[e.ID]
		switch {
		case !listed && err != nil:
			t.Errorf("%s: %v", e.ID, err)
		case listed && err == nil:
			t.Errorf("%s is in knownRefusals (%s) and Argo takes it now. Take the entry out.", e.ID, known.fixedBy)
		case listed && (!strings.Contains(err.Error(), fmt.Sprintf("template %q", known.template)) || !strings.Contains(err.Error(), known.refusal)):
			t.Errorf("%s is in knownRefusals as template %q refused with %q (%s), and the refusal is now: %v", e.ID, known.template, known.refusal, known.fixedBy, err)
		}
	}
	for id := range knownRefusals {
		if !found[id] {
			t.Errorf("knownRefusals lists %q, which is not a catalog entry", id)
		}
	}
}

// knownRefusals is every catalog entry Argo refuses today, with the template it
// names, words from the refusal and the issue that fixes it. An entry Argo takes
// again turns the test red, so the list cannot outlive the bug.
var knownRefusals = map[string]struct{ template, refusal, fixedBy string }{}

// TestCatalogSurvivesRoundTrip: a template is also opened, edited and saved, which is
// compile, decompile, compile, and a key dropped on that path reaches the canvas as a
// setting the author put in and the user never sees. podGC and a mounted push
// credential are typical cases.
func TestCatalogSurvivesRoundTrip(t *testing.T) {
	entries, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range entries {
		first, err := compiler.Compile(e.IR)
		if err != nil {
			t.Errorf("%s: compile: %v", e.ID, err)
			continue
		}
		wf, err := decompiler.Decompile(first)
		if err != nil {
			t.Errorf("%s: decompile: %v", e.ID, err)
			continue
		}
		raw, err := json.Marshal(wf)
		if err != nil {
			t.Errorf("%s: marshal recovered IR: %v", e.ID, err)
			continue
		}
		second, err := compiler.Compile(raw)
		if err != nil {
			t.Errorf("%s: recompile: %v", e.ID, err)
			continue
		}
		if string(first) != string(second) {
			t.Errorf("%s: round-trip changed the manifest\n--- compiled ---\n%s\n--- after decompile and compile ---\n%s", e.ID, first, second)
		}
	}
}

// TestEveryCatalogFileHasMetadata asserts no template ships without a curated
// title/category, so the marketplace never falls back to a mechanical name.
func TestEveryCatalogFileHasMetadata(t *testing.T) {
	entries, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range entries {
		if e.Title == "" {
			t.Errorf("%s: no metadata entry (empty title)", e.ID)
		}
		if e.Category == "" {
			t.Errorf("%s: no category", e.ID)
		}
	}
}

// TestNoUnusableParamDefaults: a template must not ship a default that cannot work
// for anyone. A fake webhook or a CHANGE_ME token makes a blueprint look configured
// when it is not, and the run fails somewhere confusing instead of at the empty
// field. Omitting the value marks the parameter required at submit, which is what
// the inspector renders and what the compiler emits.
func TestNoUnusableParamDefaults(t *testing.T) {
	unusable := regexp.MustCompile(`(?i)XXXX|T000|CHANGE_ME|example\.com|/123/|client_id=ID|client_secret=SECRET`)
	entries, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range entries {
		var wf ir.Workflow
		if err := json.Unmarshal(e.IR, &wf); err != nil {
			t.Errorf("%s: unmarshal IR: %v", e.ID, err)
			continue
		}
		for _, p := range wf.Params {
			if p.Value != nil && unusable.MatchString(*p.Value) {
				t.Errorf("%s: param %q defaults to %q; drop the value so it is required at submit", e.ID, p.Name, *p.Value)
			}
		}
	}
}
