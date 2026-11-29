// Command gen-docs-catalog derives the browsable template list for the docs from
// the built catalog bundle (catalog/bundle.json) and writes it to the docs repo
// as catalog.json: just the fields the listing needs (id, title, description,
// category, version), not the heavy wft/configSchema payloads.
//
// Re-run via `make docs-catalog` after `make sync-catalog` changes the bundle, so
// the docs template list tracks the real catalog.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"
	"sort"
)

type changelogEntry struct {
	Version string `json:"version"`
	Date    string `json:"date"`
	Notes   string `json:"notes"`
}

type item struct {
	ID          string           `json:"id"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Category    string           `json:"category"`
	Version     string           `json:"version"`
	Changelog   []changelogEntry `json:"changelog,omitempty"`
}

type bundle struct {
	CatalogSha string `json:"catalogSha"`
	Items      []item `json:"items"`
}

type out struct {
	Note  string `json:"_note"`
	Sha   string `json:"sha"`
	Items []item `json:"items"`
}

func main() {
	in := flag.String("in", "catalog/bundle.json", "path to the built catalog bundle")
	outPath := flag.String("out", "../dagweave-docs/src/data/catalog.json", "output path for the trimmed catalog list")
	flag.Parse()

	raw, err := os.ReadFile(*in)
	if err != nil {
		log.Fatalf("gen-docs-catalog: read %s: %v", *in, err)
	}
	var b bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		log.Fatalf("gen-docs-catalog: parse %s: %v", *in, err)
	}

	// Sort by category then title so the rendered list is stable and grouped.
	sort.Slice(b.Items, func(i, j int) bool {
		if b.Items[i].Category != b.Items[j].Category {
			return b.Items[i].Category < b.Items[j].Category
		}
		return b.Items[i].Title < b.Items[j].Title
	})

	doc := out{
		Note:  "GENERATED from catalog/bundle.json by `make docs-catalog`. Do not edit by hand.",
		Sha:   b.CatalogSha,
		Items: b.Items,
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		log.Fatalf("gen-docs-catalog: marshal: %v", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(*outPath, data, 0o644); err != nil {
		log.Fatalf("gen-docs-catalog: write %s: %v", *outPath, err)
	}
	log.Printf("gen-docs-catalog: wrote %s (%d items)", *outPath, len(doc.Items))
}
