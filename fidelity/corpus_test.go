package fidelity

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
)

// corpusGrades is the tally over the vendored upstream corpus, one entry per
// manifest rather than per file. It is pinned so a change that moves a manifest
// between buckets has to be looked at and written down, the way the round-trip
// baseline next door already works. The share that is read-only is the number
// the product claim rests on, so it must not drift unnoticed.
var corpusGrades = map[Grade]int{
	GradeFull:     84,
	GradeReadOnly: 137,
	GradeRefused:  0,
	GradeLossy:    0,
	GradeFailed:   0,
}

func TestCorpusGrades(t *testing.T) {
	files, err := filepath.Glob("../corpus/upstream/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no vendored upstream examples found")
	}
	got := map[Grade]int{}
	total := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, doc := range splitManifests(data) {
			rep := Assess(doc)
			got[rep.Grade]++
			total++
			if rep.Grade == GradeFailed {
				t.Errorf("%s#%d: nothing imports at all: %s", filepath.Base(f), i+1, rep.Error)
			}
		}
	}
	t.Logf("corpus manifests=%d full=%d read-only=%d refused=%d lossy=%d failed=%d",
		total, got[GradeFull], got[GradeReadOnly], got[GradeRefused], got[GradeLossy], got[GradeFailed])
	for _, g := range []Grade{GradeFull, GradeReadOnly, GradeRefused, GradeLossy, GradeFailed} {
		if got[g] != corpusGrades[g] {
			t.Errorf("corpus %s manifests = %d, pinned at %d.\n"+
				"Something moved between buckets. Work out which manifest and why, then update the pin.", g, got[g], corpusGrades[g])
		}
	}
}

// splitManifests splits a YAML stream the way the importer does, so a file with
// several documents is scored as several manifests.
func splitManifests(data []byte) [][]byte {
	reader := k8syaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))
	var docs [][]byte
	for {
		doc, err := reader.Read()
		if err != nil {
			break
		}
		if len(bytes.TrimSpace(doc)) == 0 {
			continue
		}
		docs = append(docs, doc)
	}
	return docs
}
