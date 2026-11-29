// Command gen-docs-corpus reads the round-trip totals off the report
// TestCoverageRoundTripLoss writes and hands them to the docs as corpus.json,
// so no page has to keep its own copy of the figure.
//
// It carries two counts because prose keeps merging them. A manifest is one
// document; one example file can hold several, separated by `---`, so the
// manifest count is the larger of the two.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"
	"regexp"
	"strconv"
)

type corpusDoc struct {
	Note           string `json:"_note"`
	ExampleFiles   int    `json:"exampleFiles"`
	Manifests      int    `json:"manifests"`
	ManifestsClean int    `json:"manifestsClean"`
	ManifestsLossy int    `json:"manifestsLossy"`
}

// The three summary bullets writeReport (decompiler/coverage_test.go) emits.
var (
	totalsRe = regexp.MustCompile(`- Total manifests: \*\*(\d+)\*\*, across (\d+) example files`)
	cleanRe  = regexp.MustCompile(`- Fully clean \(no key dropped\): \*\*(\d+)\*\*`)
	lossyRe  = regexp.MustCompile(`- Lossy \(>=1 key dropped\): \*\*(\d+)\*\*`)
)

func main() {
	in := flag.String("in", "decompiler/testdata/coverage_report.md", "path to the generated round-trip coverage report")
	outPath := flag.String("out", "../docs/src/data/corpus.json", "output path for the corpus totals")
	flag.Parse()

	raw, err := os.ReadFile(*in)
	if err != nil {
		log.Fatalf("gen-docs-corpus: read %s: %v", *in, err)
	}

	totals := find(totalsRe, raw, *in, 2)
	doc := corpusDoc{
		Note:           "GENERATED from decompiler/testdata/coverage_report.md by `make docs-corpus`. Do not edit by hand. exampleFiles counts the vendored upstream .yaml files; manifests counts the documents inside them, which is the larger number because one file can hold several separated by `---`.",
		ExampleFiles:   totals[1],
		Manifests:      totals[0],
		ManifestsClean: find(cleanRe, raw, *in, 1)[0],
		ManifestsLossy: find(lossyRe, raw, *in, 1)[0],
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		log.Fatalf("gen-docs-corpus: marshal: %v", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(*outPath, data, 0o644); err != nil {
		log.Fatalf("gen-docs-corpus: write %s: %v", *outPath, err)
	}
	log.Printf("gen-docs-corpus: wrote %s (%d manifests across %d example files, %d clean, %d lossy)",
		*outPath, doc.Manifests, doc.ExampleFiles, doc.ManifestsClean, doc.ManifestsLossy)
}

func find(re *regexp.Regexp, raw []byte, path string, want int) []int {
	m := re.FindSubmatch(raw)
	if len(m) != want+1 {
		log.Fatalf("gen-docs-corpus: %s has no line matching %s; the report format changed", path, re)
	}
	got := make([]int, want)
	for i := range got {
		n, err := strconv.Atoi(string(m[i+1]))
		if err != nil {
			log.Fatalf("gen-docs-corpus: %s: %v", path, err)
		}
		got[i] = n
	}
	return got
}
