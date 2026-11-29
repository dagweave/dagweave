// Command gen-docs-expressions writes the Sprig, Argo and expr-lang vocabulary for
// the docs from expression.Words(), the same data the app's autocomplete and MCP
// vocabulary tool use. It splits the functions by source (Sprig, Argo, expr-lang
// builtin) for grouping, without adding a source field to the vocabulary API itself.
//
// Re-run via `make docs-data` after a Sprig or Argo bump changes the set.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"
	"strings"

	"github.com/dagweave/dagweave/expression"
	"github.com/expr-lang/expr/builtin"
)

type out struct {
	Note    string            `json:"_note"`
	Globals []expression.Word `json:"globals"`
	Argo    []expression.Word `json:"argo"`
	Sprig   []expression.Word `json:"sprig"`
	Builtin []expression.Word `json:"builtin"`
}

func main() {
	outPath := flag.String("out", "../dagweave-docs/src/data/expressions.json", "output path for the expression vocabulary")
	flag.Parse()

	builtinNames := map[string]bool{}
	for _, b := range builtin.Builtins {
		if !strings.HasPrefix(b.Name, "$") {
			builtinNames[b.Name] = true
		}
	}

	vocab := expression.Words()
	doc := out{
		Note:    "GENERATED from expression.Words() by `make docs-data`. Do not edit by hand.",
		Globals: vocab.Globals,
	}
	for _, w := range vocab.Functions {
		switch {
		case strings.HasPrefix(w.Name, "sprig."):
			doc.Sprig = append(doc.Sprig, w)
		case builtinNames[w.Name]:
			doc.Builtin = append(doc.Builtin, w)
		default:
			doc.Argo = append(doc.Argo, w)
		}
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		log.Fatalf("gen-docs-expressions: marshal: %v", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(*outPath, data, 0o644); err != nil {
		log.Fatalf("gen-docs-expressions: write %s: %v", *outPath, err)
	}
	log.Printf("gen-docs-expressions: wrote %s (%d argo, %d sprig, %d builtin)", *outPath, len(doc.Argo), len(doc.Sprig), len(doc.Builtin))
}
