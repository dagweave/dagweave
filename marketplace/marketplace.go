// Package marketplace embeds the curated, native-IR workflow templates once, as
// the single source of truth. The API serves them as the browsable blueprint
// gallery via GET /api/blueprints, and cmd/server seeds the same set into
// the store as Load-menu demos, both from this one copy.
package marketplace

import (
	"embed"
	"encoding/json"
	"io/fs"
	"sort"
	"strings"
)

//go:embed catalog/*.json
var embedded embed.FS

// metaJSON is the curated title/description/category/featured metadata for the
// templates, keyed by filename. A catalog file with no entry falls back to a
// filename-derived title and an empty category.
//
//go:embed catalog.json
var metaJSON []byte

// FS is the embedded catalog rooted at the "catalog" directory, so callers read
// entries by bare filename (e.g. "ci-build-test-deploy.json").
var FS fs.FS

// meta maps a filename to its curated metadata, parsed once at init.
var meta map[string]Meta

// Meta is the curated presentation metadata for one template.
type Meta struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Featured    bool   `json:"featured"`
}

func init() {
	sub, err := fs.Sub(embedded, "catalog")
	if err != nil {
		panic(err) // embed guarantees the directory exists at build time.
	}
	FS = sub

	var list []struct {
		File string `json:"file"`
		Meta
	}
	if err := json.Unmarshal(metaJSON, &list); err != nil {
		panic(err) // catalog.json is embedded, so malformed JSON is a build-time bug.
	}
	meta = make(map[string]Meta, len(list))
	for _, m := range list {
		meta[m.File] = m.Meta
	}
}

// Entry is one curated template: its id (filename without .json), curated
// metadata, and the raw IR JSON. Title is empty when the template has no
// metadata entry, leaving the fallback to the caller.
type Entry struct {
	ID          string
	Title       string
	Description string
	Category    string
	Featured    bool
	IR          json.RawMessage
}

// List returns every embedded catalog/*.json template joined with its metadata,
// sorted by id.
func List() ([]Entry, error) {
	names, err := fs.Glob(FS, "*.json")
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
			ID:          strings.TrimSuffix(name, ".json"),
			Title:       m.Title,
			Description: m.Description,
			Category:    m.Category,
			Featured:    m.Featured,
			IR:          json.RawMessage(data),
		})
	}
	return entries, nil
}
