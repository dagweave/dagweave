package fidelity

import (
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkAssessCorpus(b *testing.B) {
	files, _ := filepath.Glob("../corpus/upstream/*.yaml")
	var docs [][]byte
	var bytes int
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			b.Fatal(err)
		}
		for _, d := range splitManifests(data) {
			docs = append(docs, d)
			bytes += len(d)
		}
	}
	b.Logf("%d manifests, %d bytes", len(docs), bytes)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, d := range docs {
			Assess(d)
		}
	}
}
