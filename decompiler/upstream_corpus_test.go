package decompiler

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	k8syaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// corpusDoc is one Argo manifest out of one vendored example file.
type corpusDoc struct {
	file  string // the example's filename
	label string // the filename, with #N appended when the file holds several manifests
	data  []byte
}

// splitManifests splits a YAML stream on its `---` document separators, the same
// way the importer does (api.splitYAMLDocuments), so the corpus gates read a file
// the way a user importing it would. Whitespace-only documents are dropped.
func splitManifests(data []byte) [][]byte {
	reader := k8syaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))
	var docs [][]byte
	for {
		doc, err := reader.Read()
		if err != nil {
			break // io.EOF or a read error: stop with what we have.
		}
		if len(bytes.TrimSpace(doc)) == 0 {
			continue
		}
		docs = append(docs, doc)
	}
	return docs
}

// corpusDocs returns every manifest in the vendored corpus, one entry per YAML
// document. Decompile reads a single manifest, so handing it a `---` stream whole
// silently drops everything after the first, which is how the five manifests in
// cluster-workflow-template-clustertemplates.yaml counted as one clean example.
func corpusDocs(t *testing.T) []corpusDoc {
	t.Helper()
	files, err := filepath.Glob("../corpus/upstream/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no vendored upstream examples found")
	}
	var out []corpusDoc
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		base := filepath.Base(f)
		docs := splitManifests(data)
		if len(docs) == 0 {
			t.Fatalf("%s: no YAML documents found", base)
		}
		for i, doc := range docs {
			label := base
			if len(docs) > 1 {
				label = fmt.Sprintf("%s#%d", base, i+1)
			}
			out = append(out, corpusDoc{file: base, label: label, data: doc})
		}
	}
	return out
}

// TestUpstreamCorpusRoundTrips is the Phase 0 acceptance gate: every vendored
// argoproj/argo-workflows example must decompile (YAML->IR) and then compile
// (IR->YAML) without error. Acceptance is STATUS, not byte-identical output,
// unmapped templates pass through as raw-template nodes. Each subtest names the
// manifest and which step failed so a regression points straight at the culprit.
func TestUpstreamCorpusRoundTrips(t *testing.T) {
	for _, d := range corpusDocs(t) {
		d := d
		t.Run(d.label, func(t *testing.T) {
			wf, err := Decompile(d.data)
			if err != nil {
				t.Fatalf("%s: decompile failed: %v", d.label, err)
			}

			raw, err := json.Marshal(wf)
			if err != nil {
				t.Fatalf("%s: marshal IR failed: %v", d.label, err)
			}

			if _, err := compiler.Compile(raw); err != nil {
				t.Fatalf("%s: compile failed: %v", d.label, err)
			}
		})
	}
}

// steps.* only resolves inside a steps template, so the dag fallback must re-scope it.
func TestFlattenedStepsReScopedToTasks(t *testing.T) {
	// A `when` conditional, a parameter value, and a withParam plus aggregated arg.
	for _, name := range []string{"coinflip.yaml", "output-parameter.yaml", "parameter-aggregation.yaml"} {
		name := name
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "corpus", "upstream", name))
			if err != nil {
				t.Fatalf("read %s: %v", name, err)
			}
			wf, err := Decompile(data)
			if err != nil {
				t.Fatalf("%s: decompile failed: %v", name, err)
			}
			// Clear the recorded shape to take the dag path this flatten exists for.
			wf.EntrypointShape = ""
			raw, err := json.Marshal(wf)
			if err != nil {
				t.Fatalf("%s: marshal IR failed: %v", name, err)
			}
			out, err := compiler.Compile(raw)
			if err != nil {
				t.Fatalf("%s: compile failed: %v", name, err)
			}
			got := string(out)
			if strings.Contains(got, "{{steps.") {
				t.Errorf("%s: flattened DAG still contains a {{steps.} reference: it must be re-scoped to {{tasks.}:\n%s", name, got)
			}
			if !strings.Contains(got, "{{tasks.") {
				t.Errorf("%s: expected a re-scoped {{tasks.} reference in the flattened DAG, found none:\n%s", name, got)
			}
		})
	}
}
