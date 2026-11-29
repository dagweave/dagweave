// Package corpus embeds the vendored argoproj/argo-workflows example manifests
// once, as the single source of truth. The decompile/compile round-trip test
// (decompiler/upstream_corpus_test.go) globs these files off disk, while the API
// serves them as canvas examples via GET /api/examples, both from this one copy.
// See upstream/ATTRIBUTION.md for provenance.
package corpus

import (
	"embed"
	"encoding/json"
	"io/fs"
	"sort"
)

//go:embed upstream/*.yaml
var embedded embed.FS

// metaJSON is the curated title/description/featured metadata for the examples,
// keyed by filename. It gives callers real titles and one-line descriptions
// instead of the mechanical filename-derived ones. A file with no entry falls
// back to a filename-derived title and an empty description.
//
//go:embed examples.json
var metaJSON []byte

// FS is the embedded corpus rooted at the "upstream" directory, so callers read
// entries by bare filename (e.g. "hello-world.yaml").
var FS fs.FS

// meta maps a filename to its curated metadata, parsed once at init.
var meta map[string]Meta

// Meta is the curated presentation metadata for one example.
type Meta struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Featured    bool   `json:"featured"`
	Category    string `json:"category"`
}

func init() {
	sub, err := fs.Sub(embedded, "upstream")
	if err != nil {
		panic(err) // embed guarantees the directory exists at build time.
	}
	FS = sub

	var list []struct {
		Filename string `json:"filename"`
		Meta
	}
	if err := json.Unmarshal(metaJSON, &list); err != nil {
		panic(err) // examples.json is embedded, so malformed JSON is a build-time bug.
	}
	meta = make(map[string]Meta, len(list))
	for _, m := range list {
		meta[m.Filename] = m.Meta
	}
}

// Entry is one vendored example: its filename, raw YAML bytes, and curated
// metadata (Title/Description/Featured). Title is empty when the example has no
// metadata entry, leaving the fallback to the caller.
type Entry struct {
	Filename    string
	YAML        []byte
	Title       string
	Description string
	Featured    bool
	Category    string
}

// List returns every embedded *.yaml example sorted by filename. ATTRIBUTION.md
// is not embedded, so no non-YAML files appear here.
func List() ([]Entry, error) {
	names, err := fs.Glob(FS, "*.yaml")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	entries := make([]Entry, 0, len(names))
	for _, name := range names {
		data, err := fs.ReadFile(FS, name)
		if err != nil {
			return nil, err
		}
		m := meta[name]
		entries = append(entries, Entry{
			Filename:    name,
			YAML:        data,
			Title:       m.Title,
			Description: m.Description,
			Featured:    m.Featured,
			Category:    m.Category,
		})
	}
	return entries, nil
}
